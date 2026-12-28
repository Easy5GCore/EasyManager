package centrallog

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

func (s *Service) loadDests(ctx context.Context) ([]storedDest, error) {
	var l []storedDest
	if _, err := s.o.Settings.Get(ctx, shippingName, &l); err != nil {
		return nil, err
	}
	for i := range l {
		l[i].normalize()
	}
	return l, nil
}

func (s *Service) view(d storedDest) ShipDestination {
	out := ShipDestination{ID: d.ID, ShipConfig: d.ShipConfig, HasCA: d.HasCA, HasClientCert: d.HasClientCert, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt}
	s.shipMu.Lock()
	w := s.shippers[d.ID]
	s.shipMu.Unlock()
	switch {
	case !d.Enabled:
		out.Status = ShipStatus{State: "disabled"}
	case w != nil:
		out.Status = w.snapshot()
		if out.Status.State == "" {
			out.Status.State = StatePending
		}
	default:
		out.Status = ShipStatus{State: StatePending}
	}
	return out
}

// ListShipping lists the shipping destinations with their status.
func (s *Service) ListShipping(ctx context.Context) ([]ShipDestination, error) {
	l, err := s.loadDests(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ShipDestination, 0, len(l))
	for _, d := range l {
		out = append(out, s.view(d))
	}
	return out, nil
}

// GetShipping returns one destination.
func (s *Service) GetShipping(ctx context.Context, id string) (*ShipDestination, error) {
	l, err := s.loadDests(ctx)
	if err != nil {
		return nil, err
	}
	for _, d := range l {
		if d.ID == id {
			v := s.view(d)
			return &v, nil
		}
	}
	return nil, ErrNotFound
}

func (s *Service) selfAddresses() []string {
	if s.o.SelfAddresses == nil {
		return nil
	}
	return s.o.SelfAddresses()
}

// checkTLS validates the PEM material of an input and says what will be
// stored afterwards.
func checkTLS(in *ShipInput, hadCA, hadClient bool) (hasCA, hasClient bool, err error) {
	hasCA, hasClient = hadCA, hadClient
	if in.ClearCA {
		hasCA = false
	}
	if in.ClearClient {
		hasClient = false
	}
	if in.CAPEM != "" {
		if !x509.NewCertPool().AppendCertsFromPEM([]byte(in.CAPEM)) {
			return false, false, invalid("ca_pem: no certificate in the PEM")
		}
		hasCA = true
	}
	if (in.ClientCertPEM == "") != (in.ClientKeyPEM == "") {
		return false, false, invalid("client_cert_pem and client_key_pem go together")
	}
	if in.ClientCertPEM != "" {
		if _, err := tls.X509KeyPair([]byte(in.ClientCertPEM), []byte(in.ClientKeyPEM)); err != nil {
			return false, false, invalid("client certificate and key: %v", err)
		}
		hasClient = true
	}
	return hasCA, hasClient, nil
}

// storeTLS writes (or clears) the PEM material in the secret store.
func (s *Service) storeTLS(ctx context.Context, id, name string, in ShipInput) error {
	if s.o.Secrets == nil {
		if in.CAPEM != "" || in.ClientCertPEM != "" {
			return errors.New("the secret store is not available")
		}
		return nil
	}
	put := func(part, v, what string) error {
		_, err := s.o.Secrets.Put(ctx, secretName(id, part), v, fmt.Sprintf("Log shipping %s: %s", name, what))
		return err
	}
	if in.ClearCA {
		_ = s.o.Secrets.Delete(ctx, secretName(id, "ca"))
	}
	if in.ClearClient {
		_ = s.o.Secrets.Delete(ctx, secretName(id, "cert"))
		_ = s.o.Secrets.Delete(ctx, secretName(id, "key"))
	}
	if in.CAPEM != "" {
		if err := put("ca", in.CAPEM, "CA bundle"); err != nil {
			return err
		}
	}
	if in.ClientCertPEM != "" {
		if err := put("cert", in.ClientCertPEM, "client certificate"); err != nil {
			return err
		}
		if err := put("key", in.ClientKeyPEM, "client key"); err != nil {
			return err
		}
	}
	return nil
}

// CreateShipping adds a destination.
func (s *Service) CreateShipping(ctx context.Context, in ShipInput) (*ShipDestination, error) {
	in.resolve()
	if err := in.validate(s.selfAddresses(), s.port()); err != nil {
		return nil, err
	}
	hasCA, hasClient, err := checkTLS(&in, false, false)
	if err != nil {
		return nil, err
	}
	s.shipMu.Lock()
	l, err := s.loadDests(ctx)
	if err != nil {
		s.shipMu.Unlock()
		return nil, err
	}
	if slices.ContainsFunc(l, func(d storedDest) bool { return strings.EqualFold(d.Name, in.Name) }) {
		s.shipMu.Unlock()
		return nil, ErrDuplicateName
	}
	if len(l) >= 16 {
		s.shipMu.Unlock()
		return nil, invalid("at most 16 shipping destinations")
	}
	now := s.now().UTC()
	d := storedDest{ID: newID(), ShipConfig: in.ShipConfig, HasCA: hasCA, HasClientCert: hasClient, CreatedAt: now, UpdatedAt: now}
	if err := s.storeTLS(ctx, d.ID, d.Name, in); err != nil {
		s.shipMu.Unlock()
		return nil, err
	}
	l = append(l, d)
	err = s.o.Settings.Put(ctx, shippingName, l)
	s.shipMu.Unlock()
	if err != nil {
		return nil, err
	}
	s.restartShipper(d)
	v := s.view(d)
	return &v, nil
}

// UpdateShipping changes a destination (its delivery position is kept).
func (s *Service) UpdateShipping(ctx context.Context, id string, in ShipInput) (*ShipDestination, error) {
	in.resolve()
	if err := in.validate(s.selfAddresses(), s.port()); err != nil {
		return nil, err
	}
	s.shipMu.Lock()
	l, err := s.loadDests(ctx)
	if err != nil {
		s.shipMu.Unlock()
		return nil, err
	}
	i := slices.IndexFunc(l, func(d storedDest) bool { return d.ID == id })
	if i < 0 {
		s.shipMu.Unlock()
		return nil, ErrNotFound
	}
	if slices.ContainsFunc(l, func(d storedDest) bool { return d.ID != id && strings.EqualFold(d.Name, in.Name) }) {
		s.shipMu.Unlock()
		return nil, ErrDuplicateName
	}
	hasCA, hasClient, err := checkTLS(&in, l[i].HasCA, l[i].HasClientCert)
	if err != nil {
		s.shipMu.Unlock()
		return nil, err
	}
	if err := s.storeTLS(ctx, id, in.Name, in); err != nil {
		s.shipMu.Unlock()
		return nil, err
	}
	d := l[i]
	d.ShipConfig, d.HasCA, d.HasClientCert, d.UpdatedAt = in.ShipConfig, hasCA, hasClient, s.now().UTC()
	l[i] = d
	err = s.o.Settings.Put(ctx, shippingName, l)
	s.shipMu.Unlock()
	if err != nil {
		return nil, err
	}
	s.restartShipper(d)
	v := s.view(d)
	return &v, nil
}

// DeleteShipping removes a destination and its TLS material.
func (s *Service) DeleteShipping(ctx context.Context, id string) error {
	s.shipMu.Lock()
	l, err := s.loadDests(ctx)
	if err != nil {
		s.shipMu.Unlock()
		return err
	}
	i := slices.IndexFunc(l, func(d storedDest) bool { return d.ID == id })
	if i < 0 {
		s.shipMu.Unlock()
		return ErrNotFound
	}
	l = slices.Delete(l, i, i+1)
	if err := s.o.Settings.Put(ctx, shippingName, l); err != nil {
		s.shipMu.Unlock()
		return err
	}
	w := s.shippers[id]
	delete(s.shippers, id)
	s.shipMu.Unlock()
	if w != nil {
		w.stop()
		<-w.done
	}
	if s.o.Secrets != nil {
		for _, part := range []string{"ca", "cert", "key"} {
			_ = s.o.Secrets.Delete(ctx, secretName(id, part))
		}
	}
	_ = s.store.DeleteState(ctx, shipKey(id))
	return nil
}

// TestShipping sends one test message to a destination now (enabled or not).
func (s *Service) TestShipping(ctx context.Context, id string) (*ShipTestResult, error) {
	l, err := s.loadDests(ctx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(l, func(d storedDest) bool { return d.ID == id })
	if i < 0 {
		return nil, ErrNotFound
	}
	d := l[i]
	host, node := s.o.Self()
	now := s.now().UTC()
	e := &Entry{Time: now, Received: now, Product: ProductEasyManager, Node: node, Host: host, Function: "easymanager", Unit: "easymanager-api",
		Priority: 5, Message: fmt.Sprintf("EasyManager central log: test message to destination %q (%s)", d.Name, now.Format(time.RFC3339)),
		Fields: map[string]string{"ident": "easymanager", "facility": "local0"}}
	res := &ShipTestResult{Message: e.Message}
	cfg, err := s.senderConfig(ctx, d)
	if err != nil {
		res.Error = err.Error()
		return res, nil
	}
	snd := &sender{cfg: cfg}
	defer snd.Close()
	opts := msgOptions{Format: d.Format, Facility: d.Facility, MaxMessage: maxMessageFor(d.Transport)}
	tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	start := time.Now()
	err = snd.Send(tctx, [][]byte{opts.Encode(e)})
	res.LatencyMS = time.Since(start).Milliseconds()
	if err != nil {
		res.Error = err.Error()
		return res, nil
	}
	res.OK = true
	return res, nil
}

// startShippers starts a worker per enabled destination.
func (s *Service) startShippers(ctx context.Context) {
	l, err := s.loadDests(ctx)
	if err != nil {
		s.o.Log.Warn("central log: reading the shipping destinations", "err", err)
		return
	}
	for _, d := range l {
		s.restartShipper(d)
	}
}

// restartShipper stops a destination's worker and starts it again with
// its new settings (none when it is disabled).
func (s *Service) restartShipper(d storedDest) {
	s.shipMu.Lock()
	old := s.shippers[d.ID]
	delete(s.shippers, d.ID)
	s.shipMu.Unlock()
	var prev ShipStatus
	if old != nil {
		old.stop()
		<-old.done
		prev = old.snapshot()
	}
	s.mu.Lock()
	base := s.runCtx
	s.mu.Unlock()
	if !d.Enabled || base.Err() != nil {
		return
	}
	ctx, cancel := context.WithCancel(base)
	w := &shipWorker{s: s, id: d.ID, wake: make(chan struct{}, 1), stop: cancel, done: make(chan struct{})}
	w.status = ShipStatus{State: StatePending, Sent: prev.Sent, Dropped: prev.Dropped}
	s.shipMu.Lock()
	s.shippers[d.ID] = w
	s.shipMu.Unlock()
	go w.run(ctx, d)
}

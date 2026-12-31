package fleet

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/tlsutil"
)

// Deliberate TLS key changes of a node: stage, acknowledge, activate.
//
//  1. POST .../system/tls/stage on the node makes the next key and certificate
//     and answers {next_spki, next_fingerprint} over the old, trusted channel.
//  2. EasyManager records the next key in the pin book (it then accepts the
//     old or the new key) and acknowledges it (POST /owner/pins/ack).
//  3. POST .../system/tls/activate switches the node, after the
//     acknowledgement, or with force (a warning). The pin book promotes the new
//     key when it first sees it served; the old key is refused from then on.

var pinNodeRe = regexp.MustCompile(`^(core|ims|dns)-([ab])$|^(core|ims|dns)$|^(epdg|agw)-([ab])$`)

// PinNode is a node as the pin calls name it: core, ims, dns (the pair's
// active node), core-a ... dns-b, epdg-a, epdg-b, agw-a or agw-b.
func validPinNode(node string) bool { return pinNodeRe.MatchString(node) }

// PinRollRequest is a deliberate key change of one node.
type PinRollRequest struct {
	Node string `json:"node" example:"core-a" doc:"The node: core, ims, dns (the pair's active node), core-a, core-b, ims-a, ims-b, dns-a, dns-b, epdg-a, epdg-b, agw-a or agw-b"`
	// Source and Names make the next certificate; Certificate and Key upload one.
	Source      string   `json:"source,omitempty" required:"false" enum:"issue,upload," doc:"issue (default): a new key from the node's own CA; upload: your certificate and key"`
	DNSNames    []string `json:"dns_names,omitempty" required:"false" doc:"For issue: the names (empty: the served certificate's)"`
	IPs         []string `json:"ips,omitempty" required:"false" doc:"For issue: the addresses (empty: the served certificate's)"`
	Certificate string   `json:"certificate,omitempty" required:"false" doc:"For upload: PEM chain"`
	Key         string   `json:"key,omitempty" required:"false" doc:"For upload: PEM private key (sent to the node, never kept here)"`
	// Activate switches the node after the acknowledgement; Force does so although it failed.
	Activate bool `json:"activate,omitempty" required:"false" doc:"Also activate the staged certificate once it is acknowledged (default: stop after staging and acknowledging, so you choose the moment)"`
	Force    bool `json:"force,omitempty" required:"false" doc:"Activate even when the acknowledgement failed: EasyManager then stops trusting the node until it is pinned again"`
	// ActivateStaged switches to the certificate staged earlier instead of staging a new one.
	ActivateStaged bool `json:"activate_staged,omitempty" required:"false" doc:"Activate the certificate the node has staged already (a roll without activate staged it): EasyManager records and acknowledges its key again, then activates it. Source, names and the PEM fields are ignored"`
}

// PinRollResult is what happened.
type PinRollResult struct {
	Node            string   `json:"node"`
	NextSPKI        string   `json:"next_spki" doc:"The staged key"`
	NextFingerprint string   `json:"next_fingerprint" doc:"SHA-256 of the staged leaf certificate"`
	Recorded        bool     `json:"recorded" doc:"EasyManager recorded the next key and accepts it"`
	Acknowledged    bool     `json:"acknowledged" doc:"The node has EasyManager's acknowledgement"`
	Activated       bool     `json:"activated" doc:"The node serves the new key"`
	Warnings        []string `json:"warnings"`
}

// PinState is one pin of the book, for the Cluster page.
type PinState struct {
	Pin         string `json:"pin" doc:"The stored fingerprint the node was pinned by"`
	Fingerprint string `json:"fingerprint" doc:"The leaf last seen"`
	SPKI        string `json:"spki,omitempty" doc:"The pinned key; empty until the first good connection (a pin by certificate fingerprint only)"`
	Migrated    bool   `json:"migrated" doc:"The pin is on the key and survives the node's renewals"`
	NextSPKI    string `json:"next_spki,omitempty" doc:"A staged key the node announced: accepted next to the current one"`
}

// Pins lists the pin book.
func (s *Service) Pins() []PinState {
	out := []PinState{}
	b := pinBook.Load()
	if b == nil {
		return out
	}
	b.mu.Lock()
	keys := make([]string, 0, len(b.m))
	for k := range b.m {
		keys = append(keys, k)
	}
	b.mu.Unlock()
	sort.Strings(keys)
	for _, k := range keys {
		p := b.Pin(k)
		out = append(out, PinState{Pin: k, Fingerprint: p.Fingerprint, SPKI: p.SPKI, Migrated: p.SPKI != "", NextSPKI: p.NextSPKI})
	}
	return out
}

// nodeCall calls the node's API (path under /api/v1) with EasyManager's owner token and decodes a JSON answer.
// It returns the pin key (the stored fingerprint) of the node.
func (s *Service) nodeCall(ctx context.Context, node, method, path string, in, out any) (string, error) {
	if m := regexp.MustCompile(`^epdg-([ab])$`).FindStringSubmatch(node); m != nil {
		st, err := s.epdgNode(m[1])
		if err != nil {
			return "", err
		}
		epath := path
		if strings.HasPrefix(path, "/system/tls") {
			epath = "/tls" + strings.TrimPrefix(path, "/system/tls")
		}
		return st.nodePin, s.EpdgCall(ctx, m[1], method, "/api/v1"+epath, in, out)
	}
	if m := regexp.MustCompile(`^agw-([ab])$`).FindStringSubmatch(node); m != nil {
		// the Wi-Fi gateway kit's API has the ePDG kit's TLS calls (/api/v1/tls, stage, activate)
		st, err := s.agwNode(m[1])
		if err != nil {
			return "", err
		}
		epath := path
		if strings.HasPrefix(path, "/system/tls") {
			epath = "/tls" + strings.TrimPrefix(path, "/system/tls")
		}
		return st.nodePin, s.AgwCall(ctx, m[1], method, "/api/v1"+epath, in, out)
	}
	var body io.Reader
	var n int64 = -1
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return "", err
		}
		body, n = bytes.NewReader(b), int64(len(b))
	}
	resp, t, err := s.ProductStream(ctx, node, method, "/api/v1"+path, "", "application/json", n, body)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode/100 != 2 {
		var p struct {
			Detail string `json:"detail"`
			Code   string `json:"code"`
		}
		_ = json.Unmarshal(raw, &p)
		return t.Pin, &ProductError{Status: resp.StatusCode, Code: p.Code, Detail: p.Detail}
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return t.Pin, fmt.Errorf("the node's answer is not JSON: %w", err)
		}
	}
	return t.Pin, nil
}

// ProductError is a product's error answer.
type ProductError struct {
	Status int
	Code   string
	Detail string
}

func (e *ProductError) Error() string {
	if e.Detail != "" {
		return e.Detail
	}
	return fmt.Sprintf("the node answered %d", e.Status)
}

type stagedState struct {
	Staged *tlsutil.Staged `json:"staged"`
}

// RollPin stages a new key on a node, records and acknowledges it, and, when asked, activates it.
func (s *Service) RollPin(ctx context.Context, in PinRollRequest) (*PinRollResult, error) {
	if !validPinNode(in.Node) {
		return nil, &InputError{"unknown node: use core, ims, dns, core-a ... dns-b, epdg-a, epdg-b, agw-a or agw-b"}
	}
	if in.ActivateStaged {
		return s.activateStaged(ctx, in)
	}
	body := map[string]any{"source": in.Source}
	if in.Source == "" {
		body["source"] = "issue"
	}
	if len(in.DNSNames) > 0 {
		body["dns_names"] = in.DNSNames
	}
	if len(in.IPs) > 0 {
		body["ips"] = in.IPs
	}
	if in.Source == "upload" {
		body["certificate"], body["key"] = in.Certificate, in.Key
	}
	var st stagedState
	key, err := s.nodeCall(ctx, in.Node, http.MethodPost, "/system/tls/stage", body, &st)
	if err != nil {
		return nil, err
	}
	if st.Staged == nil {
		return nil, fmt.Errorf("the node did not stage a certificate")
	}
	res := &PinRollResult{Node: in.Node, NextSPKI: st.Staged.SPKI, NextFingerprint: st.Staged.Fingerprint, Warnings: []string{}}
	if b := pinBook.Load(); b != nil && key != "" {
		b.Learn(key, st.Staged.SPKI, st.Staged.Fingerprint)
		res.Recorded = true
	} else {
		res.Warnings = append(res.Warnings, "EasyManager keeps no pin book here: it will not accept the new key")
	}
	if _, err := s.nodeCall(ctx, in.Node, http.MethodPost, "/owner/pins/ack", map[string]string{"spki": st.Staged.SPKI}, nil); err != nil {
		res.Warnings = append(res.Warnings, "the node did not take the acknowledgement: "+err.Error())
	} else {
		res.Acknowledged = true
	}
	if !in.Activate {
		return res, nil
	}
	if !res.Acknowledged && !in.Force {
		return res, &InputError{"the node has not acknowledged the staged key: not activated (send force to switch anyway)"}
	}
	var act struct {
		Warnings []string `json:"warnings"`
	}
	if _, err := s.nodeCall(ctx, in.Node, http.MethodPost, "/system/tls/activate", map[string]any{"spki": st.Staged.SPKI, "force": in.Force}, &act); err != nil {
		return res, err
	}
	res.Activated = true
	res.Warnings = append(res.Warnings, act.Warnings...)
	return res, nil
}

// activateStaged activates the certificate a node has staged: its key is recorded and acknowledged again (both are
// idempotent), then the node switches.
func (s *Service) activateStaged(ctx context.Context, in PinRollRequest) (*PinRollResult, error) {
	var st stagedState
	key, err := s.nodeCall(ctx, in.Node, http.MethodGet, "/system/tls", nil, &st)
	if err != nil {
		return nil, err
	}
	if st.Staged == nil {
		return nil, &InputError{"the node has no staged certificate: stage one first"}
	}
	res := &PinRollResult{Node: in.Node, NextSPKI: st.Staged.SPKI, NextFingerprint: st.Staged.Fingerprint, Warnings: []string{}}
	if b := pinBook.Load(); b != nil && key != "" {
		b.Learn(key, st.Staged.SPKI, st.Staged.Fingerprint)
		res.Recorded = true
	}
	if _, err := s.nodeCall(ctx, in.Node, http.MethodPost, "/owner/pins/ack", map[string]string{"spki": st.Staged.SPKI}, nil); err != nil {
		res.Warnings = append(res.Warnings, "the node did not take the acknowledgement: "+err.Error())
	} else {
		res.Acknowledged = true
	}
	if !res.Acknowledged && !in.Force {
		return res, &InputError{"the node has not acknowledged the staged key: not activated (send force to switch anyway)"}
	}
	var act struct {
		Warnings []string `json:"warnings"`
	}
	if _, err := s.nodeCall(ctx, in.Node, http.MethodPost, "/system/tls/activate", map[string]any{"spki": st.Staged.SPKI, "force": in.Force}, &act); err != nil {
		return res, err
	}
	res.Activated = true
	res.Warnings = append(res.Warnings, act.Warnings...)
	return res, nil
}

// pinSyncNodes are the node names SyncNextPins asks.
var pinSyncNodes = []string{"core-a", "core-b", "ims-a", "ims-b", "dns-a", "dns-b", "epdg-a", "epdg-b", "agw-a", "agw-b"}

// SyncNextPins asks every node EasyManager owns whether a key is staged on it
// (staged from the node's own UI, say), records it as the next pin and
// acknowledges it, so that an activation made there does not strand
// EasyManager. A node that is not owned or answers an error is skipped.
func (s *Service) SyncNextPins(ctx context.Context) {
	b := pinBook.Load()
	if b == nil {
		return
	}
	for _, node := range pinSyncNodes {
		cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		var st stagedState
		key, err := s.nodeCall(cctx, node, http.MethodGet, "/system/tls", nil, &st)
		cancel()
		if err == nil && key != "" && st.Staged == nil && b.Pin(key).NextSPKI != "" {
			// The node dropped what it staged, or activated it (the connection above then promoted it).
			b.For(key).SetNext("", "")
			continue
		}
		if err != nil || key == "" || st.Staged == nil || !st.Staged.KeyChanged {
			continue
		}
		if !b.Learn(key, st.Staged.SPKI, st.Staged.Fingerprint) {
			continue
		}
		s.o.Log.Info("pins: a node staged a new TLS key; recorded and acknowledged", "node", node)
		cctx, cancel = context.WithTimeout(ctx, 8*time.Second)
		if _, err := s.nodeCall(cctx, node, http.MethodPost, "/owner/pins/ack", map[string]string{"spki": st.Staged.SPKI}, nil); err != nil {
			s.o.Log.Warn("pins: acknowledging the staged key", "node", node, "err", err)
		}
		cancel()
	}
}

// RunPinSync looks for staged keys every 30 seconds until ctx ends.
func (s *Service) RunPinSync(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.SyncNextPins(ctx)
		}
	}
}

package fleet

// The Radio and Voice card of the Overview: the LTE/5G service status at a
// glance, worked out from what the products already report. The packet core
// is asked for GET /api/v1/core/status (NF units and RAN counters) and GET
// /api/v1/core/ran (radios, UEs, sessions per data network), the IMS for GET
// /api/v1/ims/overview (registrations per access) and GET /api/v1/ims/health
// (function states). Read-only, one or two calls per product, cached for a
// few seconds (fleet.service_interval, default 3 s) so a page of viewers costs the products nothing.

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
	"github.com/Easy5GCore/EasyManager/internal/ws"
)

// Product API paths the card reads.
const (
	PathCoreStatus = "/api/v1/core/status"
	PathCoreRAN    = "/api/v1/core/ran"
	PathIMSAccess  = "/api/v1/ims/overview"
	PathIMSHealth  = "/api/v1/ims/health"
)

// maxProductRead caps a product's answer.
const maxProductRead = 8 << 20

// Feature states.
const (
	FeatureOK       = "ok"
	FeatureDegraded = "degraded"
	FeatureDown     = "down"
	FeatureUnknown  = "unknown"
)

// Feature keys, in the order the card shows them.
const (
	Feat4G     = "4g"
	Feat5G     = "5g"
	FeatData   = "data"
	FeatVoLTE  = "volte"
	FeatVoNR   = "vonr"
	FeatVoWiFi = "vowifi"
	FeatSMS    = "sms"
)

// ServiceHint is one "Label: Value" line under a tile's number.
type ServiceHint struct {
	Label string `json:"label" example:"eNBs" doc:"What it counts, in Title Case"`
	Value string `json:"value" example:"2" doc:"Its value: a count, or Up, Down, Node A..."`
	Tone  string `json:"tone" enum:"ok,warn,err,neutral" doc:"ok (green): good; err (red): bad; warn (amber); neutral: just a fact"`
}

// ServiceFeature is one feature of the card.
type ServiceFeature struct {
	Key    string        `json:"key" enum:"4g,5g,data,volte,vonr,vowifi,sms" doc:"4g: LTE radio and attach; 5g: NR radio and registration; data: user-plane sessions; volte, vonr, vowifi: IMS registrations over LTE, NR and Wi-Fi; sms: the SMS over IMS service"`
	Label  string        `json:"label" example:"VoLTE"`
	State  string        `json:"state" enum:"ok,degraded,down,unknown" doc:"ok (green), degraded (amber), down (red), unknown (grey: the product is unreachable or does not report it)"`
	Value  *int64        `json:"value,omitempty" required:"false" doc:"The big number: UEs attached or registered, sessions, registrations, or the SMS subscribers registered. Absent when it is not known: never a made-up number"`
	Unit   string        `json:"unit" example:"UEs" doc:"What the number counts: UEs, Sessions, Registrations or Registered; empty without a number"`
	Hints  []ServiceHint `json:"hints" doc:"Short facts under the number, such as eNBs: 2 or AMF: Up"`
	Note   string        `json:"note" doc:"Why the state is not ok or unknown, in words; empty when ok"`
	Radios []string      `json:"radios" doc:"Names of the connected radios (4g: eNodeBs, 5g: gNodeBs); empty for the other features"`
}

// ServiceSource is how one product's data fared.
type ServiceSource struct {
	Product string `json:"product" enum:"core,ims" doc:"The pair read: core (the packet core) or ims (EasyIMS)"`
	OK      bool   `json:"ok" doc:"The product answered every call"`
	Error   string `json:"error,omitempty" required:"false" doc:"Why it did not, when it did not"`
}

// ServiceOverview is the Radio and Voice card.
type ServiceOverview struct {
	Adopted         bool             `json:"adopted" doc:"A cluster is adopted; false: nothing to read"`
	CheckedAt       *time.Time       `json:"checked_at,omitempty" required:"false" doc:"When the products were last read (the answer is cached for a few seconds)"`
	Features        []ServiceFeature `json:"features" doc:"The features in the order 4g, 5g, data, volte, vonr, vowifi, sms"`
	IntervalSeconds int              `json:"interval_seconds" doc:"How often the products are read (fleet.service_interval in easymanager.yaml): data older than three intervals is stale"`
	Sources         []ServiceSource  `json:"sources" doc:"One entry per product read: core, ims"`
}

// --- what the products answer (only the fields used) ---

type coreNF struct {
	NF          string `json:"nf"`
	ActiveState string `json:"active_state"`
}

type coreStatusRead struct {
	Deployed bool     `json:"deployed"`
	NFs      []coreNF `json:"nfs"`
	RAN      struct {
		ENBs        int64 `json:"enbs"`
		GNBs        int64 `json:"gnbs"`
		UEs4G       int64 `json:"ues_4g"`
		Registered5 int64 `json:"registered_5g"`
		Sessions    int64 `json:"sessions"`
	} `json:"ran"`
}

type coreRANRead struct {
	Radios []struct {
		Name    string `json:"name"`
		ID      int64  `json:"id"`
		RAT     string `json:"rat"`
		SetupOK bool   `json:"setup_ok"`
	} `json:"radios"`
	DNNs []struct {
		DNN      string `json:"dnn"`
		Sessions int64  `json:"sessions"`
	} `json:"dnns"`
	UEs []struct {
		RAT     string `json:"rat"`
		MMState string `json:"mm_state"`
	} `json:"ues"`
	UEsHidden bool `json:"ues_hidden"`
	Sources   []struct {
		Path string `json:"path"`
		OK   bool   `json:"ok"`
	} `json:"sources"`
}

type imsAccessRead struct {
	Access struct {
		Available bool   `json:"available"`
		Reason    string `json:"reason"`
		LTE       int64  `json:"lte"`
		NR        int64  `json:"nr"`
		WiFi      int64  `json:"wifi"`
	} `json:"access"`
	// Calls is the P-CSCF's calls in progress (all accesses together); nil
	// from an EasyIMS that does not report it.
	Calls *struct {
		Available bool   `json:"available"`
		Reason    string `json:"reason"`
		Value     int64  `json:"value"`
	} `json:"calls"`
	// SMS is the built-in SMSC's counters; absent or null from an older
	// EasyIMS, or while the built-in SMSC is off.
	SMS *struct {
		Available  bool   `json:"available"`
		Reason     string `json:"reason"`
		Registered int64  `json:"registered"`
		Queued     int64  `json:"queued"`
		Delivered  int64  `json:"delivered"`
		Failed     int64  `json:"failed"`
	} `json:"sms"`
}

type imsHealthRead struct {
	Deployed  bool `json:"deployed"`
	Functions []struct {
		Key    string `json:"key"`
		Name   string `json:"name"`
		Status string `json:"status"`
	} `json:"functions"`
}

// serviceInputs is everything one reading collected; a nil part was not read
// (its product's source says why).
type serviceInputs struct {
	CoreStatus *coreStatusRead
	CoreRAN    *coreRANRead // may be nil with CoreStatus set: the radio list could not be read
	IMSAccess  *imsAccessRead
	IMSHealth  *imsHealthRead
	EPDG       *Pair // the ePDG pair of the stored model; nil: none
	CoreErr    string
	IMSErr     string
}

func hint(label, value, tone string) ServiceHint {
	return ServiceHint{Label: label, Value: value, Tone: tone}
}

func upDown(up bool) ServiceHint {
	if up {
		return hint("", "Up", "ok")
	}
	return hint("", "Down", "err")
}

func nfHint(label string, up bool) ServiceHint {
	h := upDown(up)
	h.Label = label
	return h
}

// nfState finds an NF in the status: present, and active.
func nfState(nfs []coreNF, name string) (present, up bool) {
	for _, n := range nfs {
		if strings.EqualFold(n.NF, name) {
			return true, n.ActiveState == "active"
		}
	}
	return false, false
}

func num(n int64) *int64 { return &n }

func unknown(key, label, note string) ServiceFeature {
	return ServiceFeature{Key: key, Label: label, State: FeatureUnknown, Hints: []ServiceHint{}, Radios: []string{}, Note: note}
}

// worse returns the more serious of two states (unknown counts as no news).
func worse(a, b string) string {
	rank := map[string]int{FeatureOK: 1, FeatureDegraded: 2, FeatureDown: 3}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

// radioNames lists the connected radios of one RAT; a radio with no name
// shows its ID.
func radioNames(r *coreRANRead, rat string) []string {
	out := []string{}
	if r == nil {
		return out
	}
	for _, x := range r.Radios {
		if x.RAT != rat || !x.SetupOK {
			continue
		}
		n := x.Name
		if n == "" {
			n = "ID " + strconv.FormatInt(x.ID, 10)
		}
		out = append(out, n)
	}
	return out
}

// ueCount is the UEs of a RAT that are attached or registered: the list the
// core serves when the caller may read it, else the NF's own counter.
func ueCount(r *coreRANRead, rat string, counter int64) int64 {
	if r == nil || r.UEsHidden {
		return counter
	}
	for _, s := range r.Sources {
		if strings.HasSuffix(s.Path, "/ue-info") && !s.OK {
			return counter
		}
	}
	var n int64
	for _, u := range r.UEs {
		if u.RAT == rat && u.MMState == "registered" {
			n++
		}
	}
	return n
}

// radioFeature is the 4G or 5G tile.
func radioFeature(in serviceInputs, key, label, nf, radioName, rat string) ServiceFeature {
	if in.CoreStatus == nil {
		return unknown(key, label, in.CoreErr)
	}
	present, up := nfState(in.CoreStatus.NFs, nf)
	if !present {
		return unknown(key, label, strings.ToUpper(nf)+" is not deployed on the packet core")
	}
	f := ServiceFeature{Key: key, Label: label, Unit: "UEs", Radios: radioNames(in.CoreRAN, rat)}
	var radios, counter int64
	if key == Feat4G {
		radios, counter = in.CoreStatus.RAN.ENBs, in.CoreStatus.RAN.UEs4G
	} else {
		radios, counter = in.CoreStatus.RAN.GNBs, in.CoreStatus.RAN.Registered5
	}
	f.Value = num(ueCount(in.CoreRAN, rat, counter))
	f.Hints = []ServiceHint{hint(radioName, strconv.FormatInt(radios, 10), toneCount(radios)), nfHint(strings.ToUpper(nf), up)}
	switch {
	case !up:
		f.State, f.Note = FeatureDown, strings.ToUpper(nf)+" is not running"
	case radios == 0:
		f.State, f.Note = FeatureDegraded, "No "+radioName+" is connected"
	default:
		f.State = FeatureOK
	}
	return f
}

func toneCount(n int64) string {
	if n > 0 {
		return "ok"
	}
	return "err"
}

// dataFeature is the user-plane tile.
func dataFeature(in serviceInputs) ServiceFeature {
	const key, label = FeatData, "Data"
	if in.CoreStatus == nil {
		return unknown(key, label, in.CoreErr)
	}
	upfP, upfUp := nfState(in.CoreStatus.NFs, "upf")
	smfP, smfUp := nfState(in.CoreStatus.NFs, "smf")
	if !upfP && !smfP {
		return unknown(key, label, "Neither SMF nor UPF is deployed on the packet core")
	}
	f := ServiceFeature{Key: key, Label: label, Unit: "Sessions", Value: num(in.CoreStatus.RAN.Sessions), Radios: []string{},
		Hints: []ServiceHint{nfHint("UPF", upfUp), nfHint("SMF", smfUp)}}
	if in.CoreRAN != nil {
		for _, d := range in.CoreRAN.DNNs {
			if strings.EqualFold(d.DNN, "ims") {
				f.Hints = []ServiceHint{nfHint("UPF", upfUp), hint("IMS Sessions", strconv.FormatInt(d.Sessions, 10), "neutral")}
			}
		}
	}
	switch {
	case !upfUp:
		f.State, f.Note = FeatureDown, "The UPF is not running"
	case !smfUp:
		f.State, f.Note = FeatureDown, "The SMF is not running"
	default:
		f.State = FeatureOK
	}
	return f
}

// imsState is the state of the IMS functions that carry a registration
// (P-, I-, S-CSCF and the HSS) and the P-CSCF's own.
func imsState(h *imsHealthRead) (state string, pcscfUp bool, note string) {
	state = FeatureUnknown
	var bad []string
	for _, fn := range h.Functions {
		switch fn.Key {
		case "pcscf", "icscf", "scscf", "hss":
		default:
			continue
		}
		name := fn.Name
		if name == "" {
			name = strings.ToUpper(fn.Key)
		}
		switch fn.Status {
		case "ok":
			state = worse(state, FeatureOK)
			if fn.Key == "pcscf" {
				pcscfUp = true
			}
		case "warn":
			state = worse(state, FeatureDegraded)
			bad = append(bad, name+" reports a warning")
			if fn.Key == "pcscf" {
				pcscfUp = true
			}
		case "down":
			state = worse(state, FeatureDown)
			bad = append(bad, name+" is down")
		}
	}
	return state, pcscfUp, strings.Join(bad, "; ")
}

// voiceFeature is the VoLTE, VoNR or VoWiFi tile.
func voiceFeature(in serviceInputs, key, label string, count func(*imsAccessRead) int64, radio Feature3) ServiceFeature {
	if in.IMSAccess == nil || in.IMSHealth == nil {
		return unknown(key, label, in.IMSErr)
	}
	if !in.IMSAccess.Access.Available {
		reason := in.IMSAccess.Access.Reason
		if reason == "" {
			reason = "EasyIMS does not report registrations per access"
		}
		return unknown(key, label, reason)
	}
	state, pcscfUp, note := imsState(in.IMSHealth)
	if state == FeatureUnknown {
		return unknown(key, label, "EasyIMS reports no CSCF state")
	}
	f := ServiceFeature{Key: key, Label: label, Unit: "Registrations", Value: num(count(in.IMSAccess)), Radios: []string{}}
	f.Hints = []ServiceHint{nfHint("P-CSCF", pcscfUp)}
	// The call count is the P-CSCF's, over every access: a hint, and only
	// when EasyIMS reports one (an older one, or a stopped P-CSCF, does not).
	if c := in.IMSAccess.Calls; c != nil && c.Available {
		f.Hints = append(f.Hints, hint("Calls (All Accesses)", strconv.FormatInt(c.Value, 10), "neutral"))
	}
	f.State, f.Note = state, note
	// The access must work for registrations to come: the radio side of the
	// core (or the ePDG for Wi-Fi) down takes the voice service down with it.
	if radio != nil {
		h, st, n := radio(in)
		if h.Label != "" {
			f.Hints = append(f.Hints, h)
		}
		if st != FeatureOK && st != FeatureUnknown {
			f.State = worse(f.State, FeatureDegraded)
			if f.Note == "" {
				f.Note = n
			} else {
				f.Note += "; " + n
			}
		}
	}
	return f
}

// Feature3 reports the access side a voice feature depends on: a hint, its
// state and why it is not ok.
type Feature3 func(serviceInputs) (ServiceHint, string, string)

func radioDep(key, label, nf, radioName, rat string) Feature3 {
	return func(in serviceInputs) (ServiceHint, string, string) {
		if in.CoreStatus == nil {
			return ServiceHint{}, FeatureUnknown, ""
		}
		f := radioFeature(in, key, label, nf, radioName, rat)
		return nfHint(strings.ToUpper(nf), f.State != FeatureDown && f.State != FeatureUnknown), f.State, label + " access: " + f.Note
	}
}

func epdgDep(in serviceInputs) (ServiceHint, string, string) {
	p := in.EPDG
	if p == nil || p.State == "absent" || p.State == "" {
		return ServiceHint{}, FeatureUnknown, ""
	}
	h := hint("ePDG", "Not Reported", "neutral")
	if p.Active != "" {
		h = hint("ePDG", "Node "+strings.ToUpper(p.Active), "ok")
	}
	switch p.State {
	case FeatureOK:
		return h, FeatureOK, ""
	case FeatureDown:
		h.Tone = "err"
		return h, FeatureDown, "The ePDG pair is down"
	case FeatureDegraded:
		h.Tone = "warn"
		return h, FeatureDegraded, "The ePDG pair is degraded"
	}
	return h, FeatureUnknown, ""
}

// smsFeature is the SMS over IMS tile: the SMSC's function state in the
// IMS health, with the SMSC's counts when the IMS overview reports them.
func smsFeature(in serviceInputs) ServiceFeature {
	const key, label = FeatSMS, "SMS"
	if in.IMSHealth == nil {
		return unknown(key, label, in.IMSErr)
	}
	for _, fn := range in.IMSHealth.Functions {
		if fn.Key != "smsc" {
			continue
		}
		f := ServiceFeature{Key: key, Label: label, Hints: []ServiceHint{}, Radios: []string{}}
		switch fn.Status {
		case "ok":
			f.State, f.Hints = FeatureOK, []ServiceHint{nfHint("SMSC", true)}
		case "warn":
			f.State, f.Note, f.Hints = FeatureDegraded, "The SMSC reports a warning", []ServiceHint{hint("SMSC", "Warning", "warn")}
		case "down":
			f.State, f.Note, f.Hints = FeatureDown, "The SMSC is down", []ServiceHint{nfHint("SMSC", false)}
		default:
			return unknown(key, label, "The SMSC is switched off")
		}
		// The counts, when EasyIMS reports them and the SMSC answered.
		if in.IMSAccess != nil && in.IMSAccess.SMS != nil && in.IMSAccess.SMS.Available {
			c := in.IMSAccess.SMS
			f.Value, f.Unit = num(c.Registered), "Registered"
			f.Hints = append(f.Hints, hint("Queued", strconv.FormatInt(c.Queued, 10), "neutral"))
			if c.Failed > 0 {
				f.Hints = append(f.Hints, hint("Failed", strconv.FormatInt(c.Failed, 10), "warn"))
			}
		}
		return f
	}
	return unknown(key, label, "EasyIMS runs no SMSC")
}

// buildService works the card out from what was read: pure, so it is
// tested with fake product answers.
func buildService(in serviceInputs) []ServiceFeature {
	return []ServiceFeature{
		radioFeature(in, Feat4G, "4G", "mme", "eNBs", "4g"),
		radioFeature(in, Feat5G, "5G", "amf", "gNBs", "5g"),
		dataFeature(in),
		voiceFeature(in, FeatVoLTE, "VoLTE", func(a *imsAccessRead) int64 { return a.Access.LTE }, radioDep(Feat4G, "4G", "mme", "eNBs", "4g")),
		voiceFeature(in, FeatVoNR, "VoNR", func(a *imsAccessRead) int64 { return a.Access.NR }, radioDep(Feat5G, "5G", "amf", "gNBs", "5g")),
		voiceFeature(in, FeatVoWiFi, "VoWiFi", func(a *imsAccessRead) int64 { return a.Access.WiFi }, epdgDep),
		smsFeature(in),
	}
}

// --- reading ---

// readCore reads the packet core's two answers through the pinned core nodes.
func (s *Service) readCore(ctx context.Context, in *serviceInputs) error {
	var st coreStatusRead
	var ran coreRANRead
	cctx, cancel := context.WithTimeout(ctx, s.o.Timeout)
	defer cancel()
	if _, err := s.try(cctx, failsOver, func(c *Core) error {
		st = coreStatusRead{}
		return c.do(cctx, http.MethodGet, PathCoreStatus, nil, &st, maxProductRead, "config.read")
	}); err != nil {
		return err
	}
	in.CoreStatus = &st
	// The radio list is a bonus: names, UE lists, sessions per data network.
	if _, err := s.try(cctx, failsOver, func(c *Core) error {
		ran = coreRANRead{}
		return c.do(cctx, http.MethodGet, PathCoreRAN, nil, &ran, maxProductRead, "config.read")
	}); err == nil {
		in.CoreRAN = &ran
	}
	return nil
}

// readIMS reads EasyIMS's two answers from its active node with the owner token.
func (s *Service) readIMS(ctx context.Context, in *serviceInputs) error {
	t, err := s.ConsoleTarget(ctx, "ims")
	if err != nil {
		return err
	}
	if !t.Known {
		return errors.New("EasyManager does not know EasyIMS's active node yet")
	}
	s.mu.Lock()
	st := s.owners[cluster.KindIMS]
	s.mu.Unlock()
	if st == nil {
		return &NotOwnedError{Product: cluster.KindIMS, Needs: cluster.KindIMS}
	}
	c, err := NewCore(t.Base, t.Pin, st.token, s.o.Timeout)
	if err != nil {
		return err
	}
	return readIMSFrom(ctx, c, s.o.Timeout, in)
}

func readIMSFrom(ctx context.Context, c *Core, timeout time.Duration, in *serviceInputs) error {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var acc imsAccessRead
	var h imsHealthRead
	var wg sync.WaitGroup
	var e1, e2 error
	wg.Add(2)
	go func() {
		defer wg.Done()
		e1 = c.do(cctx, http.MethodGet, PathIMSAccess, nil, &acc, maxProductRead, "services.read")
	}()
	go func() {
		defer wg.Done()
		e2 = c.do(cctx, http.MethodGet, PathIMSHealth, nil, &h, maxProductRead, "services.read")
	}()
	wg.Wait()
	if e1 != nil {
		return e1
	}
	if e2 != nil {
		return e2
	}
	in.IMSAccess, in.IMSHealth = &acc, &h
	return nil
}

// words turns a read failure into a sentence for a feature's note.
func words(product string, err error) string {
	var ne *NotOwnedError
	var ce *CoreError
	switch {
	case errors.As(err, &ne):
		return ne.Error()
	case errors.As(err, &ce):
		return product + ": " + ce.Error()
	}
	return fmt.Sprintf("%s could not be reached: %v", product, err)
}

// ServiceOverview reads the Radio and Voice card; the answer is cached for a
// few seconds and shared by every caller.
func (s *Service) ServiceOverview(ctx context.Context) ServiceOverview {
	return s.readService(ctx, false)
}

// TopicStatusService carries the Radio and Voice card to the browser: a
// "changed" event with the whole card when a value changed, and a tiny
// "checked" event (its time only) after a read that found nothing new, so
// the page can tell live data from stale.
const TopicStatusService = "status:service"

// RunService reads the products every ServiceInterval while a browser listens
// on status:service and publishes what changed; it returns when ctx ends.
func (s *Service) RunService(ctx context.Context) {
	if s.o.Hub == nil {
		return
	}
	t := time.NewTicker(s.o.ServiceInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if s.o.Hub.Subscribers(TopicStatusService) == 0 {
			continue
		}
		out := s.readService(ctx, true)
		if !out.Adopted || out.CheckedAt == nil {
			continue
		}
		s.svcMu.Lock()
		changed := s.svcChanged
		s.svcMu.Unlock()
		if changed {
			s.o.Hub.Publish(ws.Event{Topic: TopicStatusService, Type: "changed", TS: *out.CheckedAt, Data: out})
		} else {
			s.o.Hub.Publish(ws.Event{Topic: TopicStatusService, Type: "checked", TS: *out.CheckedAt, Data: map[string]any{"checked_at": out.CheckedAt}})
		}
	}
}

// readService reads the card; force skips the cache.
func (s *Service) readService(ctx context.Context, force bool) ServiceOverview {
	s.svcMu.Lock()
	defer s.svcMu.Unlock()
	s.mu.Lock()
	a := s.cur
	s.mu.Unlock()
	if a == nil {
		return ServiceOverview{Features: []ServiceFeature{}, Sources: []ServiceSource{}, IntervalSeconds: int(s.o.ServiceInterval / time.Second)}
	}
	if !force && s.svc != nil && s.svcFor == a && s.o.Now().Sub(*s.svc.CheckedAt) < s.o.ServiceInterval {
		return *s.svc
	}
	in := serviceInputs{}
	_, pairs, _ := loadModel(ctx, s.o.DB)
	in.EPDG = findPair(pairs, cluster.KindEPDG)
	var wg sync.WaitGroup
	var coreErr, imsErr error
	wg.Add(2)
	go func() { defer wg.Done(); coreErr = s.readCore(ctx, &in) }()
	go func() { defer wg.Done(); imsErr = s.readIMS(ctx, &in) }()
	wg.Wait()
	out := ServiceOverview{Adopted: true, IntervalSeconds: int(s.o.ServiceInterval / time.Second), Sources: []ServiceSource{{Product: "core", OK: coreErr == nil}, {Product: "ims", OK: imsErr == nil}}}
	if coreErr != nil {
		in.CoreErr = words("The packet core", coreErr)
		out.Sources[0].Error = in.CoreErr
	}
	if imsErr != nil {
		in.IMSErr = words("EasyIMS", imsErr)
		out.Sources[1].Error = in.IMSErr
	}
	out.Features = buildService(in)
	now := s.o.Now().UTC()
	out.CheckedAt = &now
	// What the page shows, without the time of the read: a change is when this differs.
	cmp := out
	cmp.CheckedAt = nil
	b, _ := json.Marshal(cmp)
	sum := sha256.Sum256(b)
	s.svcChanged = s.svcFor != a || sum != s.svcSum
	s.svcSum = sum
	s.svc, s.svcFor = &out, a
	return out
}

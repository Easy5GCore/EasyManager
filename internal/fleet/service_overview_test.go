package fleet

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func jsonOf[T any](t *testing.T, s string) *T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatal(err)
	}
	return &v
}

const coreStatusJSON = `{"deployed":true,"nfs":[
 {"nf":"mme","active_state":"active"},{"nf":"amf","active_state":"active"},{"nf":"smf","active_state":"active"},
 {"nf":"upf","active_state":"active"},{"nf":"pcrf","active_state":"active"}],
 "ran":{"enbs":2,"gnbs":1,"ues_4g":3,"registered_5g":4,"sessions":9}}`

const coreRANJSON = `{"radios":[
 {"name":"enb-lab-1","id":1,"rat":"4g","setup_ok":true},{"name":"","id":77,"rat":"4g","setup_ok":true},
 {"name":"gnb-lab-1","id":5,"rat":"5g","setup_ok":true},{"name":"gone","id":6,"rat":"5g","setup_ok":false}],
 "dnns":[{"dnn":"internet","sessions":6},{"dnn":"ims","sessions":3}],
 "ues":[{"rat":"4g","mm_state":"registered"},{"rat":"4g","mm_state":"registered"},{"rat":"4g","mm_state":"registered"},{"rat":"4g","mm_state":"registered"},
  {"rat":"4g","mm_state":"deregistered"},{"rat":"5g","mm_state":"registered"},{"rat":"wifi","mm_state":"registered"}],
 "ues_hidden":false,"sources":[{"path":"/ue-info","ok":true}]}`

const imsAccessJSON = `{"access":{"available":true,"lte":5,"nr":2,"wifi":1}}`

const imsHealthJSON = `{"deployed":true,"functions":[
 {"key":"pcscf","name":"P-CSCF","status":"ok"},{"key":"icscf","name":"I-CSCF","status":"ok"},
 {"key":"scscf","name":"S-CSCF","status":"ok"},{"key":"hss","name":"HSS","status":"ok"},{"key":"smsc","name":"SMSC","status":"ok"}]}`

func goodInputs(t *testing.T) serviceInputs {
	return serviceInputs{
		CoreStatus: jsonOf[coreStatusRead](t, coreStatusJSON),
		CoreRAN:    jsonOf[coreRANRead](t, coreRANJSON),
		IMSAccess:  jsonOf[imsAccessRead](t, imsAccessJSON),
		IMSHealth:  jsonOf[imsHealthRead](t, imsHealthJSON),
		EPDG:       &Pair{Kind: "epdg", State: "ok", Active: "b"},
	}
}

func byKey(fs []ServiceFeature, k string) ServiceFeature {
	for _, f := range fs {
		if f.Key == k {
			return f
		}
	}
	return ServiceFeature{}
}

func TestBuildServiceAllGood(t *testing.T) {
	fs := buildService(goodInputs(t))
	if len(fs) != 7 {
		t.Fatalf("features: %d", len(fs))
	}
	for _, f := range fs {
		if f.State != FeatureOK {
			t.Errorf("%s: %s (%s)", f.Key, f.State, f.Note)
		}
	}
	g4 := byKey(fs, Feat4G)
	// 4 registered 4G UEs from the list (the deregistered one is not attached).
	if g4.Value == nil || *g4.Value != 4 {
		t.Errorf("4g value: %v", g4.Value)
	}
	if strings.Join(g4.Radios, ",") != "enb-lab-1,ID 77" || g4.Hints[0].Label != "eNBs" || g4.Hints[0].Value != "2" {
		t.Errorf("4g radios/hints: %v %v", g4.Radios, g4.Hints)
	}
	if v := byKey(fs, Feat5G).Value; v == nil || *v != 1 {
		t.Errorf("5g value: %v", v)
	}
	d := byKey(fs, FeatData)
	if *d.Value != 9 || d.Hints[1].Label != "IMS Sessions" || d.Hints[1].Value != "3" {
		t.Errorf("data: %v %v", *d.Value, d.Hints)
	}
	if *byKey(fs, FeatVoLTE).Value != 5 || *byKey(fs, FeatVoNR).Value != 2 || *byKey(fs, FeatVoWiFi).Value != 1 {
		t.Error("registrations")
	}
	w := byKey(fs, FeatVoWiFi)
	if w.Hints[1].Label != "ePDG" || w.Hints[1].Value != "Node B" {
		t.Errorf("vowifi hints: %v", w.Hints)
	}
	if byKey(fs, FeatSMS).Value != nil {
		t.Error("sms must have no number")
	}
}

func TestBuildServiceCountersWhenUEsHidden(t *testing.T) {
	in := goodInputs(t)
	in.CoreRAN.UEsHidden = true
	fs := buildService(in)
	if v := *byKey(fs, Feat4G).Value; v != 3 {
		t.Errorf("4g counter fallback: %d", v)
	}
	if v := *byKey(fs, Feat5G).Value; v != 4 {
		t.Errorf("5g counter fallback: %d", v)
	}
	in.CoreRAN = nil
	if v := *byKey(buildService(in), Feat4G).Value; v != 3 {
		t.Errorf("no radio list: %d", v)
	}
}

func TestBuildServiceCoreDownIsUnknownCoreSideButImsStays(t *testing.T) {
	in := goodInputs(t)
	in.CoreStatus, in.CoreRAN, in.CoreErr = nil, nil, "The packet core could not be reached"
	fs := buildService(in)
	for _, k := range []string{Feat4G, Feat5G, FeatData} {
		f := byKey(fs, k)
		if f.State != FeatureUnknown || f.Value != nil || f.Note == "" {
			t.Errorf("%s: %+v", k, f)
		}
	}
	if f := byKey(fs, FeatVoLTE); f.State != FeatureOK || *f.Value != 5 {
		t.Errorf("volte: %+v", f)
	}
}

func TestBuildServiceImsDownIsUnknownVoice(t *testing.T) {
	in := goodInputs(t)
	in.IMSAccess, in.IMSHealth, in.IMSErr = nil, nil, "EasyIMS could not be reached"
	fs := buildService(in)
	for _, k := range []string{FeatVoLTE, FeatVoNR, FeatVoWiFi, FeatSMS} {
		f := byKey(fs, k)
		if f.State != FeatureUnknown || f.Value != nil || f.Note != "EasyIMS could not be reached" {
			t.Errorf("%s: %+v", k, f)
		}
	}
	if byKey(fs, Feat4G).State != FeatureOK {
		t.Error("4g unaffected")
	}
}

func TestBuildServiceDegradedAndDown(t *testing.T) {
	in := goodInputs(t)
	in.CoreStatus.RAN.ENBs = 0
	in.CoreStatus.NFs[1].ActiveState = "failed" // AMF
	in.CoreStatus.NFs[3].ActiveState = "inactive"
	in.IMSHealth.Functions[2].Status = "warn" // S-CSCF
	in.EPDG.State = "down"
	fs := buildService(in)
	if f := byKey(fs, Feat4G); f.State != FeatureDegraded || !strings.Contains(f.Note, "eNBs") {
		t.Errorf("4g: %+v", f)
	}
	if f := byKey(fs, Feat5G); f.State != FeatureDown {
		t.Errorf("5g: %+v", f)
	}
	if f := byKey(fs, FeatData); f.State != FeatureDown {
		t.Errorf("data: %+v", f)
	}
	// VoLTE: S-CSCF warns, and no eNB is connected.
	if f := byKey(fs, FeatVoLTE); f.State != FeatureDegraded {
		t.Errorf("volte: %+v", f)
	}
	// VoNR: the AMF is down, so voice over NR is not ok either.
	if f := byKey(fs, FeatVoNR); f.State != FeatureDegraded || !strings.Contains(f.Note, "5G") {
		t.Errorf("vonr: %+v", f)
	}
	if f := byKey(fs, FeatVoWiFi); f.State != FeatureDegraded || f.Hints[1].Tone != "err" {
		t.Errorf("vowifi: %+v", f)
	}
	in.IMSHealth.Functions[0].Status = "down" // P-CSCF
	if f := byKey(buildService(in), FeatVoLTE); f.State != FeatureDown || f.Hints[0].Value != "Down" {
		t.Errorf("volte pcscf down: %+v", f)
	}
}

func TestBuildServiceNotReported(t *testing.T) {
	in := goodInputs(t)
	in.CoreStatus.NFs = in.CoreStatus.NFs[2:] // no MME, no AMF
	in.IMSAccess.Access.Available = false
	in.IMSAccess.Access.Reason = "no monitoring"
	in.IMSHealth.Functions = in.IMSHealth.Functions[:4] // no SMSC
	in.EPDG = nil
	fs := buildService(in)
	for _, k := range []string{Feat4G, Feat5G, FeatVoLTE, FeatSMS} {
		if f := byKey(fs, k); f.State != FeatureUnknown || f.Value != nil {
			t.Errorf("%s: %+v", k, f)
		}
	}
	if f := byKey(fs, FeatVoLTE); f.Note != "no monitoring" {
		t.Errorf("reason: %q", f.Note)
	}
	in.IMSAccess.Access.Available = true
	if f := byKey(buildService(in), FeatVoWiFi); f.State != FeatureOK || len(f.Hints) != 1 {
		t.Errorf("no ePDG: %+v", f)
	}
}

func TestReadIMSFrom(t *testing.T) {
	// readIMSFrom reads the two endpoints concurrently, so the handler runs on
	// several goroutines at once: the hit list needs its lock.
	var (
		mu   sync.Mutex
		hits []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits = append(hits, r.URL.Path)
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case PathIMSAccess:
			_, _ = w.Write([]byte(imsAccessJSON))
		case PathIMSHealth:
			_, _ = w.Write([]byte(imsHealthJSON))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	hitCount := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(hits)
	}
	c := &Core{Base: srv.URL, Token: "tok", HTTP: srv.Client()}
	var in serviceInputs
	if err := readIMSFrom(context.Background(), c, time.Second, &in); err != nil {
		t.Fatal(err)
	}
	if in.IMSAccess.Access.LTE != 5 || len(in.IMSHealth.Functions) != 5 || hitCount() != 2 {
		t.Errorf("read: %+v hits %v", in, hits)
	}
	// A refused token: nothing is set, the error says 403/401 and the feature is unknown.
	c.Token = "bad"
	in = serviceInputs{}
	err := readIMSFrom(context.Background(), c, time.Second, &in)
	if err == nil || in.IMSAccess != nil {
		t.Fatalf("want an error, got %v", err)
	}
	in.IMSErr = words("EasyIMS", err)
	if f := byKey(buildService(in), FeatVoLTE); f.State != FeatureUnknown || !strings.Contains(f.Note, "EasyIMS") {
		t.Errorf("%+v", f)
	}
	// A product that is down.
	srv.Close()
	if err := readIMSFrom(context.Background(), c, time.Second, &in); err == nil {
		t.Error("closed server answered")
	}
}

func TestBuildServiceImsCounters(t *testing.T) {
	// Absent (an older EasyIMS) and null: no calls hint, no SMS number.
	for _, js := range []string{imsAccessJSON, `{"access":{"available":true,"lte":5,"nr":2,"wifi":1},"calls":null,"sms":null}`} {
		in := goodInputs(t)
		in.IMSAccess = jsonOf[imsAccessRead](t, js)
		fs := buildService(in)
		if h := byKey(fs, FeatVoLTE).Hints; len(h) != 2 || h[0].Label != "P-CSCF" {
			t.Errorf("hints without calls: %v", h)
		}
		if f := byKey(fs, FeatSMS); f.Value != nil || f.State != FeatureOK {
			t.Errorf("sms: %+v", f)
		}
	}
	// Present.
	in := goodInputs(t)
	in.IMSAccess = jsonOf[imsAccessRead](t, `{"access":{"available":true,"lte":5,"nr":2,"wifi":1},
	 "calls":{"available":true,"value":3},"sms":{"available":true,"registered":4,"queued":2,"delivered":9,"failed":1}}`)
	fs := buildService(in)
	for _, k := range []string{FeatVoLTE, FeatVoNR, FeatVoWiFi} {
		var got string
		for _, h := range byKey(fs, k).Hints {
			if h.Label == "Calls (All Accesses)" {
				got = h.Value
			}
		}
		if got != "3" {
			t.Errorf("%s calls: %q", k, got)
		}
	}
	m := byKey(fs, FeatSMS)
	if m.Value == nil || *m.Value != 4 || m.Unit != "Registered" || m.State != FeatureOK || len(m.Hints) != 3 || m.Hints[1].Value != "2" {
		t.Errorf("sms: %+v", m)
	}
	// Counters unavailable (SMSC not answering): the state stays, no numbers.
	in.IMSAccess = jsonOf[imsAccessRead](t, `{"access":{"available":true,"lte":5,"nr":2,"wifi":1},
	 "calls":{"available":false,"reason":"P-CSCF isn't answering"},"sms":{"available":false,"reason":"x"}}`)
	fs = buildService(in)
	if f := byKey(fs, FeatSMS); f.Value != nil || f.State != FeatureOK {
		t.Errorf("sms unavailable: %+v", f)
	}
	if h := byKey(fs, FeatVoLTE).Hints; len(h) != 2 {
		t.Errorf("calls unavailable: %v", h)
	}
}

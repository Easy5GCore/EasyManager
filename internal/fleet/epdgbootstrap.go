package fleet

// The ePDG pair bootstrap as one EasyManager job: two claimed single ePDG nodes become an HA pair entirely through
// their management APIs (easycore-epdg-api), in the kit's documented order (EasyCore-ePDG deploy/README.md, HA pair):
//
//	the controller on both; the pair key from A to B, age-encrypted to a one-use recipient B made (it never crosses in
//	the clear, and EasyManager carries ciphertext only); the pair settings in each site file; the single node's own
//	unit stopped; network.sh, install.sh and pair.sh render on both (apply, then confirm); pair.sh init; the HA check;
//	easycore-ha enabled and started on A, then B; B a standby that can take over.
//
// Then the pair's switchover key goes to the core (PUT /ha/cluster/epdg/switchover-key), so the core's diagrams can
// still Make Active the ePDG. The key is never written to the job: only its ID is.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/jobs"
)

// ErrBootstrapRunning: one pair bootstrap runs at a time.
var ErrBootstrapRunning = errors.New("an ePDG pair bootstrap is running already: wait for it to finish")

// EpdgBootstrapNode is what a pair node needs that its single-node site file does not have.
type EpdgBootstrapNode struct {
	// Loopback is the node's own /32, announced into OSPF (NODE_LOOPBACK).
	Loopback string `json:"loopback"`
	// LinkIP is the node's address on the pair link ha0 (LINK_IP), a /32 of its own, never announced.
	LinkIP string `json:"link_ip"`
	// UpstreamRID is the OSPF router ID of the upstream router the controller walks to (UPSTREAM_RID).
	UpstreamRID string `json:"upstream_rid"`
	// WGPort is the UDP port of the WireGuard link (WG_PORT; 0: the kit's default 51820).
	WGPort int `json:"wg_port,omitempty"`
}

// EpdgBootstrapRequest asks for the bootstrap.
type EpdgBootstrapRequest struct {
	A, B EpdgBootstrapNode
	// NoCore leaves the switchover key out of the core (the pair is built, the hand-over is done later).
	NoCore bool
	By     uint64
}

// EpdgBootstrapAPI is what the bootstrap needs: the nodes' management APIs and the core's key endpoint.
type EpdgBootstrapAPI interface {
	EpdgCaller
	PutEpdgSwitchoverKey(ctx context.Context, key string) error
}

// stackKeys are the site keys that must be the same on both nodes (the stack the pair shares).
var stackKeys = []string{"EPDG_IP", "AAA_IP", "PGW_GTPC_IP", "MCC", "MNC", "XDP_MODE", "OSPF_AREA", "OSPF_IMPORT_NETS", "OSPF_DENY_NETS", "SERVICE_IPS_EXTRA", "WIFI_ROUTES"}

// mustHave are the keys a single node's site file needs before it can be paired.
var mustHave = []string{"NODE_NAME", "MGMT_IP", "TRANSIT_IF", "TRANSIT_IP", "TRANSIT_GW", "XDP_IF", "EPDG_IP", "AAA_IP", "PGW_GTPC_IP", "MCC", "MNC", "OSPF_IMPORT_NETS"}

// BootProfile is what differs between the kits the bootstrap pairs (the ePDG kit and the Wi-Fi gateway kit share
// the HA API and the pair order: EasyCore-HA's kit API).
type BootProfile struct {
	// Name is the product in messages ("ePDG", "Wi-Fi gateway").
	Name string
	// SettingsPage names the page the operator fixes a site key on.
	SettingsPage string
	// StackKeys must be equal on both nodes; MustHave must be set on each before pairing.
	StackKeys, MustHave []string
	// Unit is the single node's own stack unit, stopped before the pair starts.
	Unit string
	// HandKey gives the core the switchover key at the end (the ePDG: the core's diagrams switch it). The Wi-Fi
	// gateway is switched by EasyManager itself, so the key stays with the nodes.
	HandKey bool
}

// EpdgProfile is the ePDG kit's.
var EpdgProfile = BootProfile{Name: "ePDG", SettingsPage: "ePDG Settings page", StackKeys: stackKeys, MustHave: mustHave, Unit: "easycore-epdg.service", HandKey: true}

// EpdgBootstrap is one bootstrap.
type EpdgBootstrap struct {
	API   EpdgBootstrapAPI
	Clock Clock
	Req   EpdgBootstrapRequest
	// Prof is the kit's profile (nil: the ePDG's).
	Prof *BootProfile

	Poll              time.Duration
	JobTimeout        time.Duration // a short job (init, apply, a unit action)
	ControllerTimeout time.Duration // pair.sh controller builds easycore-ha
	CheckTimeout      time.Duration
	StartTimeout      time.Duration // a node's controller reaches its role
	SyncTimeout       time.Duration // the standby gets the files and the image

	u    *EpdgUpgrade // the wait helper (until, get)
	site map[string]map[string]string
	wg   map[string]string
}

// NewEpdgBootstrap has the production timings.
func NewEpdgBootstrap(api EpdgBootstrapAPI, req EpdgBootstrapRequest) *EpdgBootstrap {
	return &EpdgBootstrap{API: api, Clock: realClock{}, Req: req, Poll: 3 * time.Second, JobTimeout: 15 * time.Minute, ControllerTimeout: 30 * time.Minute,
		CheckTimeout: 2 * time.Minute, StartTimeout: 5 * time.Minute, SyncTimeout: 30 * time.Minute}
}

func (b *EpdgBootstrap) prof() *BootProfile {
	if b.Prof == nil {
		return &EpdgProfile
	}
	return b.Prof
}

func (b *EpdgBootstrap) helper() *EpdgUpgrade {
	if b.u == nil {
		b.u = &EpdgUpgrade{API: b.API, Clock: b.Clock, Poll: b.Poll}
	}
	return b.u
}

func (b *EpdgBootstrap) node(l string) EpdgBootstrapNode {
	if l == "a" {
		return b.Req.A
	}
	return b.Req.B
}

func peerOf(l string) string {
	if l == "a" {
		return "b"
	}
	return "a"
}

// Steps are the job's steps, in the kit's order.
func (b *EpdgBootstrap) Steps() []jobs.Step {
	st := func(name string, f func(context.Context, func(string)) error) jobs.Step {
		return jobs.Step{Name: name, Do: func(sc *jobs.StepContext) error { return f(sc, sc.Detail) }}
	}
	steps := []jobs.Step{
		st("Check both nodes", b.preflight),
		st("Build the HA controller on both nodes", b.controllers),
		st("Move the pair key to node B, encrypted", b.pairKey),
		st("Write the pair settings on both nodes", b.writeSites),
		st("Stop the single-node stack", b.stopSingle),
		st("Apply the network and render the pair files", b.apply),
		st("Initialise both nodes", b.initNodes),
		st("Check the HA configuration of both nodes", b.checkHA),
		st("Start the controller: node A, then node B", b.startPair),
		st("Wait for node B to be a standby that can take over", b.waitStandby),
	}
	if b.prof().HandKey {
		steps = append(steps, st("Give the core the switchover key", b.handKey))
	}
	return steps
}

// ---- helpers

type settingsView struct {
	Values         map[string]string `json:"values"`
	Hash           string            `json:"hash"`
	PendingConfirm any               `json:"pending_confirm"`
	Validation     []string          `json:"validation"`
}

func (b *EpdgBootstrap) settings(ctx context.Context, n string) (*settingsView, error) {
	var v settingsView
	if err := b.helper().get(ctx, n, "/api/v1/settings", &v); err != nil {
		return nil, fmt.Errorf("node %s: its settings cannot be read: %w", up(n), err)
	}
	return &v, nil
}

type haPairView struct {
	Paired      bool   `json:"paired"`
	WGPublicKey string `json:"wg_public_key"`
	PairKey     bool   `json:"pair_key_present"`
	Status      struct {
		Role     string `json:"role"`
		Eligible bool   `json:"eligible"`
	} `json:"status"`
	Check struct {
		OK     bool   `json:"ok"`
		Output string `json:"output"`
	} `json:"check"`
}

func (b *EpdgBootstrap) haView(ctx context.Context, n string) (*haPairView, error) {
	var h haPairView
	if err := b.helper().get(ctx, n, "/api/v1/ha", &h); err != nil {
		return nil, fmt.Errorf("node %s: %w", up(n), err)
	}
	return &h, nil
}

// waitJob follows a node's job to its end.
func (b *EpdgBootstrap) waitJob(ctx context.Context, node, id, what string, timeout time.Duration) error {
	u := b.helper()
	err := u.until(ctx, timeout, func() error {
		var j struct {
			State string   `json:"state"`
			Error string   `json:"error"`
			Log   []string `json:"log"`
		}
		if err := u.get(ctx, node, "/api/v1/jobs/"+id, &j); err != nil {
			var ee *EpdgError
			if errors.As(err, &ee) && ee.Status == http.StatusNotFound {
				return &stopError{fmt.Errorf("node %s: the job for %q is gone from the node (its API restarted and lost it): check the node and run the bootstrap again", up(node), what)}
			}
			return err
		}
		switch j.State {
		case "done":
			return nil
		case "failed":
			return &stopError{fmt.Errorf("node %s: %s failed: %s", up(node), what, strings.TrimSpace(j.Error+" "+lastLines(j.Log, 3)))}
		}
		return errors.New(what + " is " + j.State)
	})
	var stop *stopError
	if errors.As(err, &stop) {
		return stop.err
	}
	if err != nil {
		return fmt.Errorf("node %s: %s: %w", up(node), what, err)
	}
	return nil
}

// post starts a job on a node and returns its id.
func (b *EpdgBootstrap) post(ctx context.Context, node, path string, body any) (string, error) {
	var r struct {
		JobID string `json:"job_id"`
	}
	if body == nil {
		body = map[string]any{}
	}
	if err := b.API.EpdgCall(ctx, node, http.MethodPost, path, body, &r); err != nil {
		return "", fmt.Errorf("node %s refused %s: %w", up(node), path, err)
	}
	if r.JobID == "" {
		return "", fmt.Errorf("node %s answered %s without a job", up(node), path)
	}
	return r.JobID, nil
}

// both starts the same job on both nodes and waits for both (a failure on either stops the step).
func (b *EpdgBootstrap) both(ctx context.Context, path string, body any, what string, timeout time.Duration) error {
	ids := map[string]string{}
	for _, n := range []string{"a", "b"} {
		id, err := b.post(ctx, n, path, body)
		if err != nil {
			return err
		}
		ids[n] = id
	}
	for _, n := range []string{"a", "b"} {
		if err := b.waitJob(ctx, n, ids[n], what, timeout); err != nil {
			return err
		}
	}
	return nil
}

// ---- steps

func (b *EpdgBootstrap) preflight(ctx context.Context, detail func(string)) error {
	owned := b.API.EpdgOwnedNodes()
	if len(owned) != 2 {
		return fmt.Errorf("EasyManager must own both %s nodes: claim each single node on Adopt and Own (node A and node B) first", b.prof().Name)
	}
	if err := checkBootstrapRequest(b.Req); err != nil {
		return err
	}
	b.site, b.wg = map[string]map[string]string{}, map[string]string{}
	for _, n := range []string{"a", "b"} {
		h, err := b.haView(ctx, n)
		if err != nil {
			return fmt.Errorf("node %s cannot be read, so nothing was changed: %w", up(n), err)
		}
		if h.Paired {
			return fmt.Errorf("node %s is part of a pair already (role %s): leave the pair first", up(n), h.Status.Role)
		}
		v, err := b.settings(ctx, n)
		if err != nil {
			return err
		}
		if v.PendingConfirm != nil {
			return fmt.Errorf("node %s waits for a network confirm: confirm or revert it first", up(n))
		}
		for _, k := range b.prof().MustHave {
			if v.Values[k] == "" {
				return fmt.Errorf("node %s has no %s in its settings: set it on the %s first", up(n), k, b.prof().SettingsPage)
			}
		}
		if id := v.Values["NODE_ID"]; id != "" && id != n {
			return fmt.Errorf("node %s has NODE_ID %q, not %q: clear it on the %s first", up(n), id, n, b.prof().SettingsPage)
		}
		b.site[n] = v.Values
	}
	for _, k := range b.prof().StackKeys {
		if a, c := b.site["a"][k], b.site["b"][k]; a != c {
			return fmt.Errorf("the two nodes differ in %s (A: %q, B: %q): a pair shares one stack, set it the same on both first", k, a, c)
		}
	}
	for _, k := range []string{"NODE_NAME", "MGMT_IP", "TRANSIT_IP"} {
		if b.site["a"][k] == b.site["b"][k] {
			return fmt.Errorf("both nodes have the same %s (%s): they must differ", k, b.site["a"][k])
		}
	}
	detail(fmt.Sprintf("Node A: %s (%s), node B: %s (%s). Both are single nodes with the same stack; the pair link is %s and %s", b.site["a"]["NODE_NAME"], b.site["a"]["MGMT_IP"], b.site["b"]["NODE_NAME"], b.site["b"]["MGMT_IP"], b.Req.A.LinkIP, b.Req.B.LinkIP))
	return nil
}

func ipv4(s string) bool {
	a, err := netip.ParseAddr(s)
	return err == nil && a.Is4() && !a.IsUnspecified()
}

func checkBootstrapRequest(r EpdgBootstrapRequest) error {
	for _, n := range []struct {
		l string
		v EpdgBootstrapNode
	}{{"A", r.A}, {"B", r.B}} {
		for k, v := range map[string]string{"loopback": n.v.Loopback, "link_ip": n.v.LinkIP, "upstream_rid": n.v.UpstreamRID} {
			if !ipv4(v) {
				return fmt.Errorf("node %s: %s is an IPv4 address (%q is not)", n.l, k, v)
			}
		}
		if n.v.WGPort < 0 || n.v.WGPort > 65535 {
			return fmt.Errorf("node %s: wg_port is a port", n.l)
		}
	}
	if r.A.Loopback == r.B.Loopback || r.A.LinkIP == r.B.LinkIP {
		return errors.New("the two nodes need different loopbacks and different pair link addresses")
	}
	if r.A.Loopback == r.A.LinkIP || r.B.Loopback == r.B.LinkIP || r.A.Loopback == r.B.LinkIP || r.B.Loopback == r.A.LinkIP {
		return errors.New("a loopback and a pair link address must be different addresses")
	}
	return nil
}

func (b *EpdgBootstrap) controllers(ctx context.Context, detail func(string)) error {
	if err := b.both(ctx, "/api/v1/ha/controller", map[string]any{}, "building easycore-ha", b.ControllerTimeout); err != nil {
		return err
	}
	detail("easycore-ha is built at the tag the kit pins and installed on both nodes (not started)")
	return nil
}

func (b *EpdgBootstrap) pairKey(ctx context.Context, detail func(string)) error {
	var rec struct {
		Recipient string `json:"recipient"`
	}
	if err := b.API.EpdgCall(ctx, "b", http.MethodGet, "/api/v1/ha/pair/recipient", nil, &rec); err != nil {
		return fmt.Errorf("node B cannot make its one-use recipient: %w", err)
	}
	var keys struct {
		Bundle      string `json:"bundle"`
		WGPublicKey string `json:"wg_public_key"`
	}
	if err := b.API.EpdgCall(ctx, "a", http.MethodPost, "/api/v1/ha/pair/keys", map[string]any{"recipient": rec.Recipient}, &keys); err != nil {
		return fmt.Errorf("node A cannot give the pair key: %w", err)
	}
	var got struct {
		WGPublicKey string `json:"wg_public_key"`
	}
	err := b.API.EpdgCall(ctx, "b", http.MethodPost, "/api/v1/ha/pair/key", map[string]any{"bundle": keys.Bundle}, &got)
	keys.Bundle = ""
	if err != nil {
		return fmt.Errorf("node B cannot take the pair key: %w", err)
	}
	if keys.WGPublicKey == "" || got.WGPublicKey == "" {
		return errors.New("a node did not report its WireGuard public key")
	}
	b.wg["a"], b.wg["b"] = keys.WGPublicKey, got.WGPublicKey
	detail("Both nodes hold the same pair key and each has its own WireGuard key. The pair key travelled age-encrypted to a one-use recipient of node B; EasyManager saw ciphertext only")
	return nil
}

func (b *EpdgBootstrap) writeSites(ctx context.Context, detail func(string)) error {
	for _, n := range []string{"a", "b"} {
		p := peerOf(n)
		me, pe := b.node(n), b.node(p)
		v, err := b.settings(ctx, n)
		if err != nil {
			return err
		}
		vals := map[string]string{
			"NODE_ID": n, "NODE_LOOPBACK": me.Loopback, "LINK_IP": me.LinkIP, "UPSTREAM_RID": me.UpstreamRID,
			"PEER_NODE_NAME": b.site[p]["NODE_NAME"], "PEER_MGMT_IP": b.site[p]["MGMT_IP"], "PEER_TRANSIT_IP": b.site[p]["TRANSIT_IP"],
			"PEER_LOOPBACK": pe.Loopback, "PEER_LINK_IP": pe.LinkIP, "PEER_WG_PUBLIC_KEY": b.wg[p],
		}
		if me.WGPort != 0 {
			vals["WG_PORT"] = strconv.Itoa(me.WGPort)
		}
		if err := b.API.EpdgCall(ctx, n, http.MethodPut, "/api/v1/settings", map[string]any{"values": vals, "hash": v.Hash, "accept_hand_edits": true}, nil); err != nil {
			return fmt.Errorf("node %s refused the pair settings: %w", up(n), err)
		}
	}
	detail("Both site files hold the node letters, loopbacks, pair link addresses, the upstream router and the peer's WireGuard public key")
	return nil
}

func (b *EpdgBootstrap) stopSingle(ctx context.Context, detail func(string)) error {
	unit := b.prof().Unit
	stopped := []string{}
	for _, n := range []string{"a", "b"} {
		var sv struct {
			Units []struct {
				Name    string `json:"name"`
				Active  string `json:"active"`
				Enabled string `json:"enabled"`
			} `json:"units"`
		}
		if err := b.helper().get(ctx, n, "/api/v1/services", &sv); err != nil {
			return fmt.Errorf("node %s: %w", up(n), err)
		}
		need := false
		for _, u := range sv.Units {
			if u.Name == unit && (u.Active == "active" || u.Enabled == "enabled") {
				need = true
			}
		}
		if !need {
			continue
		}
		id, err := b.post(ctx, n, "/api/v1/services/"+unit+"/disable", map[string]any{"now": true})
		if err != nil {
			return err
		}
		if err := b.waitJob(ctx, n, id, "stopping the single-node stack", b.JobTimeout); err != nil {
			return err
		}
		stopped = append(stopped, up(n))
	}
	if len(stopped) == 0 {
		detail("No single-node stack was running")
		return nil
	}
	detail("Node " + strings.Join(stopped, " and ") + ": the single-node stack is stopped and disabled. The " + b.prof().Name + " serves nothing until the pair starts")
	return nil
}

func (b *EpdgBootstrap) apply(ctx context.Context, detail func(string)) error {
	ids := map[string]string{}
	for _, n := range []string{"a", "b"} {
		id, err := b.post(ctx, n, "/api/v1/settings/apply", map[string]any{})
		if err != nil {
			return b.afterStop(err)
		}
		ids[n] = id
	}
	for _, n := range []string{"a", "b"} {
		if err := b.waitJob(ctx, n, ids[n], "applying the settings (network.sh, install.sh --ha, pair.sh render)", b.JobTimeout); err != nil {
			return b.afterStop(err)
		}
		// the network change waits for a confirm for 120 s, then the previous settings come back: confirm at once
		if err := b.API.EpdgCall(ctx, n, http.MethodPost, "/api/v1/settings/confirm", map[string]any{}, nil); err != nil {
			var ee *EpdgError
			if !errors.As(err, &ee) || ee.Status != http.StatusNotFound {
				return b.afterStop(fmt.Errorf("node %s: confirming the network change: %w", up(n), err))
			}
		}
	}
	detail("network.sh --ha, install.sh --ha and pair.sh render ran on both nodes; both network changes are confirmed")
	return nil
}

func (b *EpdgBootstrap) initNodes(ctx context.Context, detail func(string)) error {
	if err := b.both(ctx, "/api/v1/ha/init", map[string]any{"force": true}, "pair.sh init", b.JobTimeout); err != nil {
		return b.afterStop(err)
	}
	detail("Both nodes have their identity (node.yaml) and the pair key")
	return nil
}

func (b *EpdgBootstrap) checkHA(ctx context.Context, detail func(string)) error {
	err := b.helper().until(ctx, b.CheckTimeout, func() error {
		for _, n := range []string{"a", "b"} {
			h, err := b.haView(ctx, n)
			if err != nil {
				return err
			}
			if !h.Check.OK {
				return fmt.Errorf("node %s: the HA check fails: %s", up(n), strings.TrimSpace(h.Check.Output))
			}
		}
		return nil
	})
	if err != nil {
		return b.afterStop(err)
	}
	detail("easycore-ha check passes on both nodes")
	return nil
}

func (b *EpdgBootstrap) startPair(ctx context.Context, detail func(string)) error {
	for _, n := range []string{"a", "b"} {
		id, err := b.post(ctx, n, "/api/v1/services/easycore-ha.service/enable", map[string]any{"now": true})
		if err != nil {
			return b.afterStop(err)
		}
		if err := b.waitJob(ctx, n, id, "enabling and starting easycore-ha", b.JobTimeout); err != nil {
			return b.afterStop(err)
		}
		want := map[string]string{"a": "active", "b": "standby"}[n]
		err = b.helper().until(ctx, b.StartTimeout, func() error {
			h, err := b.haView(ctx, n)
			if err != nil {
				return err
			}
			if !h.Paired || h.Status.Role != want {
				return fmt.Errorf("node %s is %q, expected %q", up(n), h.Status.Role, want)
			}
			return nil
		})
		if err != nil {
			return b.afterStop(err)
		}
	}
	detail("Node A is active (it holds the service addresses and runs the stack), node B is its standby")
	return nil
}

func (b *EpdgBootstrap) waitStandby(ctx context.Context, detail func(string)) error {
	err := b.helper().until(ctx, b.SyncTimeout, func() error {
		h, err := b.haView(ctx, "b")
		if err != nil {
			return err
		}
		if h.Status.Role != "standby" || !h.Status.Eligible {
			return errors.New("node B cannot take over yet: it is still getting the files and the image from node A")
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("%w (node A is active and serving)", err)
	}
	detail("Node B has the files and the image and can take over")
	return nil
}

func (b *EpdgBootstrap) handKey(ctx context.Context, detail func(string)) error {
	if b.Req.NoCore {
		detail("Left out on request: give the core the key later (the ePDG's switchover key, PUT /ha/cluster/epdg/switchover-key)")
		return nil
	}
	type key struct {
		Key   string `json:"key"`
		KeyID string `json:"key_id"`
	}
	var k [2]key
	for i, n := range []string{"a", "b"} {
		if err := b.API.EpdgCall(ctx, n, http.MethodGet, "/api/v1/ha/switchover-key", nil, &k[i]); err != nil {
			return fmt.Errorf("node %s does not give its switchover key: %w", up(n), err)
		}
	}
	if k[0].Key == "" || k[0].KeyID != k[1].KeyID || k[0].Key != k[1].Key {
		return errors.New("the two nodes derive different switchover keys: they do not hold the same pair key")
	}
	err := b.API.PutEpdgSwitchoverKey(ctx, k[0].Key)
	id := k[0].KeyID
	k[0], k[1] = key{}, key{}
	switch {
	case errors.Is(err, ErrNotAdopted):
		detail("No core is adopted, so the key stays with the nodes (key ID " + id + "): give it to the core after adopting it")
		return nil
	case err != nil:
		return fmt.Errorf("the pair is up, but the core did not take the switchover key (key ID %s): %w", id, err)
	}
	detail("The core holds the pair's switchover key (key ID " + id + "): the core's diagrams can Make Active the ePDG")
	return nil
}

// afterStop words a failure after the single-node stack was stopped.
func (b *EpdgBootstrap) afterStop(err error) error {
	return fmt.Errorf("%w. The single-node stack is stopped on both nodes: fix the cause and start the bootstrap again (it picks up where the nodes are), or start the single node again on the Services page", err)
}

// ---- the service

// EpdgBootstrapView is what the High Availability page shows before it asks: the nodes and what the form needs.
type EpdgBootstrapView struct {
	Nodes      []EpdgBootstrapNodeView `json:"nodes"`
	Can        bool                    `json:"can"`
	Why        string                  `json:"why,omitempty"`
	RunningJob uint64                  `json:"running_job,omitempty"`
}

// EpdgBootstrapNodeView is one node of the form.
type EpdgBootstrapNodeView struct {
	Node       string `json:"node"`
	Name       string `json:"name,omitempty"`
	Management string `json:"management,omitempty"`
	Transit    string `json:"transit,omitempty"`
	Loopback   string `json:"loopback,omitempty"`
	Paired     bool   `json:"paired"`
	Role       string `json:"role,omitempty"`
	Error      string `json:"error,omitempty"`
}

func (s *Service) bootstrapRunning(ctx context.Context) uint64 {
	s.upgradeMu.Lock()
	id := s.bootstrapJob
	s.upgradeMu.Unlock()
	if id == 0 || s.o.Jobs == nil {
		return 0
	}
	if j, err := s.o.Jobs.Get(ctx, id); err == nil && j.FinishedAt == nil {
		return id
	}
	return 0
}

// EpdgBootstrapView reads both nodes and says whether the pair can be built now.
func (s *Service) EpdgBootstrapView(ctx context.Context) *EpdgBootstrapView {
	v := &EpdgBootstrapView{Nodes: []EpdgBootstrapNodeView{}}
	owned := s.EpdgOwnedNodes()
	b := &EpdgBootstrap{API: s}
	for _, n := range owned {
		nv := EpdgBootstrapNodeView{Node: n}
		if h, err := b.haView(ctx, n); err != nil {
			nv.Error = err.Error()
		} else {
			nv.Paired, nv.Role = h.Paired, h.Status.Role
		}
		if sv, err := b.settings(ctx, n); err == nil {
			nv.Name, nv.Management, nv.Transit, nv.Loopback = sv.Values["NODE_NAME"], sv.Values["MGMT_IP"], sv.Values["TRANSIT_IP"], sv.Values["NODE_LOOPBACK"]
		} else if nv.Error == "" {
			nv.Error = err.Error()
		}
		v.Nodes = append(v.Nodes, nv)
	}
	v.RunningJob = s.bootstrapRunning(ctx)
	switch {
	case len(owned) != 2:
		v.Why = "EasyManager must own both ePDG nodes, each claimed as a single node (A and B), to pair them."
	case v.RunningJob != 0:
		v.Why = "A pair bootstrap is running."
	default:
		v.Can = true
		for _, n := range v.Nodes {
			switch {
			case n.Error != "":
				v.Can, v.Why = false, "Node "+up(n.Node)+" cannot be read: "+n.Error
			case n.Paired:
				v.Can, v.Why = false, "Node "+up(n.Node)+" is part of a pair already."
			}
		}
	}
	return v
}

// StartEpdgBootstrap starts the pair bootstrap job and returns its id.
func (s *Service) StartEpdgBootstrap(ctx context.Context, in EpdgBootstrapRequest) (uint64, error) {
	if err := checkBootstrapRequest(in); err != nil {
		return 0, &InputError{err.Error()}
	}
	if len(s.EpdgOwnedNodes()) != 2 {
		return 0, &InputError{"EasyManager must own both ePDG nodes to pair them: claim each single node on Adopt and Own (as node A and node B)"}
	}
	s.startMu.Lock()
	defer s.startMu.Unlock()
	if s.bootstrapRunning(ctx) != 0 {
		return 0, ErrBootstrapRunning
	}
	b := NewEpdgBootstrap(s, in)
	id, err := s.o.Jobs.Start(ctx, jobs.Spec{
		Kind: "epdg.bootstrap", Title: "Pair the two ePDG nodes", CreatedBy: in.By, Trigger: "ePDG High Availability page",
		Input: map[string]any{"a": in.A, "b": in.B, "no_core": in.NoCore}, Steps: b.Steps(),
		Result: func(*jobs.StepContext) any { return map[string]any{"paired": true} },
	})
	if err != nil {
		return 0, err
	}
	s.upgradeMu.Lock()
	s.bootstrapJob = id
	s.upgradeMu.Unlock()
	return id, nil
}

// PutEpdgSwitchoverKey gives the core the ePDG pair's switchover key (the core's diagrams then Make Active the ePDG).
func (s *Service) PutEpdgSwitchoverKey(ctx context.Context, key string) error {
	cctx, cancel := context.WithTimeout(ctx, coreCallTimeout)
	defer cancel()
	_, err := s.try(cctx, switchFailsOver, func(c *Core) error { return c.PutEpdgSwitchoverKey(cctx, key) })
	if err != nil {
		var ce *CoreError
		if errors.Is(err, ErrNotAdopted) || errors.As(err, &ce) {
			return err
		}
		if errors.Is(err, ErrFingerprint) {
			return ErrPinChanged
		}
		return &ReachError{err}
	}
	return nil
}

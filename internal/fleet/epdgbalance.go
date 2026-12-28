package fleet

// Load balancing of the ePDG pair in dual-active mode (contract section 10): the weights, the hand-back and move
// limits, the call-free detection and the per-bucket preferred overrides are kit site keys on both nodes. EasyManager
// writes them through each node's settings API and applies them live (an apply with restart [], no controller or
// daemon restart; the kit re-reads only these keys). A call runs on the node that holds the phone's tunnel, and the
// tunnel lands on the node that holds the SWu address the phone connected to, so the weights act when phones attach.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
)

// Kit site keys.
const (
	KeyWeightA     = "SWU_WEIGHT_A"
	KeyWeightB     = "SWU_WEIGHT_B"
	KeyAutoHB      = "BUCKET_AUTO_HANDBACK"
	KeyHoldDown    = "BUCKET_HOLD_DOWN"
	KeyMaxMoves    = "BUCKET_MAX_MOVES"
	KeyQuiet       = "CALL_QUIET_SEC"
	KeyRTP         = "CALL_RTP_BPS"
	KeyPreferred   = "SWU_PREFERRED"
	KeyBuckets     = "SWU_BUCKETS"
	pathSettings   = "/api/v1/settings"
	pathApply      = "/api/v1/settings/apply"
	balanceTimeout = 3 * time.Minute
)

// BalanceSettings are the load-balancing settings of the pair.
type BalanceSettings struct {
	WeightA      int               `json:"weight_a" minimum:"0" maximum:"100" doc:"Node A's weight (0-100): the share of the SWu address buckets it prefers"`
	WeightB      int               `json:"weight_b" minimum:"0" maximum:"100" doc:"Node B's weight (0-100); not both 0"`
	AutoHandback bool              `json:"auto_handback" doc:"Off: buckets stay where they are after a failover until an operator hands them back"`
	HoldDownMin  int               `json:"hold_down_min" minimum:"1" maximum:"1440" doc:"Minutes before a preferred node takes a bucket back (1 minute to 24 hours)"`
	MaxMoves     int               `json:"max_moves_per_10m" minimum:"1" maximum:"100" doc:"Bucket moves allowed per 10 minutes across the pair (hand-backs and operator moves, not Force)"`
	QuietSec     int               `json:"call_quiet_sec" minimum:"1" maximum:"3600" doc:"Seconds without media before a bucket counts as call-free"`
	RTPBps       int               `json:"call_rtp_bps" minimum:"1" maximum:"10000000" doc:"Media bytes per second above which a tunnel counts as carrying a call"`
	Preferred    map[string]string `json:"preferred,omitempty" required:"false" doc:"Per bucket address: a or b. Empty: the weights decide. Set for every bucket or for none"`
	PreviewSplit []string          `json:"preview_split,omitempty" required:"false" doc:"The preferred node per bucket, in bucket order, as the weights (or the overrides) give it"`
}

// DefaultBalance are the kit's defaults.
func DefaultBalance() BalanceSettings {
	return BalanceSettings{WeightA: 50, WeightB: 50, AutoHandback: true, HoldDownMin: 10, MaxMoves: 6, QuietSec: 30, RTPBps: 8000}
}

// BalanceSplit is the kit's bucket_split: node a prefers round(K*wA/(wA+wB)) of the K buckets, at least one per node with
// a weight, none for a weight of 0, alternating while both have buckets left. The result has one "a" or "b" per bucket.
func BalanceSplit(k, wa, wb int) []string {
	if k <= 0 {
		return nil
	}
	var na int
	switch {
	case wa+wb == 0:
		na = k / 2
	case wa == 0:
		na = 0
	case wb == 0:
		na = k
	default:
		na = (2*k*wa + wa + wb) / (2 * (wa + wb))
		if na < 1 {
			na = 1
		}
		if na > k-1 {
			na = k - 1
		}
	}
	ra, rb := na, k-na
	out := make([]string, 0, k)
	for i := 0; i < k; i++ {
		switch {
		case ra > 0 && (i%2 == 0 || rb == 0):
			out = append(out, "a")
			ra--
		case rb > 0:
			out = append(out, "b")
			rb--
		default:
			out = append(out, "a")
			ra--
		}
	}
	return out
}

var holdDownRe = regexp.MustCompile(`^([0-9]{1,4})([mh])$`)

// ParseBalance reads the kit's site values.
func ParseBalance(v map[string]string, buckets []string) BalanceSettings {
	b := DefaultBalance()
	num := func(key string, dst *int) {
		if s := strings.TrimSpace(v[key]); s != "" {
			if n, err := strconv.Atoi(s); err == nil {
				*dst = n
			}
		}
	}
	num(KeyWeightA, &b.WeightA)
	num(KeyWeightB, &b.WeightB)
	num(KeyMaxMoves, &b.MaxMoves)
	num(KeyQuiet, &b.QuietSec)
	num(KeyRTP, &b.RTPBps)
	switch strings.TrimSpace(v[KeyAutoHB]) {
	case "off":
		b.AutoHandback = false
	case "on":
		b.AutoHandback = true
	}
	if m := holdDownRe.FindStringSubmatch(strings.TrimSpace(v[KeyHoldDown])); m != nil {
		n, _ := strconv.Atoi(m[1])
		if m[2] == "h" {
			n *= 60
		}
		b.HoldDownMin = n
	}
	if pf := strings.Fields(v[KeyPreferred]); len(pf) > 0 && len(pf) == len(buckets) {
		b.Preferred = map[string]string{}
		for i, a := range buckets {
			b.Preferred[a] = pf[i]
		}
	}
	b.PreviewSplit = b.split(len(buckets), buckets)
	return b
}

func (b BalanceSettings) split(k int, buckets []string) []string {
	if len(b.Preferred) > 0 && len(buckets) == k {
		out := make([]string, k)
		for i, a := range buckets {
			out[i] = b.Preferred[a]
		}
		return out
	}
	return BalanceSplit(k, b.WeightA, b.WeightB)
}

// Validate checks what the kit checks (pair.sh and mgmt), so a refusal comes before the first write. buckets are the
// pair's SWu addresses.
func (b BalanceSettings) Validate(buckets []string) error {
	if b.WeightA < 0 || b.WeightA > 100 || b.WeightB < 0 || b.WeightB > 100 {
		return &InputError{"the weights are 0 to 100"}
	}
	if b.WeightA+b.WeightB == 0 {
		return &InputError{"the weights must not both be 0: no node would take a bucket"}
	}
	if b.HoldDownMin < 1 || b.HoldDownMin > 1440 {
		return &InputError{"the hold-down is 1 minute to 24 hours"}
	}
	if b.MaxMoves < 1 || b.MaxMoves > 100 {
		return &InputError{"max moves per 10 minutes is 1 to 100"}
	}
	if b.QuietSec < 1 || b.QuietSec > 3600 {
		return &InputError{"the call quiet window is 1 to 3600 seconds"}
	}
	if b.RTPBps < 1 || b.RTPBps > 10000000 {
		return &InputError{"the call media threshold is 1 to 10000000 bytes per second"}
	}
	if len(b.Preferred) > 0 {
		if len(b.Preferred) != len(buckets) {
			return &InputError{"set the preferred node for every bucket, or for none"}
		}
		for _, a := range buckets {
			if p := b.Preferred[a]; p != "a" && p != "b" {
				return &InputError{fmt.Sprintf("the preferred node of %s is a or b", a)}
			}
		}
	}
	return nil
}

// Values are the site keys to write.
func (b BalanceSettings) Values(buckets []string) map[string]string {
	hb := "off"
	if b.AutoHandback {
		hb = "on"
	}
	hold := strconv.Itoa(b.HoldDownMin) + "m"
	if b.HoldDownMin%60 == 0 {
		hold = strconv.Itoa(b.HoldDownMin/60) + "h"
	}
	v := map[string]string{KeyWeightA: strconv.Itoa(b.WeightA), KeyWeightB: strconv.Itoa(b.WeightB), KeyAutoHB: hb, KeyHoldDown: hold,
		KeyMaxMoves: strconv.Itoa(b.MaxMoves), KeyQuiet: strconv.Itoa(b.QuietSec), KeyRTP: strconv.Itoa(b.RTPBps), KeyPreferred: ""}
	if len(b.Preferred) > 0 {
		var pf []string
		for _, a := range buckets {
			pf = append(pf, b.Preferred[a])
		}
		v[KeyPreferred] = strings.Join(pf, " ")
	}
	return v
}

// BalanceView is what the settings page shows.
type BalanceView struct {
	Supported bool            `json:"supported" doc:"The pair runs dual-active on a kit with the load-balancing keys"`
	Buckets   []string        `json:"buckets" doc:"The pair's SWu bucket addresses, in order"`
	Settings  BalanceSettings `json:"settings"`
	InSync    bool            `json:"in_sync" doc:"Both nodes hold the same values"`
	Differs   []string        `json:"differs,omitempty" required:"false" doc:"The keys that differ between the nodes"`
}

// balanceKeys are the keys EasyManager owns on this page.
var balanceKeys = []string{KeyWeightA, KeyWeightB, KeyAutoHB, KeyHoldDown, KeyMaxMoves, KeyQuiet, KeyRTP, KeyPreferred}

// ReadBalance reads the settings of both nodes.
func (s *Service) ReadBalance(ctx context.Context) (*BalanceView, error) { return ReadBalance(ctx, s) }

// ReadBalance reads the settings of both nodes through api.
func ReadBalance(ctx context.Context, api EpdgCaller) (*BalanceView, error) {
	nodes := api.EpdgOwnedNodes()
	if len(nodes) == 0 {
		return nil, &NotOwnedError{Product: "epdg", Needs: "epdg"}
	}
	vals := map[string]map[string]string{}
	var first *settingsView
	for _, n := range nodes {
		var sv settingsView
		if err := api.EpdgCall(ctx, n, http.MethodGet, pathSettings, nil, &sv); err != nil {
			return nil, fmt.Errorf("node %s: its settings cannot be read: %w", up(n), err)
		}
		vals[n] = sv.Values
		if first == nil {
			first = &sv
		}
	}
	buckets := strings.Fields(first.Values[KeyBuckets])
	v := &BalanceView{Supported: len(buckets) > 0 && first.Values["EPDG_MODE"] == cluster.EpdgDualActive, Buckets: buckets}
	if v.Buckets == nil {
		v.Buckets = []string{}
	}
	v.Settings = ParseBalance(first.Values, buckets)
	v.InSync = true
	for _, n := range nodes[1:] {
		for _, k := range balanceKeys {
			if strings.TrimSpace(vals[n][k]) != strings.TrimSpace(first.Values[k]) {
				v.InSync = false
				v.Differs = append(v.Differs, k)
			}
		}
	}
	sort.Strings(v.Differs)
	return v, nil
}

// ErrBalanceNotDual: the settings are for a pair in dual-active mode.
var ErrBalanceNotDual = errors.New("the load-balancing settings need the pair in dual-active mode")

// SaveBalance writes the settings on both nodes and applies them live, one node after the other.
func (s *Service) SaveBalance(ctx context.Context, in BalanceSettings) (*BalanceView, error) {
	return SaveBalance(ctx, s, realClock{}, 2*time.Second, in)
}

// SaveBalance writes the settings through api.
func SaveBalance(ctx context.Context, api EpdgCaller, clk Clock, poll time.Duration, in BalanceSettings) (*BalanceView, error) {
	cur, err := ReadBalance(ctx, api)
	if err != nil {
		return nil, err
	}
	if !cur.Supported {
		return nil, ErrBalanceNotDual
	}
	in.PreviewSplit = nil
	if err := in.Validate(cur.Buckets); err != nil {
		return nil, err
	}
	want := in.Values(cur.Buckets)
	nodes := api.EpdgOwnedNodes()
	if len(nodes) != 2 {
		return nil, &InputError{"EasyManager must own both ePDG nodes to save the load-balancing settings"}
	}
	u := &EpdgUpgrade{API: api, Clock: clk, Poll: poll}
	for _, n := range nodes {
		var sv settingsView
		if err := api.EpdgCall(ctx, n, http.MethodGet, pathSettings, nil, &sv); err != nil {
			return nil, fmt.Errorf("node %s: %w", up(n), err)
		}
		vals := map[string]string{}
		for k, v := range want {
			vals[k] = v
		}
		if err := api.EpdgCall(ctx, n, http.MethodPut, pathSettings, map[string]any{"values": vals, "hash": sv.Hash, "accept_hand_edits": true}, nil); err != nil {
			return nil, fmt.Errorf("node %s refused the settings: %w", up(n), err)
		}
		// restart [] : applied live; restart ["epdg"] would drain and restart both nodes in dual-active mode
		var r struct {
			JobID string `json:"job_id"`
		}
		if err := api.EpdgCall(ctx, n, http.MethodPost, pathApply, map[string]any{"restart": []string{}}, &r); err != nil {
			return nil, fmt.Errorf("node %s did not start applying the settings: %w", up(n), err)
		}
		b := &EpdgBootstrap{API: nil, Clock: clk, Poll: poll, u: u}
		if err := b.waitJob(ctx, n, r.JobID, "applying the load-balancing settings", balanceTimeout); err != nil {
			return nil, err
		}
	}
	return ReadBalance(ctx, api)
}

// fillShares completes the nodes' weight, target and actual share and the pair's balance, from the kit's numbers when it
// reports them and from the weights and sessions otherwise. The kit may give shares as a fraction of 1 or as percent.
func fillShares(st *cluster.EpdgState, k *KitBuckets) {
	if len(st.Serving) == 0 {
		return
	}
	var total int
	for _, sv := range st.Serving {
		total += sv.Sessions
	}
	var wsum int
	for _, sv := range st.Serving {
		wsum += sv.Weight
	}
	// fractions: every share of the kit is at most 1 and they sum to about 1
	frac := func(get func(cluster.EpdgServing) float64) bool {
		sum, max := 0.0, 0.0
		for _, sv := range st.Serving {
			x := get(sv)
			sum += x
			max = math.Max(max, x)
		}
		return sum > 0 && sum <= 1.0001 && max <= 1
	}
	if frac(func(s cluster.EpdgServing) float64 { return s.TargetShare }) {
		for n, sv := range st.Serving {
			sv.TargetShare *= 100
			st.Serving[n] = sv
		}
	}
	if frac(func(s cluster.EpdgServing) float64 { return s.ActualShare }) && total > 0 {
		for n, sv := range st.Serving {
			sv.ActualShare *= 100
			st.Serving[n] = sv
		}
	}
	bal := &cluster.EpdgBalance{Target: map[string]float64{}, Actual: map[string]float64{}}
	for n, sv := range st.Serving {
		if sv.TargetShare == 0 && wsum > 0 {
			sv.TargetShare = round1(100 * float64(sv.Weight) / float64(wsum))
		}
		if sv.ActualShare == 0 && total > 0 {
			sv.ActualShare = round1(100 * float64(sv.Sessions) / float64(total))
		}
		st.Serving[n] = sv
		bal.Target[n], bal.Actual[n] = sv.TargetShare, sv.ActualShare
	}
	if k != nil && k.Balance != nil {
		if len(k.Balance.Target) > 0 && len(k.Balance.Actual) > 0 {
			scale := 1.0
			if sumMap(k.Balance.Target) <= 1.0001 {
				scale = 100
			}
			for n, x := range k.Balance.Target {
				bal.Target[n] = round1(x * scale)
			}
			for n, x := range k.Balance.Actual {
				bal.Actual[n] = round1(x * scale)
			}
		}
		if k.Balance.DeviationPct != nil {
			bal.DeviationPct = *k.Balance.DeviationPct
			st.Balance = bal
			return
		}
	}
	for n := range bal.Target {
		bal.DeviationPct = math.Max(bal.DeviationPct, round1(math.Abs(bal.Target[n]-bal.Actual[n])))
	}
	st.Balance = bal
}

func sumMap(m map[string]float64) float64 {
	s := 0.0
	for _, x := range m {
		s += x
	}
	return s
}

func round1(x float64) float64 { return math.Round(x*10) / 10 }

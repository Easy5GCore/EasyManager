package hapair

import (
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Step states.
const (
	StatePending = "pending"
	StateRunning = "running"
	StateDone    = "done"
	StateFailed  = "failed"
)

// StepState is one step of a command as the page shows it.
type StepState struct {
	Name     string `json:"name"`
	State    string `json:"state" enum:"pending,running,done,failed"`
	Disrupts string `json:"disrupts,omitempty" doc:"What the step interrupts on a live node, and for how long"`
	Error    string `json:"error,omitempty"`
}

// Progress is a command's progress: the page polls it (and node a polls the
// joining node's).
type Progress struct {
	ID      string      `json:"id"`
	Kind    string      `json:"kind" enum:"pair,join,leave"`
	Title   string      `json:"title"`
	State   string      `json:"state" enum:"running,done,failed"`
	Steps   []StepState `json:"steps"`
	Log     []string    `json:"log" doc:"The last lines of the step log (no secret is ever in it)"`
	Error   string      `json:"error,omitempty"`
	Started time.Time   `json:"started"`
	Updated time.Time   `json:"updated"`
}

// Sink receives a command's progress after every change.
type Sink interface{ Put(p Progress) }

// FileSink writes the progress to a file, atomically (readable by the API).
type FileSink struct{ Path string }

// Put writes p.
func (f FileSink) Put(p Progress) {
	b, _ := json.MarshalIndent(p, "", "  ")
	_ = os.MkdirAll(filepath.Dir(f.Path), 0o755)
	tmp := f.Path + ".tmp"
	if os.WriteFile(tmp, b, 0o644) == nil {
		_ = os.Rename(tmp, f.Path)
	}
}

// ReadProgress reads a progress file (ok false when there is none).
func ReadProgress(path string) (p Progress, ok bool, err error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return p, false, nil
	}
	if err != nil {
		return p, false, err
	}
	return p, true, json.Unmarshal(b, &p)
}

// maxLog is how many log lines a progress keeps.
const maxLog = 200

type reporter struct {
	mu   sync.Mutex
	env  *Env
	p    Progress
	cur  int
	sink Sink
}

func newReporter(e *Env, kind, title string, steps []step) *reporter {
	now := e.now()
	p := Progress{ID: ReqID(e.Now()), Kind: kind, Title: title, State: StateRunning, Started: now, Updated: now, Log: []string{}}
	for _, s := range steps {
		p.Steps = append(p.Steps, StepState{Name: s.name, State: StatePending, Disrupts: s.disrupts})
	}
	r := &reporter{env: e, p: p, sink: e.Sink}
	r.put()
	return r
}

func (e *Env) now() time.Time {
	if e.Now != nil {
		return e.Now().UTC()
	}
	return time.Now().UTC()
}

func (r *reporter) put() {
	r.p.Updated = r.env.now()
	if r.sink != nil {
		cp := r.p
		cp.Steps = append([]StepState(nil), r.p.Steps...)
		cp.Log = append([]string(nil), r.p.Log...)
		r.sink.Put(cp)
	}
}

func (r *reporter) begin(i int, disrupts string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cur = i
	r.p.Steps[i].State = StateRunning
	r.addLog("Step " + itoa(i+1) + "/" + itoa(len(r.p.Steps)) + ": " + r.p.Steps[i].Name)
	if disrupts != "" {
		r.addLog("  disrupts: " + disrupts)
	}
	r.put()
}

func (r *reporter) done(i int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.p.Steps[i].State = StateDone
	r.put()
}

func (r *reporter) fail(i int, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.p.Steps[i].State, r.p.Steps[i].Error = StateFailed, err.Error()
	r.p.State, r.p.Error = StateFailed, err.Error()
	r.addLog("  FAILED: " + err.Error())
	r.put()
}

func (r *reporter) finish() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.p.State = StateDone
	r.put()
}

func (r *reporter) note(s string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.addLog("  - " + s)
	r.put()
}

func (r *reporter) addLog(s string) {
	r.p.Log = append(r.p.Log, s)
	if len(r.p.Log) > maxLog {
		r.p.Log = r.p.Log[len(r.p.Log)-maxLog:]
	}
}

func itoa(i int) string {
	b, _ := json.Marshal(i)
	return string(b)
}

// hostPrefixes lists every interface's addresses.
func hostPrefixes() (map[string][]netip.Prefix, error) {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	out := map[string][]netip.Prefix{}
	for _, ifc := range ifs {
		as, err := ifc.Addrs()
		if err != nil {
			return nil, err
		}
		for _, a := range as {
			if p, err := netip.ParsePrefix(a.String()); err == nil {
				out[ifc.Name] = append(out[ifc.Name], p)
			}
		}
	}
	return out, nil
}

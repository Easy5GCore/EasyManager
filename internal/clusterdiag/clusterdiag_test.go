package clusterdiag

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/jobs"
)

// syncJobs runs a job's steps at once, as the real runner does in the background.
type syncJobs struct {
	statuses map[string]string
}

func (j *syncJobs) Start(ctx context.Context, spec jobs.Spec) (uint64, error) {
	j.statuses = map[string]string{}
	for _, st := range spec.Steps {
		sc := &jobs.StepContext{Context: ctx, Values: map[string]any{}, Detail: func(string) {}}
		if err := st.Do(sc); err != nil {
			var soft *jobs.SoftError
			if errors.As(err, &soft) {
				j.statuses[st.Name] = soft.Status
				continue
			}
			return 1, err
		}
		j.statuses[st.Name] = jobs.StepSucceeded
	}
	return 1, nil
}

type fakeNode struct {
	startErr error
	state    []string
	body     string
	deleted  bool
	calls    int
}

func (n *fakeNode) Start(context.Context, Args) (string, error) { return "J1", n.startErr }
func (n *fakeNode) State(context.Context, string) (string, string, error) {
	n.calls++
	i := n.calls - 1
	if i >= len(n.state) {
		i = len(n.state) - 1
	}
	if n.state[i] == "failed" {
		return "failed", "tcpdump is missing", nil
	}
	return n.state[i], "", nil
}
func (n *fakeNode) Fetch(context.Context, string) (string, io.ReadCloser, error) {
	return "../support-bundle.tar.gz", io.NopCloser(strings.NewReader(n.body)), nil
}
func (n *fakeNode) Delete(context.Context, string) error { n.deleted = true; return nil }

func members(t *testing.T, path string) []string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, h.Name)
	}
}

func TestClusterBundlePartial(t *testing.T) {
	dir := t.TempDir()
	ok := &fakeNode{state: []string{"queued", "running", "succeeded"}, body: "BUNDLE-A"}
	bad := &fakeNode{state: []string{"failed"}}
	runner := &syncJobs{}
	s, err := New(Deps{Dir: dir, Jobs: runner, Poll: time.Millisecond, Version: "v9", Now: func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) },
		Nodes: func(context.Context) ([]Candidate, error) {
			return []Candidate{
				{Key: "manager", Title: "EasyManager", Node: ok},
				{Key: "core-a", Title: "Packet Core Node A", Node: bad},
				{Key: "dns-a", Title: "EasyDNS Node A", Skip: "EasyManager does not own EasyDNS"},
			}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	id, _, err := s.Start(context.Background(), Args{Note: "T-1"}, 7)
	if err != nil {
		t.Fatal(err)
	}
	if !ValidID(id) {
		t.Fatalf("bad id %q", id)
	}
	m, err := s.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if m.Status != "partial" || len(m.Parts) != 3 || m.Note != "T-1" || m.SHA256 == "" || m.Bytes == 0 {
		t.Fatalf("manifest %+v", m)
	}
	got := map[string]Part{}
	for _, p := range m.Parts {
		got[p.Node] = p
	}
	if got["manager"].Status != "ok" || got["manager"].File != "manager/support-bundle.tar.gz" || got["manager"].Bytes != 8 {
		t.Fatalf("manager part %+v", got["manager"])
	}
	if got["core-a"].Status != "failed" || !strings.Contains(got["core-a"].Reason, "tcpdump") {
		t.Fatalf("core part %+v", got["core-a"])
	}
	if got["dns-a"].Status != "skipped" {
		t.Fatalf("dns part %+v", got["dns-a"])
	}
	if !ok.deleted || bad.deleted {
		t.Fatal("the node's copy is deleted after a good download only")
	}
	want := []string{"manager/support-bundle.tar.gz", "manifest.json"}
	if g := members(t, dir+"/"+id+".tar.gz"); strings.Join(g, ",") != strings.Join(want, ",") {
		t.Fatalf("members %v", g)
	}
	if _, err := os.Stat(dir + "/.stage-" + id); !os.IsNotExist(err) {
		t.Fatal("the staging directory stays")
	}
	l, _ := s.List()
	if len(l) != 1 || l[0].ID != id {
		t.Fatalf("list %+v", l)
	}
	if err := s.Delete(id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(id); !errors.Is(err, ErrNotFound) {
		t.Fatal("still there")
	}
}

func TestClusterBundleBusyAndPrune(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	hang := &fakeNode{state: []string{"running"}}
	stub := &stubJobs{}
	s, _ := New(Deps{Dir: dir, Jobs: stub, Poll: time.Millisecond, Now: func() time.Time { return now },
		Nodes: func(context.Context) ([]Candidate, error) {
			return []Candidate{{Key: "manager", Title: "M", Node: hang}}, nil
		}})
	if _, _, err := s.Start(context.Background(), Args{}, 1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Start(context.Background(), Args{}, 1); !errors.Is(err, ErrBusy) {
		t.Fatalf("second start: %v", err)
	}
	now = now.Add(time.Hour) // a job that died is forgotten
	if _, _, err := s.Start(context.Background(), Args{}, 1); err != nil {
		t.Fatalf("after the time-out: %v", err)
	}
	// prune keeps the newest Keep
	for i := 0; i < Keep+2; i++ {
		id := time.Date(2026, 1, 1, 0, 0, i, 0, time.UTC).Format("20060102T150405Z") + "-0000000" + string(rune('a'+i))
		_ = os.WriteFile(dir+"/"+id+".json", []byte(`{"id":"`+id+`"}`), 0o600)
		_ = os.WriteFile(dir+"/"+id+".tar.gz", []byte("x"), 0o600)
	}
	s.prune()
	if l, _ := s.List(); len(l) != Keep {
		t.Fatalf("kept %d", len(l))
	}
}

type stubJobs struct{}

func (*stubJobs) Start(context.Context, jobs.Spec) (uint64, error) { return 1, nil }

func TestBadIDs(t *testing.T) {
	s, _ := New(Deps{Dir: t.TempDir()})
	for _, id := range []string{"", "../x", "20260102T030405Z-zzzzzzzz", "x"} {
		if _, err := s.Get(id); !errors.Is(err, ErrNotFound) {
			t.Errorf("%q: %v", id, err)
		}
		if _, _, err := s.Open(id); !errors.Is(err, ErrNotFound) {
			t.Errorf("open %q: %v", id, err)
		}
	}
}

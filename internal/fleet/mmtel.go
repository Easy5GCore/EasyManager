package fleet

// The MMTel Server component of the IMS nodes as one EasyManager job. The easyims-mmtel daemon is built on each IMS
// node from a pinned tag of github.com/Easy5GCore/EasyCore-MMTel (the contract: EasyIMS's /system/mmtel API, the
// same four operations on every node, a standby included). EasyManager upgrades or rolls back just that component:
//
//  1. check every node (GET /system/mmtel; for an upgrade the tag must be listed, compatible, and resolve to the
//     expected commit; no node has a component job running);
//  2. the STANDBY node first: POST the upgrade (or rollback), wait for the node's job, check that the daemon runs the
//     target commit and its service is active;
//  3. the ACTIVE node the same way, in place;
//  4. a final check of every node.
//
// There is no Make Active: an MMTel restart takes about a second and does not touch calls in progress (the TAS asks
// the daemon at call setup). A failed standby step stops the job and the active node is not touched. A single IMS
// node (no standby) is just that node.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/jobs"
)

// MMTelRepo is the only repository an IMS node builds its MMTel Server from.
const MMTelRepo = "github.com/Easy5GCore/EasyCore-MMTel"

// ErrMMTelRunning: one MMTel component job runs at a time.
var ErrMMTelRunning = errors.New("an MMTel Server upgrade or rollback is running already: wait for it to finish")

// ImsCaller is what the job needs from the cluster service (the Service; a fake in tests): one call to one IMS node
// by letter with EasyManager's owner token.
type ImsCaller interface {
	ImsNodeCall(ctx context.Context, letter, method, path string, in, out any) error
	// ImsLetters are the IMS nodes of the cluster, a first (one for a single node).
	ImsLetters(ctx context.Context) []string
	// ImsRole is "active" or "standby" ("single" for an unpaired node).
	ImsRole(ctx context.Context, letter string) (string, error)
}

// MMTelBuild is one build of the daemon on a node.
type MMTelBuild struct {
	Tag     string `json:"tag"`
	Commit  string `json:"commit"`
	Schema  int    `json:"schema"`
	BuiltAt string `json:"built_at,omitempty"`
}

// MMTelPin is the tag the installed EasyIMS release pins.
type MMTelPin struct {
	Repo   string `json:"repo"`
	Tag    string `json:"tag"`
	Commit string `json:"commit"`
	Schema int    `json:"schema"`
}

// MMTelRunning is what the running daemon reports about itself.
type MMTelRunning struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
}

// MMTelNodeJob is the node's own component job (id and state as the node reports them).
type MMTelNodeJob struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	State string `json:"state"`
}

func (j *MMTelNodeJob) UnmarshalJSON(b []byte) error {
	var w struct {
		ID    json.RawMessage `json:"id"`
		Kind  string          `json:"kind"`
		State string          `json:"state"`
	}
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	j.ID, j.Kind, j.State = strings.Trim(string(w.ID), `"`), w.Kind, w.State
	return nil
}

// MMTelComponent is one node's GET /system/mmtel.
type MMTelComponent struct {
	Installed *MMTelBuild   `json:"installed"`
	Previous  *MMTelBuild   `json:"previous"`
	Pinned    MMTelPin      `json:"pinned"`
	Running   *MMTelRunning `json:"running"`
	Service   string        `json:"service" doc:"The systemd ActiveState of easyims-mmtel.service"`
	Job       *MMTelNodeJob `json:"job"`
}

// MMTelTag is one tag of the repository.
type MMTelTag struct {
	Tag        string `json:"tag"`
	Commit     string `json:"commit"`
	Schema     int    `json:"schema"`
	Compatible bool   `json:"compatible" doc:"The tag's schema equals the pinned schema of the node"`
}

// MMTelTags is GET /system/mmtel/tags.
type MMTelTags struct {
	Repo      string     `json:"repo"`
	FetchedAt string     `json:"fetched_at"`
	Tags      []MMTelTag `json:"tags"`
}

// MMTelNodeView is one IMS node as the MMTel Server page shows it.
type MMTelNodeView struct {
	Node string `json:"node" enum:"a,b"`
	Role string `json:"role" enum:"active,standby,single,unknown"`
	MMTelComponent
	Error string `json:"error,omitempty" doc:"Why the node could not be read"`
}

// MMTelView is GET /ims/mmtel.
type MMTelView struct {
	Repo       string          `json:"repo"`
	Nodes      []MMTelNodeView `json:"nodes"`
	Single     bool            `json:"single" doc:"One IMS node by design: the component is upgraded on that node alone"`
	Tags       *MMTelTags      `json:"tags,omitempty" doc:"The tags of the repository as the active node lists them (cached for a minute)"`
	TagsError  string          `json:"tags_error,omitempty"`
	RunningJob uint64          `json:"running_job,omitempty" doc:"The EasyManager job that is running: GET /jobs/{id}, or the websocket topic job:<id>"`
}

// MMTelJob is one upgrade or rollback of the component on the IMS nodes.
type MMTelJob struct {
	API   ImsCaller
	Clock Clock
	// Rollback puts each node's previous build back; otherwise Ref and Commit are the tag and the commit it must resolve to.
	Rollback    bool
	Ref, Commit string

	Poll         time.Duration // how often a wait looks again
	JobTimeout   time.Duration // a node's component job (a build: minutes)
	CheckTimeout time.Duration // the daemon runs the target after the job

	order []string          // the nodes in the order they are changed: the standby first
	roles map[string]string // by node
	want  map[string]string // the commit each node must run afterwards
}

// NewMMTelJob has the production timings.
func NewMMTelJob(api ImsCaller, rollback bool, ref, commit string) *MMTelJob {
	return &MMTelJob{API: api, Clock: realClock{}, Rollback: rollback, Ref: ref, Commit: commit,
		Poll: 3 * time.Second, JobTimeout: 20 * time.Minute, CheckTimeout: 60 * time.Second}
}

// Steps are the job's steps: the standby, then the active node.
func (u *MMTelJob) Steps() []jobs.Step {
	st := func(name string, f func(context.Context, func(string)) error) jobs.Step {
		return jobs.Step{Name: name, Do: func(sc *jobs.StepContext) error { return f(sc, sc.Detail) }}
	}
	verb := "Upgrade"
	if u.Rollback {
		verb = "Roll back"
	}
	return []jobs.Step{
		st("Check the nodes and the target", u.preflight),
		st(verb+" the standby node (the only node of a single IMS)", func(ctx context.Context, d func(string)) error { return u.changeNode(ctx, d, 0) }),
		st(verb+" the active node", func(ctx context.Context, d func(string)) error { return u.changeNode(ctx, d, 1) }),
		st("Final checks on every node", u.finalChecks),
	}
}

func (u *MMTelJob) read(ctx context.Context, node string) (*MMTelComponent, error) {
	var c MMTelComponent
	if err := u.API.ImsNodeCall(ctx, node, http.MethodGet, "/api/v1/system/mmtel", nil, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

// until calls f every Poll until it returns nil or the timeout passes; a stopError ends it at once.
func (u *MMTelJob) until(ctx context.Context, timeout time.Duration, f func() error) error {
	deadline := u.Clock.Now().Add(timeout)
	for {
		err := f()
		if err == nil {
			return nil
		}
		var stop *stopError
		if errors.As(err, &stop) {
			return err
		}
		if !u.Clock.Now().Before(deadline) {
			return fmt.Errorf("gave up after %s: %w", timeout, err)
		}
		if serr := u.Clock.Sleep(ctx, u.Poll); serr != nil {
			return serr
		}
	}
}

func jobBusy(j *MMTelNodeJob) bool {
	if j == nil {
		return false
	}
	switch j.State {
	case "", "done", "succeeded", "failed", "rolled_back", "partial", "canceled", "cancelled":
		return false
	}
	return true
}

func (u *MMTelJob) preflight(ctx context.Context, detail func(string)) error {
	if !u.Rollback && (u.Ref == "" || !fullCommit.MatchString(u.Commit)) {
		return errors.New("the upgrade needs a tag and the full 40-character commit it must resolve to")
	}
	letters := u.API.ImsLetters(ctx)
	if len(letters) == 0 {
		return errors.New("EasyManager owns no IMS node: claim it on Adopt and Own")
	}
	u.roles, u.want = map[string]string{}, map[string]string{}
	comps := map[string]*MMTelComponent{}
	for _, n := range letters {
		c, err := u.read(ctx, n)
		if err != nil {
			return fmt.Errorf("IMS node %s cannot be read, so nothing is changed: %w", up(n), err)
		}
		if jobBusy(c.Job) {
			return fmt.Errorf("IMS node %s has an MMTel Server job running (%s): wait for it to finish", up(n), c.Job.State)
		}
		comps[n] = c
		if u.Rollback {
			if c.Previous == nil || !fullCommit.MatchString(c.Previous.Commit) {
				return fmt.Errorf("IMS node %s has no previous MMTel Server build to go back to", up(n))
			}
			u.want[n] = c.Previous.Commit
		} else {
			u.want[n] = u.Commit
			if c.Running != nil && c.Running.Commit == u.Commit {
				detail(fmt.Sprintf("IMS node %s runs the target commit already", up(n)))
			}
		}
		r := "single"
		if len(letters) > 1 {
			if r, err = u.API.ImsRole(ctx, n); err != nil {
				return fmt.Errorf("the role of IMS node %s cannot be read: %w", up(n), err)
			}
		}
		u.roles[n] = r
	}
	if len(letters) == 1 {
		u.order = []string{letters[0]}
	} else {
		var act, stb string
		for _, n := range letters {
			switch u.roles[n] {
			case "active":
				act = n
			case "standby":
				stb = n
			}
		}
		if act == "" || stb == "" || act == stb {
			return fmt.Errorf("the IMS pair must have one active and one standby node (A is %q, B is %q)", u.roles[letters[0]], u.roles[letters[1]])
		}
		u.order = []string{stb, act}
	}
	if !u.Rollback {
		// the tag list comes from the node that serves (any node answers the same; the first in order is the standby)
		src := u.order[len(u.order)-1]
		var tg MMTelTags
		if err := u.API.ImsNodeCall(ctx, src, http.MethodGet, "/api/v1/system/mmtel/tags", nil, &tg); err != nil {
			return fmt.Errorf("the tags of %s cannot be listed through IMS node %s: %w", MMTelRepo, up(src), err)
		}
		var hit *MMTelTag
		for i := range tg.Tags {
			if tg.Tags[i].Tag == u.Ref {
				hit = &tg.Tags[i]
			}
		}
		switch {
		case hit == nil:
			return fmt.Errorf("the tag %s is not in the repository's tag list", u.Ref)
		case !hit.Compatible:
			return fmt.Errorf("the tag %s needs another schema than this EasyIMS release pins: upgrade EasyIMS first", u.Ref)
		case hit.Commit != u.Commit:
			return fmt.Errorf("the tag %s resolves to %s, not the expected %s: nothing was changed", u.Ref, short(hit.Commit), short(u.Commit))
		}
	}
	for _, n := range u.order {
		detail(fmt.Sprintf("IMS node %s: %s, target %s", up(n), u.roles[n], short(u.want[n])))
	}
	return nil
}

// changeNode changes the i-th node of the order (0: the standby, or the single node; 1: the active node).
func (u *MMTelJob) changeNode(ctx context.Context, detail func(string), i int) error {
	if i >= len(u.order) {
		detail("A single IMS node: nothing more to do")
		return nil
	}
	node := u.order[i]
	err := u.changeOne(ctx, detail, node)
	if err != nil && i == 0 && len(u.order) > 1 {
		return fmt.Errorf("%w (IMS node %s, the active node, was not touched)", err, up(u.order[1]))
	}
	return err
}

type mmtelJobRead struct {
	Status string `json:"status"`
	State  string `json:"state"`
	Error  string `json:"error"`
}

func (u *MMTelJob) changeOne(ctx context.Context, detail func(string), node string) error {
	path, body := "/api/v1/system/mmtel/upgrade", map[string]any{"ref": u.Ref, "expected_commit": u.Commit, "confirm": true}
	if u.Rollback {
		path, body = "/api/v1/system/mmtel/rollback", map[string]any{"confirm": true}
	}
	var r struct {
		JobID json.RawMessage `json:"job_id"`
	}
	if err := u.API.ImsNodeCall(ctx, node, http.MethodPost, path, body, &r); err != nil {
		return fmt.Errorf("IMS node %s refused: %w", up(node), err)
	}
	id := strings.Trim(string(r.JobID), `"`)
	detail(fmt.Sprintf("IMS node %s: job %s started", up(node), id))
	err := u.until(ctx, u.JobTimeout, func() error {
		var j mmtelJobRead
		if err := u.API.ImsNodeCall(ctx, node, http.MethodGet, "/api/v1/jobs/"+id, nil, &j); err != nil {
			var ne *NodeError
			if errors.As(err, &ne) && (ne.Status == http.StatusForbidden || ne.Status == http.StatusNotFound || ne.Status == http.StatusMethodNotAllowed) {
				// a standby serves the component's own operations but not necessarily the job list: the component reports its job
				c, rerr := u.read(ctx, node)
				if rerr != nil {
					return rerr
				}
				if c.Job != nil && c.Job.ID == id {
					j.Status = c.Job.State
				} else {
					return nil // no longer its current job: the commit check decides
				}
			} else {
				return err
			}
		}
		state := j.Status
		if state == "" {
			state = j.State
		}
		switch state {
		case "succeeded", "done":
			return nil
		case "failed", "rolled_back", "partial", "canceled", "cancelled":
			return &stopError{fmt.Errorf("IMS node %s: the job %s: %s", up(node), state, orStr(strings.TrimSpace(j.Error), "no reason given"))}
		}
		return errors.New("the job is " + orStr(state, "unknown"))
	})
	if err != nil {
		var stop *stopError
		if errors.As(err, &stop) {
			return stop.err
		}
		return fmt.Errorf("IMS node %s: %w", up(node), err)
	}
	return u.verify(ctx, node)
}

// verify: the node has the target build installed and, where the service
// runs, the daemon runs it. easyims-mmtel runs on the active node only (it
// is one of the IMS pair's active-only units): a standby's service is
// inactive, so its installed build is what is checked there.
func (u *MMTelJob) verify(ctx context.Context, node string) error {
	_, err := u.checkNode(ctx, node)
	return err
}

// checkNode waits until verify's conditions hold; running says whether the
// daemon runs on the node.
func (u *MMTelJob) checkNode(ctx context.Context, node string) (running bool, err error) {
	want := u.want[node]
	err = u.until(ctx, u.CheckTimeout, func() error {
		c, err := u.read(ctx, node)
		if err != nil {
			return fmt.Errorf("does not answer yet: %w", err)
		}
		if c.Installed == nil || c.Installed.Commit != want {
			got := "nothing"
			if c.Installed != nil {
				got = short(c.Installed.Commit)
			}
			return fmt.Errorf("%s is installed, not %s", got, short(want))
		}
		switch c.Service {
		case "active":
			if c.Running == nil || c.Running.Commit != want {
				got := "nothing"
				if c.Running != nil {
					got = short(c.Running.Commit)
				}
				return fmt.Errorf("the daemon runs %s, not %s", got, short(want))
			}
			running = true
		case "inactive":
			running = false // the standby: the active node runs the service
		default:
			return fmt.Errorf("easyims-mmtel.service is %s", orStr(c.Service, "unknown"))
		}
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("IMS node %s: %w", up(node), err)
	}
	return running, nil
}

func (u *MMTelJob) finalChecks(ctx context.Context, detail func(string)) error {
	for _, n := range u.order {
		running, err := u.checkNode(ctx, n)
		if err != nil {
			return err
		}
		if running {
			detail(fmt.Sprintf("IMS node %s runs %s", up(n), short(u.want[n])))
		} else {
			detail(fmt.Sprintf("IMS node %s has %s installed (the MMTel Server runs on the active node only)", up(n), short(u.want[n])))
		}
	}
	return nil
}

// ---- the Service side

// ImsNodeCall calls one IMS node by letter with EasyManager's owner token.
func (s *Service) ImsNodeCall(ctx context.Context, letter, method, path string, in, out any) error {
	return (&productNodes{s: s, kind: "ims"}).do(ctx, letter, method, path, in, out)
}

// ImsLetters are the IMS nodes of the cluster.
func (s *Service) ImsLetters(context.Context) []string {
	return (&productNodes{s: s, kind: "ims"}).Letters()
}

// ImsRole reads the node's HA role.
func (s *Service) ImsRole(ctx context.Context, letter string) (string, error) {
	var h haStatusRead
	if err := s.ImsNodeCall(ctx, letter, http.MethodGet, "/api/v1/ha/status", nil, &h); err != nil {
		return "", err
	}
	if !h.Paired {
		return "single", nil
	}
	return h.Status.Role, nil
}

type mmtelTagCache struct {
	mu   sync.Mutex
	at   time.Time
	tags *MMTelTags
}

// MMTelView reads both IMS nodes' component state and the tag list of the active node.
func (s *Service) MMTelView(ctx context.Context) *MMTelView {
	v := &MMTelView{Repo: MMTelRepo, Nodes: []MMTelNodeView{}}
	letters := s.ImsLetters(ctx)
	v.Single = len(letters) == 1
	tagNode := ""
	for _, n := range letters {
		nv := MMTelNodeView{Node: n, Role: "unknown"}
		if v.Single {
			nv.Role = "single"
		} else if r, err := s.ImsRole(ctx, n); err == nil && r != "" {
			nv.Role = r
		}
		var c MMTelComponent
		if err := s.ImsNodeCall(ctx, n, http.MethodGet, "/api/v1/system/mmtel", nil, &c); err != nil {
			nv.Error = err.Error()
		} else {
			nv.MMTelComponent = c
			if tagNode == "" || nv.Role == "active" || nv.Role == "single" {
				tagNode = n
			}
		}
		v.Nodes = append(v.Nodes, nv)
	}
	if tagNode != "" {
		v.Tags, v.TagsError = s.mmtelTagList(ctx, tagNode)
	}
	v.RunningJob = s.mmtelRunning(ctx)
	return v
}

func (s *Service) mmtelTagList(ctx context.Context, node string) (*MMTelTags, string) {
	c := &s.mmtelTags
	c.mu.Lock()
	defer c.mu.Unlock()
	now := s.o.Now()
	if c.tags != nil && now.Sub(c.at) < 60*time.Second {
		return c.tags, ""
	}
	var t MMTelTags
	if err := s.ImsNodeCall(ctx, node, http.MethodGet, "/api/v1/system/mmtel/tags", nil, &t); err != nil {
		return c.tags, err.Error()
	}
	c.tags, c.at = &t, now
	return c.tags, ""
}

func (s *Service) mmtelRunning(ctx context.Context) uint64 {
	s.upgradeMu.Lock()
	id := s.mmtelJob
	s.upgradeMu.Unlock()
	if id == 0 || s.o.Jobs == nil {
		return 0
	}
	if j, err := s.o.Jobs.Get(ctx, id); err == nil && j.FinishedAt == nil {
		return id
	}
	return 0
}

// MMTelRequest asks for an upgrade (Ref and Commit) or a rollback.
type MMTelRequest struct {
	Rollback    bool
	Ref, Commit string
	By          uint64
}

// StartMMTel starts the component job and returns its id. Every IMS node must be owned.
func (s *Service) StartMMTel(ctx context.Context, in MMTelRequest) (uint64, error) {
	if !in.Rollback && (in.Ref == "" || !fullCommit.MatchString(in.Commit)) {
		return 0, &InputError{"give the tag and the full 40-character commit it must resolve to"}
	}
	if len(s.ImsLetters(ctx)) == 0 {
		return 0, &InputError{"EasyManager must own the IMS node to change its MMTel Server: claim it on Adopt and Own"}
	}
	s.startMu.Lock()
	defer s.startMu.Unlock()
	if s.mmtelRunning(ctx) != 0 {
		return 0, ErrMMTelRunning
	}
	u := NewMMTelJob(s, in.Rollback, in.Ref, in.Commit)
	kind, title, input := "ims.mmtel.upgrade", "Upgrade the MMTel Server to "+in.Ref, map[string]any{"ref": in.Ref, "commit": in.Commit}
	if in.Rollback {
		kind, title, input = "ims.mmtel.rollback", "Roll the MMTel Server back to the previous build", map[string]any{}
	}
	id, err := s.o.Jobs.Start(ctx, jobs.Spec{Kind: kind, Title: title, CreatedBy: in.By, Trigger: "MMTel Server page", Input: input, Steps: u.Steps(),
		Result: func(*jobs.StepContext) any { return map[string]any{"commit": in.Commit} }})
	if err != nil {
		return 0, err
	}
	s.upgradeMu.Lock()
	s.mmtelJob = id
	s.upgradeMu.Unlock()
	return id, nil
}

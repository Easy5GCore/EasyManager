package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/secretstore"
)

// SecretGetter reads channel secrets.
type SecretGetter interface {
	Get(ctx context.Context, name string) (string, error)
}

// GatherInput is what the engine remembers and hands to the sources.
type GatherInput struct {
	JobCursor    uint64
	JobCursorSet bool
	Marks        map[string]string
	// Active are the conditions tracked now (a source that cannot read a node repeats that node's).
	Active []Tracked
}

// GatherFunc reads every source. It returns an error only when nothing
// could be read; a source that fails is left out of Observation.Known.
type GatherFunc func(ctx context.Context, rules []Rule, in GatherInput) (Observation, error)

// Service evaluates the rules and delivers alerts.
type Service struct {
	Store   *Store
	Secrets SecretGetter
	Opts    SendOptions
	Log     *slog.Logger
	Gather  GatherFunc
	// Changed, when set, is called after a tick moved the alert state.
	Changed func()
	// Now is the clock (tests set it).
	Now func() time.Time

	mu     sync.Mutex // guards state and saved
	state  State
	loaded bool
	saved  []byte
}

// Interval is how often the sources are read: the owner's rule is that no
// status is slower than 5 seconds.
const Interval = 5 * time.Second

// StartDelay is how long the first round waits after start.
const StartDelay = 30 * time.Second

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// Run evaluates until ctx ends. The first round waits, so a restart of
// EasyManager (or of the host) doesn't alert about services still starting.
func (s *Service) Run(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(StartDelay):
	}
	t := time.NewTicker(Interval)
	defer t.Stop()
	lastPrune := time.Time{}
	for {
		s.Tick(ctx)
		if time.Since(lastPrune) > time.Hour {
			lastPrune = time.Now()
			if err := s.Store.Prune(ctx); err != nil {
				s.Log.Warn("alerts: pruning the history failed", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Service) load(ctx context.Context) error {
	if s.loaded {
		return nil
	}
	st, err := s.Store.LoadState(ctx)
	if err != nil {
		return err
	}
	s.state, s.loaded = st, true
	return nil
}

// Tick reads the sources once and sends what is due.
func (s *Service) Tick(ctx context.Context) {
	rules, err := s.Store.Rules(ctx)
	if err != nil {
		s.Log.Warn("alerts: reading the rules failed", "err", err)
		return
	}
	s.mu.Lock()
	if err := s.load(ctx); err != nil {
		s.mu.Unlock()
		s.Log.Warn("alerts: reading the state failed", "err", err)
		return
	}
	in := GatherInput{JobCursor: s.state.JobCursor, JobCursorSet: s.state.JobCursorSet, Marks: maps.Clone(s.state.Marks)}
	for _, t := range s.state.Active {
		in.Active = append(in.Active, *t)
	}
	s.mu.Unlock()
	now := s.now()
	sils, err := s.Store.Silences(ctx, now)
	if err != nil {
		s.Log.Warn("alerts: reading the silences failed", "err", err)
		return
	}
	silenced := func(rule, key string) bool {
		for _, x := range sils {
			if x.Matches(rule, key, now) {
				return true
			}
		}
		return false
	}

	obs, err := s.Gather(ctx, rules, in)
	if err != nil {
		s.Log.Warn("alerts: reading the sources failed", "err", err)
		return
	}
	s.mu.Lock()
	notices := StepWith(&s.state, now, obs, rules, silenced)
	b, _ := json.Marshal(s.state)
	changed := !bytes.Equal(b, s.saved)
	st := s.state
	s.mu.Unlock()
	if changed {
		if err := s.Store.SaveState(ctx, st); err != nil {
			s.Log.Warn("alerts: saving the state failed", "err", err)
		} else {
			s.mu.Lock()
			s.saved = b
			s.mu.Unlock()
		}
	}
	for _, n := range notices {
		s.Dispatch(ctx, n)
	}
	if (changed || len(notices) > 0) && s.Changed != nil {
		s.Changed()
	}
}

// Active returns the conditions being tracked: firing, or waiting out
// their hold-down.
func (s *Service) Active(ctx context.Context) ([]Tracked, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.load(ctx); err != nil {
		return nil, err
	}
	out := make([]Tracked, 0, len(s.state.Active))
	for _, t := range s.state.Active {
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Firing != out[j].Firing {
			return out[i].Firing
		}
		return out[i].Since.Before(out[j].Since)
	})
	return out, nil
}

// Ack acknowledges an active alert: no more reminders until it clears.
// It reports whether the alert is active.
func (s *Service) Ack(ctx context.Context, rule, key, by string, ack bool) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.load(ctx); err != nil {
		return false, err
	}
	t := s.state.Active[rule+"|"+key]
	if t == nil {
		return false, nil
	}
	t.Acked = ack
	if ack {
		t.AckedBy, t.AckedAt = by, s.now()
	} else {
		t.AckedBy, t.AckedAt = "", time.Time{}
	}
	if err := s.Store.SaveState(ctx, s.state); err != nil {
		return true, err
	}
	s.saved = nil
	if s.Changed != nil {
		go s.Changed()
	}
	return true, nil
}

func (s *Service) secret(ctx context.Context, c Channel) string {
	if s.Secrets == nil {
		return ""
	}
	v, err := s.Secrets.Get(ctx, SecretName(c.ID))
	if err != nil && !errors.Is(err, secretstore.ErrNotFound) {
		s.Log.Warn("alerts: reading a channel secret failed", "channel", c.ID, "err", err)
	}
	return v
}

// deliver sends m through one channel and records the outcome.
func (s *Service) deliver(ctx context.Context, c Channel, n Notice) Delivery {
	e := Delivery{At: n.Msg.At, State: n.Msg.State, Severity: n.Msg.Severity, Rule: n.Msg.Rule, Key: n.Msg.Key, Title: n.Msg.Title, Detail: n.Msg.Detail,
		ChannelID: c.ID, ChannelName: c.Name, ChannelType: c.Type}
	if err := Send(ctx, c, s.secret(ctx, c), n.Msg, s.Opts); err != nil {
		e.Error = err.Error()
	} else {
		e.OK = true
	}
	if err := s.Store.AddDelivery(ctx, e); err != nil {
		s.Log.Warn("alerts: recording a delivery failed", "err", err)
	}
	if !e.OK {
		s.Log.Warn("alerts: delivery failed", "channel", c.Name, "type", c.Type, "err", e.Error)
	}
	return e
}

// Dispatch sends a notice to the channels its rule names (every enabled
// channel when it names none), and records each delivery.
func (s *Service) Dispatch(ctx context.Context, n Notice) {
	cs, err := s.Store.Channels(ctx)
	if err != nil {
		s.Log.Warn("alerts: reading the channels failed", "err", err)
		return
	}
	var targets []Channel
	for _, c := range cs {
		if c.Enabled && (len(n.Rule.Channels) == 0 || slices.Contains(n.Rule.Channels, c.ID)) {
			targets = append(targets, c)
		}
	}
	if len(targets) == 0 {
		e := Delivery{At: n.Msg.At, State: n.Msg.State, Severity: n.Msg.Severity, Rule: n.Msg.Rule, Key: n.Msg.Key, Title: n.Msg.Title, Detail: n.Msg.Detail,
			Error: "no enabled channel receives this rule's alerts: add one on the Channels tab"}
		if err := s.Store.AddDelivery(ctx, e); err != nil {
			s.Log.Warn("alerts: recording an alert failed", "err", err)
		}
		return
	}
	var wg sync.WaitGroup
	for _, c := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.deliver(ctx, c, n)
		}()
	}
	wg.Wait()
}

// SendTest sends a test message through one channel.
func (s *Service) SendTest(ctx context.Context, c Channel) Delivery {
	return s.deliver(ctx, c, Notice{Msg: Message{
		Title: "Test alert", Detail: fmt.Sprintf("This is a test message for the channel %q. If you can read it, alerts to this channel work.", c.Name),
		Severity: SevInfo, State: StateTest, At: s.now()}})
}

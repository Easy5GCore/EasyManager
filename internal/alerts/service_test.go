package alerts

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/testdb"
)

func TestMain(m *testing.M) { os.Exit(testdb.Main(m)) }

type fakeSecrets map[string]string

func (f fakeSecrets) Get(_ context.Context, name string) (string, error) { return f[name], nil }

// The engine end to end on a real database: a node alert fires once to the channel, is not repeated, can be
// acknowledged and silenced, and clears with one resolved message. Nothing real is contacted: the Telegram API is a test server.
func TestEngineDeliversOnceAckSilenceAndResolve(t *testing.T) {
	db := testdb.New(t)
	ctx := context.Background()
	var mu sync.Mutex
	var sent []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		sent = append(sent, string(b))
		mu.Unlock()
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer api.Close()

	store := NewStore(db)
	if err := store.SaveChannels(ctx, []Channel{{ID: "c0000abcd", Name: "Ops", Type: KindTelegram, Enabled: true, ChatID: "-1001"}}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	var present []Condition
	svc := &Service{Store: store, Secrets: fakeSecrets{SecretName("c0000abcd"): "123456:test-token-not-real-xxxxxxxx"}, Log: slog.New(slog.DiscardHandler),
		Opts: SendOptions{TelegramAPI: api.URL}, Now: func() time.Time { return now },
		Gather: func(context.Context, []Rule, GatherInput) (Observation, error) {
			return Observation{Conditions: present, Known: map[string]bool{RuleNodeAlert: true}}, nil
		}}
	count := func() int { mu.Lock(); defer mu.Unlock(); return len(sent) }

	present = []Condition{{Rule: RuleNodeAlert, Key: "core-a/disk_low/root", Title: "EasyOpen5GS node A: disk 96% full", Severity: SevCritical, Source: "EasyOpen5GS node A"}}
	svc.Tick(ctx)
	if count() != 1 || !strings.Contains(sent[0], "CRITICAL") || !strings.Contains(sent[0], "disk 96%") {
		t.Fatalf("firing: %v", sent)
	}
	now = now.Add(5 * time.Second)
	svc.Tick(ctx)
	if count() != 1 {
		t.Fatalf("de-duplication: sent again: %v", sent)
	}
	act, _ := svc.Active(ctx)
	if len(act) != 1 || !act[0].Firing || act[0].Severity != SevCritical {
		t.Fatalf("active %+v", act)
	}
	if ok, err := svc.Ack(ctx, RuleNodeAlert, "core-a/disk_low/root", "admin", true); !ok || err != nil {
		t.Fatalf("ack %v %v", ok, err)
	}
	if ok, _ := svc.Ack(ctx, RuleNodeAlert, "nope", "admin", true); ok {
		t.Fatal("acked an alert that does not exist")
	}
	now = now.Add(300 * time.Minute) // past the repeat of 240 minutes
	svc.Tick(ctx)
	if count() != 1 {
		t.Fatalf("an acknowledged alert reminded: %v", sent)
	}
	// Silenced: the resolved message is held back too.
	if err := store.AddSilence(ctx, Silence{ID: "c1111aaaa", Rule: RuleNodeAlert, KeyPrefix: "core-a/", CreatedAt: now, EndsAt: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	present = nil
	svc.Tick(ctx)
	if count() != 1 {
		t.Fatalf("a silenced alert sent a resolved message: %v", sent)
	}
	// A new one after the silence, then it clears: one resolved message.
	now = now.Add(2 * time.Hour)
	present = []Condition{{Rule: RuleNodeAlert, Key: "core-b/disk_low/root", Title: "EasyOpen5GS node B: disk 90% full", Severity: SevWarning}}
	svc.Tick(ctx)
	present = nil
	now = now.Add(time.Minute)
	svc.Tick(ctx)
	if count() != 3 || !strings.Contains(sent[2], "RESOLVED") {
		t.Fatalf("resolved: %d %v", count(), sent)
	}
	hist, total, err := store.History(ctx, 50, 0, "", false)
	if err != nil || total != 3 || !hist[0].OK {
		t.Fatalf("history %d %v %v", total, err, hist)
	}
	for _, h := range hist {
		if strings.Contains(h.Detail+h.Error+h.Title, "test-token") {
			t.Fatal("a secret reached the history")
		}
	}
	// The state survives a restart.
	svc2 := &Service{Store: store, Log: slog.New(slog.DiscardHandler)}
	if act, err := svc2.Active(ctx); err != nil || len(act) != 0 {
		t.Fatalf("state after restart: %v %v", act, err)
	}
	if sl, err := store.Silences(ctx, now); err != nil || len(sl) != 0 {
		t.Fatalf("silences %v %v", sl, err)
	}
	if ok, _ := store.DeleteSilence(ctx, "c1111aaaa"); !ok {
		t.Fatal("silence not deleted")
	}
}

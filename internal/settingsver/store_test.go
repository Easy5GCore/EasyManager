package settingsver

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/db"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	spec := os.Getenv("EASYMANAGER_TEST_DB")
	if spec == "" {
		t.Skip("EASYMANAGER_TEST_DB not set (user:password@host:port/database)")
	}
	cred, rest, _ := strings.Cut(spec, "@")
	user, pass, _ := strings.Cut(cred, ":")
	addr, name, _ := strings.Cut(rest, "/")
	ctx := context.Background()
	d, err := db.Open(ctx, appconfig.Database{User: user, Password: pass, Address: addr, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	return New(d)
}

type retention struct {
	MaxMessages int `json:"max_messages"`
	MaxAgeHours int `json:"max_age_hours"`
}

func TestRecordListGet(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	kind := "test" + strings.ToLower(strings.ReplaceAll(t.Name(), "/", ""))[:8]
	if _, err := s.db.ExecContext(ctx, `DELETE FROM settings_versions WHERE kind = ?`, kind); err != nil {
		t.Fatal(err)
	}
	alice := audit.Actor{Type: "user", ID: 1, Name: "alice"}

	// The first change records what was in force before it, too.
	id1, err := s.Record(ctx, kind, retention{100000, 24}, retention{200000, 24}, SourceSave, alice, "more messages")
	if err != nil {
		t.Fatal(err)
	}
	vs, err := s.List(ctx, kind, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 2 || vs[0].ID != id1 || vs[0].Source != SourceSave || vs[0].ActorName != "alice" || vs[1].Source != SourceInitial {
		t.Fatalf("versions: %+v", vs)
	}

	// Saving the same value again records nothing.
	id2, err := s.Record(ctx, kind, retention{200000, 24}, retention{200000, 24}, SourceSave, alice, "")
	if err != nil || id2 != id1 {
		t.Fatalf("same value: id %d (want %d), %v", id2, id1, err)
	}

	// A rollback is a new version; history isn't rewritten.
	id3, err := s.Record(ctx, kind, retention{200000, 24}, retention{100000, 24}, SourceRollback, alice, "Rolled back to version 1")
	if err != nil {
		t.Fatal(err)
	}
	vs, _ = s.List(ctx, kind, 0)
	if len(vs) != 3 || vs[0].ID != id3 || vs[0].Source != SourceRollback {
		t.Fatalf("versions after rollback: %+v", vs)
	}
	if vs[0].SHA256 != vs[2].SHA256 {
		t.Error("the same value has another sha256")
	}

	v, err := s.Get(ctx, kind, vs[2].ID)
	if err != nil {
		t.Fatal(err)
	}
	var r retention
	if err := json.Unmarshal(v.Value, &r); err != nil || r.MaxMessages != 100000 {
		t.Fatalf("initial value: %s (%v)", v.Value, err)
	}
	if _, err := s.Get(ctx, "other", vs[2].ID); err != ErrNotFound {
		t.Fatalf("another kind's version: %v", err)
	}
}

func TestEncodeIsStable(t *testing.T) {
	a, sa, _ := Encode(map[string]int{"b": 2, "a": 1})
	b, sb, _ := Encode(map[string]int{"a": 1, "b": 2})
	if a != b || sa != sb {
		t.Fatalf("%s %s", a, b)
	}
}

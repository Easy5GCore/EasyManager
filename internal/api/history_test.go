package api

import (
	"slices"
	"strings"
	"testing"
)

func TestJSONChanges(t *testing.T) {
	a := []byte(`{"max_messages":100000,"max_age_hours":24,"list":["a","b"],"nested":{"x":1}}`)
	b := []byte(`{"max_messages":200000,"max_age_hours":24,"list":["a"],"nested":{"x":1,"y":true}}`)
	got := jsonChanges(a, b)
	want := []string{`list[1]: "b" → (none)`, "max_messages: 100000 → 200000", "nested.y: (none) → true"}
	if !slices.Equal(got, want) {
		t.Fatalf("changes %q, want %q", got, want)
	}
	if len(jsonChanges(a, a)) != 0 {
		t.Fatal("no change expected")
	}
}

func TestRedaction(t *testing.T) {
	out := prettyRedacted(map[string]any{"pstn": map[string]any{"carriers": []any{map[string]any{"name": "c1", "password": "hunter2", "has_password": true}}},
		"opc": "00112233", "public_key": "ssh-ed25519 AAAA"})
	if strings.Contains(out, "hunter2") || strings.Contains(out, "00112233") {
		t.Fatalf("a secret is shown: %s", out)
	}
	if !strings.Contains(out, "ssh-ed25519") || !strings.Contains(out, `"has_password": true`) {
		t.Fatalf("too much redacted: %s", out)
	}
	ch := jsonChanges([]byte(`{"password":"a"}`), []byte(`{"password":"b"}`))
	if len(ch) != 0 {
		t.Fatalf("a secret change is listed: %q", ch)
	}
}

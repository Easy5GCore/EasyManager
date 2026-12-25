// Package logging configures structured logging with secret redaction.
//
// Secrets must never reach logs (brief §security). Two mechanisms enforce it:
//   - values of type Secret always log as «redacted»;
//   - attributes whose key looks secret (password, token, k, opc, ...) are
//     replaced by «redacted» regardless of their value type.
package logging

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/Easy5GCore/EasyManager/internal/secretkey"
)

// Redacted is the placeholder written instead of a secret value.
const Redacted = "«redacted»"

// Secret wraps a sensitive string so that it can never be logged by accident.
type Secret string

// LogValue implements slog.LogValuer.
func (Secret) LogValue() slog.Value { return slog.StringValue(Redacted) }

// String keeps fmt from printing the value.
func (Secret) String() string { return Redacted }

// GoString keeps %#v from printing the value.
func (Secret) GoString() string { return Redacted }

// Reveal returns the underlying value. Call it only where the value is used.
func (s Secret) Reveal() string { return string(s) }

// secretKeys are attribute keys (lower-cased, exact or suffix match) whose
// values are always redacted.
var secretKeys = []string{
	"password", "passwd", "pass", "secret", "token", "api_token", "apikey", "api_key",
	"authorization", "cookie", "session", "csrf", "totp", "otp",
	"k", "ki", "op", "opc", "amf_key", "ha1", "xres", "ck", "ik", "kek", "dek", "private_key",
}

// IsSecretKey reports whether an attribute key must be redacted: one of
// secretKeys (exact or as a suffix) or a name the config engine takes for
// a secret (internal/secretkey: provisioning_key, md5_cred, ...).
func IsSecretKey(key string) bool {
	k := strings.ToLower(key)
	for _, s := range secretKeys {
		if k == s || strings.HasSuffix(k, "_"+s) || strings.HasSuffix(k, "."+s) {
			return true
		}
	}
	return secretkey.Is(key)
}

func redactAttr(_ []string, a slog.Attr) slog.Attr {
	if IsSecretKey(a.Key) && a.Value.Kind() != slog.KindBool {
		return slog.String(a.Key, Redacted)
	}
	return a
}

// Options configures New.
type Options struct {
	Level  slog.Level
	JSON   bool
	Writer io.Writer
}

// New returns a logger with redaction applied to every attribute.
func New(o Options) *slog.Logger {
	w := o.Writer
	if w == nil {
		w = os.Stderr
	}
	ho := &slog.HandlerOptions{Level: o.Level, ReplaceAttr: redactAttr}
	var h slog.Handler
	if o.JSON {
		h = slog.NewJSONHandler(w, ho)
	} else {
		h = slog.NewTextHandler(w, ho)
	}
	return slog.New(h)
}

// ParseLevel maps "debug|info|warn|error" to a slog level (default info).
func ParseLevel(s string) slog.Level {
	switch strings.ToLower(s) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

type ctxKey struct{}

// With stores a logger in the context.
func With(ctx context.Context, l *slog.Logger) context.Context {
	return context.WithValue(ctx, ctxKey{}, l)
}

// From returns the context logger or the default logger.
func From(ctx context.Context) *slog.Logger {
	if l, ok := ctx.Value(ctxKey{}).(*slog.Logger); ok {
		return l
	}
	return slog.Default()
}

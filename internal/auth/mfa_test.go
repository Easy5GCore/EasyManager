package auth

import (
	"errors"
	"testing"
	"time"

	"github.com/pquerna/otp/hotp"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
)

const testSecret = "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP"

func TestMatchTOTPStep(t *testing.T) {
	now := time.Now().Unix() / 30
	code, err := hotp.GenerateCodeCustom(testSecret, uint64(now), totpOpts)
	if err != nil {
		t.Fatal(err)
	}
	step, ok := matchTOTPStep(testSecret, code, -1)
	if !ok || (step != now && step != now+1) { // the clock may tick between the two calls
		t.Fatalf("fresh code: step %d ok %v, want %d", step, ok, now)
	}
	if _, ok := matchTOTPStep(testSecret, code, step); ok {
		t.Error("a code whose step was already used must be refused")
	}
	old, _ := hotp.GenerateCodeCustom(testSecret, uint64(now-5), totpOpts)
	if _, ok := matchTOTPStep(testSecret, old, -1); ok && old != code {
		t.Error("a code from 5 steps ago must be refused")
	}
	if _, ok := matchTOTPStep(testSecret, "12345", -1); ok {
		t.Error("a short code must be refused")
	}
}

func TestPendingCapacityAndSingleUse(t *testing.T) {
	s := NewService(nil, nil, appconfig.Auth{})
	for i := 0; i < signInMax; i++ {
		if _, err := s.putPending(&pending{kind: kindSignIn}); err != nil {
			t.Fatalf("sign-in flow %d: %v", i, err)
		}
	}
	if _, err := s.putPending(&pending{kind: kindSignIn}); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("sign-in flows past the cap: err %v", err)
	}
	// A full set of passkey-only flows must not block MFA tickets.
	tok, err := s.putPending(&pending{kind: kindMFA, userID: 7})
	if err != nil {
		t.Fatalf("MFA ticket with sign-in flows full: %v", err)
	}
	if _, ok := s.takePending(tok, kindRegister); ok {
		t.Error("a ticket must not redeem as another kind")
	}
	if p, ok := s.takePending(tok, kindMFA); !ok || p.userID != 7 {
		t.Fatal("first take failed")
	}
	if _, ok := s.takePending(tok, kindMFA); ok {
		t.Error("second take of the same ticket must fail")
	}
}

func TestPendingExpiry(t *testing.T) {
	s := NewService(nil, nil, appconfig.Auth{})
	tok, _ := s.putPending(&pending{kind: kindMFA})
	s.pmu.Lock()
	for _, p := range s.pending {
		p.expires = time.Now().Add(-time.Second)
	}
	s.pmu.Unlock()
	if _, ok := s.getPending(tok, kindMFA); ok {
		t.Error("expired ticket returned")
	}
}

func TestCountAttempt(t *testing.T) {
	s := NewService(nil, nil, appconfig.Auth{})
	tok, _ := s.putPending(&pending{kind: kindMFA})
	p, _ := s.getPending(tok, kindMFA)
	for i := 0; i < mfaMaxAttempts; i++ {
		if !s.countAttempt(tok, p) {
			t.Fatalf("attempt %d refused", i+1)
		}
	}
	if s.countAttempt(tok, p) {
		t.Error("attempt past the limit allowed")
	}
	if _, ok := s.getPending(tok, kindMFA); ok {
		t.Error("ticket must be dropped after too many attempts")
	}
}

package netcfg

import (
	"bytes"
	"context"
	"os/exec"
	"time"
)

// Exec runs a program and returns its output (stdout, then stderr on error).
type Exec interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

// Clock is the time the helper reads and waits on (a test fakes it).
type Clock interface {
	Now() time.Time
	Sleep(d time.Duration)
}

// OSExec runs real programs.
type OSExec struct{}

// Run implements Exec.
func (OSExec) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	if err != nil {
		return append(out.Bytes(), errb.Bytes()...), err
	}
	return out.Bytes(), nil
}

// RealClock is the wall clock.
type RealClock struct{}

// Now implements Clock.
func (RealClock) Now() time.Time { return time.Now() }

// Sleep implements Clock.
func (RealClock) Sleep(d time.Duration) { time.Sleep(d) }

package centrallog

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestReadFrame(t *testing.T) {
	// LF-framed, octet-counted and unterminated frames on one stream, with blank lines and a NUL between them
	msg2 := "<13>1 - - - - - - octet one"
	in := "\r\n<30>Dec 28 10:00:00 epdg-a charon[12]: one\n" + itoa(len(msg2)) + " " + msg2 + "\n\x00<14>three without LF at the end"
	br := bufio.NewReader(strings.NewReader(in))
	var got []string
	for {
		m, tr, err := readFrame(br, 1024)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				t.Fatal(err)
			}
			break
		}
		if tr {
			t.Fatalf("truncated: %q", m)
		}
		got = append(got, string(m))
	}
	want := []string{"<30>Dec 28 10:00:00 epdg-a charon[12]: one", msg2, "<14>three without LF at the end"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("frames:\n%q\nwant\n%q", got, want)
	}

	// a long line is cut, the rest of it skipped
	long := "<14>" + strings.Repeat("x", 5000) + "\n<14>next\n"
	br = bufio.NewReaderSize(strings.NewReader(long), 16)
	m, tr, err := readFrame(br, 100)
	if err != nil || !tr || len(m) != 100 {
		t.Fatalf("long line: %d %v %v", len(m), tr, err)
	}
	m, tr, _ = readFrame(br, 100)
	if string(m) != "<14>next" || tr {
		t.Fatalf("after long line: %q %v", m, tr)
	}
	// a long octet-counted frame likewise
	br = bufio.NewReader(strings.NewReader("200 " + strings.Repeat("y", 200) + "5 <14>z"))
	m, tr, _ = readFrame(br, 50)
	if len(m) != 50 || !tr {
		t.Fatalf("long frame: %d %v", len(m), tr)
	}
	m, _, _ = readFrame(br, 50)
	if string(m) != "<14>z" {
		t.Fatalf("after long frame: %q", m)
	}
	// garbage where a count should be
	br = bufio.NewReader(strings.NewReader("12x <14>bad"))
	if _, _, err := readFrame(br, 50); !errors.Is(err, errFrame) {
		t.Fatalf("bad count: %v", err)
	}
}

func itoa(n int) string {
	var b [20]byte
	i := len(b)
	for {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
		if n == 0 {
			return string(b[i:])
		}
	}
}

func TestParseSyslog(t *testing.T) {
	now := time.Date(2026, 12, 28, 10, 0, 30, 0, time.UTC)
	src := Source{ID: "epdg-a", Product: ProductEPDG, Node: "a", Hostname: "EPDG-00101-A"}

	// rsyslog's traditional forward format (what the ePDG sends)
	m := parseSyslog([]byte("<30>Dec 28 10:00:00 EPDG-00101-A charon[1234]: 10[IKE] IKE_SA established"), now)
	e := m.toEntry(src, now, false)
	if e.Priority != 6 || e.Fields["facility"] != "daemon" || e.Unit != "charon" || e.Function != "charon" || e.Fields["pid"] != "1234" ||
		e.Message != "10[IKE] IKE_SA established" || e.Host != "EPDG-00101-A" || !e.Time.Equal(time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("3164: %+v %v", e, e.Fields)
	}
	if _, ok := e.Fields["hostname"]; ok {
		t.Fatal("same host name recorded as different")
	}
	// another claimed host name is kept as a field; the host is the source's
	m = parseSyslog([]byte("<13>Dec  8 09:59:59 other-host sshd: hello"), now)
	e = m.toEntry(src, now, false)
	if e.Host != "EPDG-00101-A" || e.Fields["hostname"] != "other-host" || e.Unit != "sshd" || e.Message != "hello" {
		t.Fatalf("other host: %+v %v", e, e.Fields)
	}
	// a zoneless time far from the receive time: the receive time, the sent one kept
	if !e.Time.Equal(now) || e.Fields["sent"] == "" {
		t.Fatalf("skewed time: %v %v", e.Time, e.Fields)
	}
	// late December read in early January is last year's
	jan := time.Date(2027, 1, 1, 0, 0, 5, 0, time.UTC)
	m = parseSyslog([]byte("<13>Dec 31 23:59:59 h app: x"), jan)
	if m.Time.Year() != 2026 {
		t.Fatalf("year: %v", m.Time)
	}
	// kernel
	m = parseSyslog([]byte("<4>Dec 28 10:00:00 EPDG-00101-A kernel: [ 12.3] eth0 up"), now)
	e = m.toEntry(src, now, false)
	if e.Unit != "kernel" || e.Function != "kernel" || e.Priority != 4 {
		t.Fatalf("kernel: %+v", e)
	}

	// RFC 5424 with structured data and a BOM
	m = parseSyslog([]byte(`<165>1 2026-12-28T10:00:00.123456+01:00 h1 app 77 ID47 [ex@1 a="x\"y" b="z\]"][other k="v"] `+"\uFEFF"+`the message`), now)
	if !m.Zoned || !m.Time.Equal(time.Date(2026, 12, 28, 9, 0, 0, 123456000, time.UTC)) || m.Hostname != "h1" || m.App != "app" || m.PID != "77" ||
		m.MsgID != "ID47" || m.SD["ex@1.a"] != `x"y` || m.SD["ex@1.b"] != "z]" || m.SD["other.k"] != "v" || m.Text != "the message" || m.Facility != 20 || m.Severity != 5 {
		t.Fatalf("5424: %+v", m)
	}
	e = m.toEntry(src, now, true)
	if e.Fields["sd.ex@1.a"] != `x"y` || e.Fields["msgid"] != "ID47" || e.Fields["truncated"] != "1" || !e.Time.Equal(m.Time) {
		t.Fatalf("5424 entry: %v", e.Fields)
	}
	// nil values
	m = parseSyslog([]byte("<14>1 - - - - - - only text"), now)
	if m.Text != "only text" || m.App != "" || m.Hostname != "" {
		t.Fatalf("5424 nil: %+v", m)
	}
	// RFC 3339 in a 3164 frame (rsyslog's forward format with high-precision time)
	m = parseSyslog([]byte("<14>2026-12-28T10:00:01.5Z host prog: msg"), now)
	if !m.Zoned || m.App != "prog" || m.Text != "msg" || m.Hostname != "host" {
		t.Fatalf("3164 with RFC 3339: %+v", m)
	}
	// no PRI: kept as text
	m = parseSyslog([]byte("plain text"), now)
	if !m.Raw || m.Text != "plain text" || m.Severity != 5 {
		t.Fatalf("raw: %+v", m)
	}
	// invalid UTF-8 is made valid
	m = parseSyslog([]byte("<14>Dec 28 10:00:00 h p: \xff\xfe ok"), now)
	if !strings.HasSuffix(m.Text, " ok") || !strings.Contains(m.Text, "\uFFFD") {
		t.Fatalf("utf-8: %q", m.Text)
	}
}

// recvRig runs a receiver on a loopback port that accepts 127.0.0.1 as ePDG node A.
type recvRig struct {
	r    *receiver
	reg  *registry
	addr string
	mu   sync.Mutex
	got  []*Entry
}

func newRecvRig(t *testing.T, allow bool) *recvRig {
	t.Helper()
	rig := &recvRig{reg: newRegistry(time.Now)}
	src := Source{ID: "epdg-a", Product: ProductEPDG, Node: "a", Hostname: "EPDG-00101-A", Method: MethodSyslog}
	rig.reg.setNodes([]Source{src})
	rig.r = &receiver{log: slog.New(slog.NewTextHandler(io.Discard, nil)), reg: rig.reg, now: time.Now,
		lookup: func(a netip.Addr) (Source, bool) {
			return src, allow && a == netip.MustParseAddr("127.0.0.1")
		},
		out: func(_ Source, es []*Entry) {
			rig.mu.Lock()
			rig.got = append(rig.got, es...)
			rig.mu.Unlock()
		}}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	rig.addr = ln.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = rig.r.serve(ctx, ln); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return rig
}

func (rig *recvRig) count() int {
	rig.mu.Lock()
	defer rig.mu.Unlock()
	return len(rig.got)
}

func waitFor(t *testing.T, what string, f func() bool) {
	t.Helper()
	// generous: the race detector slows the pure-Go SQLite a lot
	deadline := time.Now().Add(60 * time.Second)
	for !f() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestReceiver(t *testing.T) {
	rig := newRecvRig(t, true)
	c, err := net.Dial("tcp", rig.addr)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the connection", func() bool { s, _ := rig.reg.one("epdg-a"); return s.Connected })
	msg := "<13>1 2026-12-28T10:00:00Z EPDG-00101-A charon 1 - - octet"
	_, _ = io.WriteString(c, "<30>Dec 28 10:00:00 EPDG-00101-A charon[1]: lf one\n"+itoa(len(msg))+" "+msg)
	// no LF after the octet-counted one: the ticker flushes it anyway
	waitFor(t, "two entries", func() bool { return rig.count() == 2 })
	rig.mu.Lock()
	if rig.got[0].Message != "lf one" || rig.got[1].Message != "octet" || rig.got[1].Product != ProductEPDG || rig.got[1].Node != "a" {
		t.Fatalf("entries: %+v %+v", rig.got[0], rig.got[1])
	}
	rig.mu.Unlock()
	if s, _ := rig.reg.one("epdg-a"); s.State != StateReceiving {
		t.Fatalf("state %s", s.State)
	}
	// unreadable framing closes the connection and is counted
	_, _ = io.WriteString(c, "12x junk")
	waitFor(t, "the rejection", func() bool { s, _ := rig.reg.one("epdg-a"); return s.Rejected == 1 && !s.Connected })
	c.Close()
}

func TestReceiverRefusesUnknownSenders(t *testing.T) {
	rig := newRecvRig(t, false)
	c, err := net.Dial("tcp", rig.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, _ = io.WriteString(c, "<13>Dec 28 10:00:00 h app: should not arrive\n")
	waitFor(t, "the refusal", func() bool { return rig.r.Refused() == 1 })
	// the connection is closed by the receiver
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatal("connection stays open")
	}
	if rig.count() != 0 {
		t.Fatal("entries from an unknown sender")
	}
}

func TestReceiverConnectionLimit(t *testing.T) {
	rig := newRecvRig(t, true)
	var conns []net.Conn
	for range maxConnsPerNode + 1 {
		c, err := net.Dial("tcp", rig.addr)
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
	}
	defer func() {
		for _, c := range conns {
			c.Close()
		}
	}()
	waitFor(t, "the extra connection's rejection", func() bool { s, _ := rig.reg.one("epdg-a"); return s.Rejected == 1 })
}

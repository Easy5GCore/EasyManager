package centrallog

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// maxFrame is the largest syslog message the receiver takes; longer ones
// are cut (and marked truncated).
const maxFrame = 64 << 10

var errFrame = errors.New("not a syslog frame")

// readFrame reads one message from a syslog stream. Both framings are
// accepted on the same connection, message by message: octet counting
// ("LEN SP MSG", RFC 6587 3.4.1 and RFC 5425) when the frame starts with a
// digit, else a line ending in LF (RFC 6587 3.4.2, rsyslog's default). A
// message over max is cut: truncated is set and the rest is skipped.
func readFrame(br *bufio.Reader, max int) (msg []byte, truncated bool, err error) {
	// leading blank lines and NULs between frames are ignored
	for {
		c, err := br.ReadByte()
		if err != nil {
			return nil, false, err
		}
		if c == '\n' || c == '\r' || c == 0 {
			continue
		}
		if err := br.UnreadByte(); err != nil {
			return nil, false, err
		}
		break
	}
	first, err := br.Peek(1)
	if err != nil {
		return nil, false, err
	}
	if first[0] >= '1' && first[0] <= '9' {
		n := 0
		for i := 0; ; i++ {
			c, err := br.ReadByte()
			if err != nil {
				return nil, false, err
			}
			if c == ' ' {
				break
			}
			if c < '0' || c > '9' || i >= 9 {
				return nil, false, errFrame
			}
			n = n*10 + int(c-'0')
		}
		if n <= 0 {
			return nil, false, errFrame
		}
		keep := min(n, max)
		msg = make([]byte, keep)
		if _, err := io.ReadFull(br, msg); err != nil {
			return nil, false, err
		}
		if n > keep {
			if _, err := br.Discard(n - keep); err != nil {
				return nil, true, err
			}
			truncated = true
		}
		return msg, truncated, nil
	}
	for {
		chunk, err := br.ReadSlice('\n')
		if len(msg)+len(chunk) <= max {
			msg = append(msg, chunk...)
		} else if len(msg) < max {
			msg = append(msg, chunk[:max-len(msg)]...)
			truncated = true
		} else {
			truncated = true
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil && len(msg) == 0 {
			return nil, false, err
		}
		break
	}
	return bytes.TrimRight(msg, "\r\n"), truncated, nil
}

// syslogMsg is a parsed syslog message.
type syslogMsg struct {
	Facility int
	Severity int
	// Time is the message's own time; Zoned is false for an RFC 3164 time
	// (no year, no zone).
	Time     time.Time
	Zoned    bool
	Hostname string
	App      string
	PID      string
	MsgID    string
	SD       map[string]string
	Text     string
	// Raw: no PRI, the whole frame is the text.
	Raw bool
}

// parseSyslog reads an RFC 5424 or RFC 3164 message. Anything else is kept
// as plain text (user.notice).
func parseSyslog(b []byte, now time.Time) syslogMsg {
	s := strings.ToValidUTF8(string(b), "\uFFFD")
	m := syslogMsg{Facility: 1, Severity: 5, Time: now}
	if len(s) < 3 || s[0] != '<' {
		m.Text, m.Raw = s, true
		return m
	}
	end := strings.IndexByte(s, '>')
	if end < 2 || end > 4 {
		m.Text, m.Raw = s, true
		return m
	}
	pri, err := strconv.Atoi(s[1:end])
	if err != nil || pri < 0 || pri > 191 {
		m.Text, m.Raw = s, true
		return m
	}
	m.Facility, m.Severity = pri/8, pri%8
	rest := s[end+1:]
	if strings.HasPrefix(rest, "1 ") {
		parse5424(&m, rest[2:], now)
		return m
	}
	parse3164(&m, rest, now)
	return m
}

func nextField(s string) (field, rest string) {
	i := strings.IndexByte(s, ' ')
	if i < 0 {
		return s, ""
	}
	return s[:i], s[i+1:]
}

func nilDash(s string) string {
	if s == "-" {
		return ""
	}
	return s
}

func parse5424(m *syslogMsg, s string, now time.Time) {
	var ts string
	ts, s = nextField(s)
	if t, err := time.Parse(time.RFC3339Nano, ts); err == nil {
		m.Time, m.Zoned = t.UTC(), true
	}
	var host, app, pid, msgid string
	host, s = nextField(s)
	app, s = nextField(s)
	pid, s = nextField(s)
	msgid, s = nextField(s)
	m.Hostname, m.App, m.PID, m.MsgID = nilDash(host), nilDash(app), nilDash(pid), nilDash(msgid)
	if strings.HasPrefix(s, "-") {
		s = strings.TrimPrefix(strings.TrimPrefix(s, "-"), " ")
	} else if strings.HasPrefix(s, "[") {
		s = parseSD(m, s)
	}
	m.Text = strings.TrimPrefix(s, "\uFEFF")
}

// parseSD reads the structured data elements into m.SD (as id.name keys)
// and returns what follows them.
func parseSD(m *syslogMsg, s string) string {
	m.SD = map[string]string{}
	for strings.HasPrefix(s, "[") {
		i := 1
		idEnd := strings.IndexAny(s[i:], " ]")
		if idEnd < 0 {
			return s
		}
		id := s[i : i+idEnd]
		i += idEnd
		for i < len(s) && s[i] == ' ' {
			i++
			eq := strings.IndexByte(s[i:], '=')
			if eq < 0 || i+eq+1 >= len(s) || s[i+eq+1] != '"' {
				return s[i:]
			}
			name := s[i : i+eq]
			i += eq + 2
			var v strings.Builder
			for i < len(s) && s[i] != '"' {
				if s[i] == '\\' && i+1 < len(s) && strings.IndexByte(`"\]`, s[i+1]) >= 0 {
					i++
				}
				v.WriteByte(s[i])
				i++
			}
			i++ // the closing quote
			if len(m.SD) < 32 {
				m.SD[id+"."+name] = v.String()
			}
		}
		if i >= len(s) || s[i] != ']' {
			return s[min(i, len(s)):]
		}
		s = s[i+1:]
	}
	return strings.TrimPrefix(s, " ")
}

// parse3164 reads "TIMESTAMP HOSTNAME TAG: MSG". The timestamp is the BSD
// one ("Jan  2 15:04:05", no year or zone) or, as rsyslog's forward format
// writes it, RFC 3339.
func parse3164(m *syslogMsg, s string, now time.Time) {
	switch {
	case len(s) >= 16 && s[3] == ' ' && s[15] == ' ':
		if t, err := time.Parse(time.Stamp, s[:15]); err == nil {
			t = time.Date(now.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.UTC)
			if t.Sub(now) > 24*time.Hour {
				t = t.AddDate(-1, 0, 0)
			}
			m.Time = t
			s = s[16:]
		}
	default:
		ts, rest := nextField(s)
		if t, err := time.Parse(time.RFC3339Nano, ts); err == nil {
			m.Time, m.Zoned = t.UTC(), true
			s = rest
		}
	}
	// HOSTNAME, unless what follows is already the tag (some senders leave it out)
	if host, rest := nextField(s); host != "" && !strings.HasSuffix(host, ":") && !strings.Contains(host, "[") {
		m.Hostname, s = host, rest
	}
	// TAG[PID]: (at most 48 characters of tag)
	tagEnd := strings.IndexAny(s, "[: ")
	if tagEnd > 0 && tagEnd <= 48 {
		m.App = s[:tagEnd]
		r := s[tagEnd:]
		if strings.HasPrefix(r, "[") {
			if j := strings.IndexByte(r, ']'); j > 0 {
				m.PID = r[1:j]
				r = r[j+1:]
			}
		}
		if strings.HasPrefix(r, ":") {
			s = strings.TrimPrefix(r[1:], " ")
		} else if m.PID != "" {
			s = strings.TrimPrefix(r, " ")
		} else {
			m.App = "" // a message without a tag
		}
	}
	m.Text = s
}

var facilityNames = [24]string{"kern", "user", "mail", "daemon", "auth", "syslog", "lpr", "news", "uucp", "cron",
	"authpriv", "ftp", "ntp", "audit", "alert", "clock", "local0", "local1", "local2", "local3", "local4",
	"local5", "local6", "local7"}

// FacilityName returns the syslog name of a facility number.
func FacilityName(f int) string {
	if f < 0 || f > 23 {
		return "daemon"
	}
	return facilityNames[f]
}

// clockSkewOK is how far an RFC 3164 time (no zone) may be from the
// receive time and still be taken as UTC; beyond it the sender's zone is
// not UTC and the receive time is used (the original stays in the fields).
const clockSkewOK = 5 * time.Minute

// toEntry turns a received message into an entry of src.
func (m syslogMsg) toEntry(src Source, received time.Time, truncated bool) *Entry {
	e := &Entry{Received: received, Product: src.Product, Node: src.Node, Host: src.Hostname,
		Priority: m.Severity, Message: m.Text, Fields: map[string]string{"facility": FacilityName(m.Facility)}}
	e.Time = m.Time
	if !m.Zoned {
		if d := m.Time.Sub(received); d > clockSkewOK || d < -clockSkewOK {
			e.Fields["sent"] = m.Time.Format("Jan _2 15:04:05")
			e.Time = received
		}
	}
	if e.Host == "" {
		e.Host = m.Hostname
	} else if m.Hostname != "" && !strings.EqualFold(m.Hostname, src.Hostname) {
		e.Fields["hostname"] = m.Hostname
	}
	app := m.App
	if app == "" {
		app = "syslog"
	}
	e.Unit = trunc(app, 64)
	e.Function = e.Unit
	if m.Facility == 0 && (app == "kernel" || app == "syslog") {
		e.Unit, e.Function = "kernel", "kernel"
	}
	if m.App != "" {
		e.Fields["ident"] = trunc(m.App, 64)
	}
	if m.PID != "" {
		e.Fields["pid"] = trunc(m.PID, 32)
	}
	if m.MsgID != "" {
		e.Fields["msgid"] = trunc(m.MsgID, 64)
	}
	for k, v := range m.SD {
		e.Fields["sd."+trunc(k, 64)] = trunc(v, 512)
	}
	if truncated {
		e.Fields["truncated"] = "1"
	}
	return e
}

// trunc cuts s to at most n bytes on a character boundary.
func trunc(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

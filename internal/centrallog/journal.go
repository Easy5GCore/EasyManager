package centrallog

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// JournalCommand starts journalctl with args and returns its output and a
// wait function (a test replaces it).
type JournalCommand func(ctx context.Context, args ...string) (io.ReadCloser, func() error, error)

// execJournal runs the host's journalctl (the API's user is in the
// systemd-journal group, so it reads the whole journal).
func execJournal(ctx context.Context, args ...string) (io.ReadCloser, func() error, error) {
	cmd := exec.CommandContext(ctx, "journalctl", args...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	return out, cmd.Wait, nil
}

type journalRecord struct {
	Realtime  string          `json:"__REALTIME_TIMESTAMP"`
	Cursor    string          `json:"__CURSOR"`
	Priority  string          `json:"PRIORITY"`
	Facility  string          `json:"SYSLOG_FACILITY"`
	Ident     string          `json:"SYSLOG_IDENTIFIER"`
	Comm      string          `json:"_COMM"`
	PID       string          `json:"_PID"`
	Unit      string          `json:"_SYSTEMD_UNIT"`
	UnitField string          `json:"UNIT"`
	Transport string          `json:"_TRANSPORT"`
	Message   json.RawMessage `json:"MESSAGE"`
}

// journalFunctions name EasyManager's own units' functions; anything else
// is "system".
var journalFunctions = map[string]string{
	"easymanager-api": "easymanager", "easymanager-ha": "easymanager", "easymanager-upgrade": "easymanager",
	"easymanager-network": "easymanager", "easymanager-ha-request": "easymanager", "easymanager-hostjob-guard": "easymanager",
	"mariadb": "database", "frr": "routing", "chrony": "time", "ssh": "ssh", "sshd": "ssh",
	"systemd-networkd": "network", "systemd-resolved": "network", "easycore-firewall": "firewall", "rsyslog": "syslog",
}

// decodeMessage reads MESSAGE: a string, or an array of bytes when it is
// not valid UTF-8.
func decodeMessage(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var b []byte
	var nums []int
	if json.Unmarshal(raw, &nums) == nil {
		b = make([]byte, 0, len(nums))
		for _, n := range nums {
			b = append(b, byte(n))
		}
		return strings.ToValidUTF8(string(b), "\uFFFD")
	}
	return ""
}

var (
	logfmtLevelRe = regexp.MustCompile(`(?:^|\s)level="?([A-Za-z]+)`)
	levelPrio     = map[string]int{"TRACE": 7, "DEBUG": 7, "INFO": 6, "NOTICE": 5, "WARN": 4, "WARNING": 4, "ERROR": 3, "ERR": 3, "CRIT": 2, "CRITICAL": 2, "FATAL": 2}
)

// levelOf reads the level of a slog line (text or JSON): EasyManager's own
// services log to stderr, which the journal records as info whatever the line says.
func levelOf(msg string) (int, bool) {
	word := ""
	if strings.HasPrefix(msg, "{") {
		var j struct {
			Level string `json:"level"`
		}
		_ = json.Unmarshal([]byte(msg), &j)
		word = j.Level
	} else if m := logfmtLevelRe.FindStringSubmatch(msg); m != nil {
		word = m[1]
	}
	if i := strings.IndexAny(word, "+-"); i > 0 {
		word = word[:i]
	}
	p, ok := levelPrio[strings.ToUpper(word)]
	return p, ok
}

// journalEntry turns a journal record into an entry.
func journalEntry(j *journalRecord, host, node string, received time.Time) *Entry {
	e := &Entry{Received: received, Product: ProductEasyManager, Node: node, Host: host, Priority: 6, Fields: map[string]string{}}
	us, _ := strconv.ParseInt(j.Realtime, 10, 64)
	e.Time = time.UnixMicro(us).UTC()
	if p, err := strconv.Atoi(j.Priority); err == nil && p >= 0 && p <= 7 {
		e.Priority = p
	}
	e.Message = decodeMessage(j.Message)
	unit := j.Unit
	if j.UnitField != "" && (unit == "" || unit == "init.scope") {
		unit = j.UnitField
	}
	unit = strings.TrimSuffix(unit, ".service")
	ident := j.Ident
	if ident == "" {
		ident = j.Comm
	}
	switch {
	case j.Transport == "kernel":
		e.Unit, e.Function = "kernel", "kernel"
		ident = "kernel"
	case unit != "":
		e.Unit = unit
	default:
		e.Unit = ident
	}
	if e.Function == "" {
		e.Function = journalFunctions[e.Unit]
		if e.Function == "" {
			e.Function = "system"
		}
	}
	if (j.Transport == "stdout" || j.Transport == "stderr") && e.Function == "easymanager" {
		if p, ok := levelOf(e.Message); ok {
			e.Priority = p
		}
	}
	if ident != "" {
		e.Fields["ident"] = ident
	}
	if j.PID != "" {
		e.Fields["pid"] = j.PID
	}
	if f, err := strconv.Atoi(j.Facility); err == nil {
		e.Fields["facility"] = FacilityName(f)
	}
	return e
}

// journalFollower follows EasyManager's own journal (the whole host
// journal: every unit, the kernel) into the store.
type journalFollower struct {
	log *slog.Logger
	// id is the source the follower's status shows under (easymanager, or easymanager-a on a pair).
	id   string
	cmd  JournalCommand
	reg  *registry
	now  func() time.Time
	self func() (host, node string)
	// out stores a batch with the cursor of its last record.
	out func(entries []*Entry, cursor string)
	// cursor is where to resume (set from the store; then the last record read).
	mu     sync.Mutex
	cursor string
}

const journalSource = ProductEasyManager

func (f *journalFollower) run(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := f.follow(ctx)
		if ctx.Err() != nil {
			return
		}
		msg := "the journal follower stopped"
		if err != nil {
			msg += ": " + err.Error()
		}
		f.reg.failed(f.id, msg, f.now())
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

func (f *journalFollower) follow(ctx context.Context) error {
	f.mu.Lock()
	cursor := f.cursor
	f.mu.Unlock()
	args := []string{"-f", "-o", "json", "--no-pager", "-q",
		"--output-fields=MESSAGE,PRIORITY,SYSLOG_FACILITY,SYSLOG_IDENTIFIER,_COMM,_PID,_SYSTEMD_UNIT,UNIT,_TRANSPORT"}
	if cursor != "" {
		args = append(args, "--after-cursor="+cursor)
	} else {
		args = append(args, "-n", "500")
	}
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	out, wait, err := f.cmd(cctx, args...)
	if err != nil {
		return err
	}
	f.reg.conn(f.id, 1, f.now())
	defer f.reg.conn(f.id, -1, f.now())
	f.reg.clearError(f.id)

	var mu, outMu sync.Mutex // outMu keeps the batches in order
	var batch []*Entry
	last := ""
	flush := func() {
		outMu.Lock()
		defer outMu.Unlock()
		mu.Lock()
		b, c := batch, last
		batch = nil
		mu.Unlock()
		if len(b) > 0 {
			f.out(b, c)
		}
	}
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(recvFlush * 2)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				flush()
			}
		}
	}()
	host, node := f.self()
	br := bufio.NewReaderSize(out, 256<<10)
	n := 0
	for {
		line, rerr := readLine(br, 4<<20)
		if len(line) > 0 {
			var j journalRecord
			if json.Unmarshal(line, &j) == nil && j.Cursor != "" {
				e := journalEntry(&j, host, node, f.now())
				mu.Lock()
				batch = append(batch, e)
				last = j.Cursor
				full := len(batch) >= recvBatch
				mu.Unlock()
				f.mu.Lock()
				f.cursor = j.Cursor
				f.mu.Unlock()
				if full {
					flush()
				}
				if n++; n%1000 == 0 {
					host, node = f.self()
				}
			}
		}
		if rerr != nil {
			break
		}
	}
	close(done)
	flush()
	_ = out.Close()
	werr := wait()
	if cursor != "" && n == 0 && werr != nil {
		// the saved position is gone (the journal was vacuumed or rotated away): start again from the newest
		f.mu.Lock()
		if f.cursor == cursor {
			f.cursor = ""
		}
		f.mu.Unlock()
	}
	return werr
}

// readLine reads one line; longer lines are cut at max and the rest is skipped.
func readLine(br *bufio.Reader, max int) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := br.ReadSlice('\n')
		if len(buf)+len(chunk) <= max {
			buf = append(buf, chunk...)
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		return buf, err
	}
}

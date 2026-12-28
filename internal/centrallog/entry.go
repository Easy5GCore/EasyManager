// Package centrallog is EasyManager's central log: every node of the cluster
// it owns, and EasyManager itself, in one store, searchable, followed live
// and shipped on to the operator's syslog servers.
//
// How each kind of node gets here:
//   - the packet core, EasyIMS and EasyDNS (both nodes of each pair, the
//     standby too): EasyManager reads the node's own central log over its API
//     with its owner token (GET /api/v1/logs?fn=system&after=<cursor>) every
//     second, so nothing on the node needs setting up and nothing is lost
//     while EasyManager is down (the node's journal is the buffer);
//   - the ePDG nodes: their rsyslog forwards everything to EasyManager's
//     syslog receiver (TCP 5514); EasyManager keeps an "easymanager"
//     destination in each node's log shipping through the node's API;
//   - EasyManager itself: its own journal, followed directly.
//
// The store is a SQLite database of its own (not EasyManager's database, not
// in the cluster backup), pruned by size and age.
package centrallog

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Products a log entry comes from.
const (
	ProductCore        = "core"
	ProductIMS         = "ims"
	ProductDNS         = "dns"
	ProductEPDG        = "epdg"
	ProductEasyManager = "easymanager"
)

// Products lists the product ids, in the order the UI shows them.
var Products = []string{ProductCore, ProductIMS, ProductDNS, ProductEPDG, ProductEasyManager}

// Entry is one log line of the central log.
type Entry struct {
	// ID is the entry's cursor: ids grow in the order entries arrive.
	ID       string    `json:"id" doc:"The entry's cursor (pass it as before or after): ids grow in the order entries arrive"`
	Time     time.Time `json:"time" doc:"When the source logged it (its own timestamp)"`
	Received time.Time `json:"received" doc:"When EasyManager received it"`
	Product  string    `json:"product" enum:"core,ims,dns,epdg,easymanager" doc:"core (EasyOpen5GS), ims (EasyIMS), dns (EasyDNS), epdg (the ePDG) or easymanager"`
	Node     string    `json:"node" enum:",a,b" doc:"The node of the pair (a or b); empty for a node that is not part of a pair"`
	Host     string    `json:"host" doc:"The node's host name"`
	Function string    `json:"function" doc:"The function (component) the source files it under, for example pcscf, amf, routing or system (everything no other function names)"`
	Unit     string    `json:"unit" doc:"The systemd unit (without .service), or the program name when the source names no unit"`
	Priority int       `json:"priority" minimum:"0" maximum:"7" doc:"Syslog severity: 0 emerg, 1 alert, 2 crit, 3 err, 4 warning, 5 notice, 6 info, 7 debug"`
	Message  string    `json:"message"`
	// Fields are the extra fields the source gave (ident, pid, facility...).
	Fields map[string]string `json:"fields,omitempty" required:"false" doc:"Extra fields the source gave: ident (program name), pid, facility, kernel"`

	id int64
}

// Seq is the entry's numeric id (0 before it is stored).
func (e *Entry) Seq() int64 { return e.id }

var severities = [8]string{"emerg", "alert", "crit", "err", "warning", "notice", "info", "debug"}

// SeverityName returns the syslog name of a priority.
func SeverityName(p int) string {
	if p < 0 || p > 7 {
		return "info"
	}
	return severities[p]
}

// Filter selects entries: the query, the export, the live stream and the
// shipping destinations use it.
type Filter struct {
	Products  []string
	Nodes     []string
	Hosts     []string
	Units     []string
	Functions []string
	// MaxPriority keeps entries with priority <= MaxPriority (0 emerg … 7 debug).
	MaxPriority int
	Since       time.Time
	Until       time.Time
	// Text is matched literally and case-insensitively, or as an RE2
	// expression when Regex is set.
	Text  string
	Regex bool
	// Quick filters.
	CallID     string
	Subscriber string // IMSI, MSISDN or IMPU
	IP         string
}

// Limits on filter values.
const (
	maxTextLen   = 512
	maxListItems = 64
)

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ParseTime reads a filter time: RFC 3339, or a duration back from now
// ("90s", "15m", "1h", "7d").
func ParseTime(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC(), nil
	}
	if strings.HasSuffix(s, "d") {
		if n, err := strconv.Atoi(strings.TrimSuffix(s, "d")); err == nil && n >= 0 && n <= 3660 {
			return now.Add(-time.Duration(n) * 24 * time.Hour).UTC(), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil && d >= 0 {
		return now.Add(-d).UTC(), nil
	}
	return time.Time{}, errors.New("use RFC 3339 (2006-01-02T15:04:05Z) or a time back from now (15m, 1h, 7d)")
}

// ParseFilter reads a filter from query parameters: product, node, host,
// unit and fn (comma-separated), prio (0-7), since and until (RFC 3339 or
// 15m, 1h, 7d back from now), q, re=1, callid, sub and ip.
func ParseFilter(v url.Values, now time.Time) (Filter, error) {
	f := Filter{
		Products:    splitList(v.Get("product")),
		Nodes:       splitList(v.Get("node")),
		Hosts:       splitList(v.Get("host")),
		Units:       splitList(v.Get("unit")),
		Functions:   splitList(v.Get("fn")),
		MaxPriority: 7,
		Text:        v.Get("q"),
		Regex:       v.Get("re") == "1" || v.Get("re") == "true",
		CallID:      strings.TrimSpace(v.Get("callid")),
		Subscriber:  strings.TrimSpace(v.Get("sub")),
		IP:          strings.TrimSpace(v.Get("ip")),
	}
	if p := v.Get("prio"); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil {
			return f, errors.New("prio must be 0-7")
		}
		f.MaxPriority = n
	}
	for key, t := range map[string]*time.Time{"since": &f.Since, "until": &f.Until} {
		ts, err := ParseTime(v.Get(key), now)
		if err != nil {
			return f, fmt.Errorf("%s: %w", key, err)
		}
		*t = ts
	}
	return f, f.Validate()
}

// Values encodes the filter as query parameters (the inverse of ParseFilter;
// times in RFC 3339).
func (f Filter) Values() url.Values {
	v := url.Values{}
	set := func(k, s string) {
		if s != "" {
			v.Set(k, s)
		}
	}
	set("product", strings.Join(f.Products, ","))
	set("node", strings.Join(f.Nodes, ","))
	set("host", strings.Join(f.Hosts, ","))
	set("unit", strings.Join(f.Units, ","))
	set("fn", strings.Join(f.Functions, ","))
	if f.MaxPriority != 7 {
		v.Set("prio", strconv.Itoa(f.MaxPriority))
	}
	if !f.Since.IsZero() {
		v.Set("since", f.Since.UTC().Format(time.RFC3339Nano))
	}
	if !f.Until.IsZero() {
		v.Set("until", f.Until.UTC().Format(time.RFC3339Nano))
	}
	set("q", f.Text)
	if f.Regex && f.Text != "" {
		v.Set("re", "1")
	}
	set("callid", f.CallID)
	set("sub", f.Subscriber)
	set("ip", f.IP)
	return v
}

// Validate checks the filter's values and patterns.
func (f Filter) Validate() error {
	if f.MaxPriority < 0 || f.MaxPriority > 7 {
		return errors.New("prio must be 0-7")
	}
	for _, l := range [][]string{f.Products, f.Nodes, f.Hosts, f.Units, f.Functions} {
		if len(l) > maxListItems {
			return fmt.Errorf("at most %d values in a list", maxListItems)
		}
		for _, s := range l {
			if len(s) > 255 {
				return errors.New("a list value is longer than 255 characters")
			}
		}
	}
	for _, p := range f.Products {
		if !slices.Contains(Products, p) {
			return fmt.Errorf("product %q: use core, ims, dns, epdg or easymanager", p)
		}
	}
	for _, n := range f.Nodes {
		if n != "a" && n != "b" {
			return fmt.Errorf("node %q: use a or b", n)
		}
	}
	for _, s := range []string{f.Text, f.CallID, f.Subscriber, f.IP} {
		if len(s) > maxTextLen {
			return fmt.Errorf("filter text longer than %d characters", maxTextLen)
		}
	}
	if !f.Since.IsZero() && !f.Until.IsZero() && !f.Until.After(f.Since) {
		return errors.New("until must be after since")
	}
	_, err := f.Patterns()
	return err
}

// Patterns returns the RE2 patterns an entry's message must all match.
func (f Filter) Patterns() ([]string, error) {
	var out []string
	if f.Text != "" {
		if f.Regex {
			if _, err := regexp.Compile(f.Text); err != nil {
				return nil, fmt.Errorf("regular expression: %w", err)
			}
			out = append(out, f.Text)
		} else {
			out = append(out, "(?i)"+regexp.QuoteMeta(f.Text))
		}
	}
	if f.CallID != "" {
		out = append(out, regexp.QuoteMeta(f.CallID))
	}
	if f.Subscriber != "" {
		p, err := subscriberPattern(f.Subscriber)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if f.IP != "" {
		p, err := ipPattern(f.IP)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// literals are the plain substrings every matching message holds (the text
// index narrows the rows with them before the patterns are checked).
func (f Filter) literals() []string {
	var out []string
	if f.Text != "" && !f.Regex {
		out = append(out, f.Text)
	}
	if f.CallID != "" {
		out = append(out, f.CallID)
	}
	if f.Subscriber != "" {
		s := strings.ToLower(f.Subscriber)
		for _, scheme := range []string{"sip:", "sips:", "tel:"} {
			s = strings.TrimPrefix(s, scheme)
		}
		out = append(out, strings.TrimPrefix(s, "+"))
	}
	if f.IP != "" {
		if a, err := netip.ParseAddr(strings.Trim(f.IP, "[]")); err == nil && (a.Is4() || a.Is4In6()) {
			out = append(out, a.Unmap().String())
		}
	}
	return out
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// subscriberPattern matches an IMSI or MSISDN as a whole number (also
// inside an IMPI/IMPU such as sip:001010000000001@… or tel:+15551234),
// or an IMPU's user part.
func subscriberPattern(s string) (string, error) {
	if strings.IndexFunc(s, unicode.IsSpace) >= 0 {
		return "", errors.New("subscriber: no spaces")
	}
	lower := strings.ToLower(s)
	for _, scheme := range []string{"sip:", "sips:", "tel:"} {
		lower = strings.TrimPrefix(lower, scheme)
	}
	digits := strings.TrimPrefix(lower, "+")
	if allDigits(digits) {
		return `(^|[^0-9])` + digits + `($|[^0-9])`, nil
	}
	return "(?i)" + regexp.QuoteMeta(lower), nil
}

// ipPattern matches an address as a whole, in its usual and (for IPv6)
// fully expanded form, the latter being how the kernel logs it.
func ipPattern(s string) (string, error) {
	a, err := netip.ParseAddr(strings.Trim(s, "[]"))
	if err != nil {
		return "", fmt.Errorf("ip: %q is not an IP address", s)
	}
	if a.Is4() || a.Is4In6() {
		return `(^|[^0-9.])` + regexp.QuoteMeta(a.Unmap().String()) + `($|[^0-9])`, nil
	}
	forms := []string{regexp.QuoteMeta(a.String())}
	if x := a.StringExpanded(); x != a.String() {
		forms = append(forms, regexp.QuoteMeta(x))
	}
	return `(?i)(^|[^0-9a-f:])(` + strings.Join(forms, "|") + `)($|[^0-9a-f:])`, nil
}

// Matcher is a compiled filter.
type Matcher struct {
	f        Filter
	patterns []*regexp.Regexp
}

// Compile compiles the filter (it must be valid).
func (f Filter) Compile() (*Matcher, error) {
	if err := f.Validate(); err != nil {
		return nil, err
	}
	pats, _ := f.Patterns()
	m := &Matcher{f: f}
	for _, p := range pats {
		re, err := regexp.Compile(p)
		if err != nil {
			return nil, err
		}
		m.patterns = append(m.patterns, re)
	}
	return m, nil
}

func inList(l []string, s string) bool { return len(l) == 0 || slices.Contains(l, s) }

// Match reports whether an entry passes the filter.
func (m *Matcher) Match(e *Entry) bool {
	f := &m.f
	if e.Priority > f.MaxPriority || !inList(f.Products, e.Product) || !inList(f.Nodes, e.Node) ||
		!inList(f.Hosts, e.Host) || !inList(f.Units, e.Unit) || !inList(f.Functions, e.Function) {
		return false
	}
	if !f.Since.IsZero() && e.Time.Before(f.Since) {
		return false
	}
	if !f.Until.IsZero() && !e.Time.Before(f.Until) {
		return false
	}
	return m.MatchText(e.Message)
}

// MatchText reports whether a message passes the text filters.
func (m *Matcher) MatchText(msg string) bool {
	for _, re := range m.patterns {
		if !re.MatchString(msg) {
			return false
		}
	}
	return true
}

// HasText says whether the filter has text patterns.
func (m *Matcher) HasText() bool { return len(m.patterns) > 0 }

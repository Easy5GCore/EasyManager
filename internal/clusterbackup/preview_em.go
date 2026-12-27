package clusterbackup

// The mock restore of EasyManager's own database part. The part is the gzip SQL dump DumpSQL writes (CREATE TABLE and
// INSERT ... VALUES lines). It is read as text: nothing is loaded into a database (test restores are not allowed). The
// current side is a fresh dump made the same way (DumpDB), read by the same code, so equal data renders as equal text.

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"
)

// masker turns a secret into «secret 1a2b3c4d»: the start of an HMAC-SHA256 under a key made for the preview and held
// only in memory, so a changed secret shows as changed and nothing about the value leaves.
type masker struct{ key []byte }

func (m *masker) mask(v string) string {
	if v == "" {
		return ""
	}
	h := hmac.New(sha256.New, m.key)
	h.Write([]byte(v))
	return "«secret " + hex.EncodeToString(h.Sum(nil))[:8] + "»"
}

// dbTable is one table of a dump: its columns and rows (a NULL is nil).
type dbTable struct {
	cols []string
	rows [][]*string
}

type dbDump map[string]*dbTable

// rec is a row by column name; a NULL is an empty string.
type rec map[string]string

func (t *dbTable) recs() []rec {
	if t == nil {
		return nil
	}
	out := make([]rec, 0, len(t.rows))
	for _, r := range t.rows {
		m := rec{}
		for i, c := range t.cols {
			if i < len(r) && r[i] != nil {
				m[c] = *r[i]
			}
		}
		out = append(out, m)
	}
	return out
}

// emTables are the tables the preview reads (the history tables and the audit log are not configuration).
var emTables = map[string]bool{"users": true, "roles": true, "role_permissions": true, "user_roles": true, "api_tokens": true,
	"app_settings": true, "clusters": true, "site": true, "pairs": true, "nodes": true, "ownerships": true, "log_destinations": true,
	"secrets": true, "pin_book": true, "learned_nodes": true, "preseeds": true, "passkeys": true}

// parseDump reads a (possibly gzip) SQL dump and keeps the wanted tables.
func parseDump(r io.Reader, want map[string]bool) (dbDump, error) {
	br := bufio.NewReaderSize(r, 1<<20)
	if b, err := br.Peek(2); err == nil && b[0] == 0x1f && b[1] == 0x8b {
		gz, err := gzip.NewReader(br)
		if err != nil {
			return nil, fmt.Errorf("the database dump is damaged: %w", err)
		}
		defer gz.Close()
		br = bufio.NewReaderSize(gz, 1<<20)
	}
	out := dbDump{}
	var cur *dbTable
	inCreate := false
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			l := bytes.TrimRight(line, "\r\n")
			switch {
			case bytes.HasPrefix(l, []byte("CREATE TABLE ")):
				name := tableName(l[len("CREATE TABLE "):])
				inCreate = true
				cur = nil
				if want[name] {
					cur = &dbTable{}
					out[name] = cur
				}
			case inCreate:
				t := bytes.TrimSpace(l)
				if len(t) > 0 && t[0] == '`' {
					if end := bytes.IndexByte(t[1:], '`'); end >= 0 && cur != nil {
						cur.cols = append(cur.cols, string(t[1:1+end]))
					}
				} else if len(t) > 0 && t[0] == ')' {
					inCreate = false
				}
			case bytes.HasPrefix(l, []byte("INSERT INTO ")):
				name := tableName(l[len("INSERT INTO "):])
				if !want[name] || out[name] == nil {
					break
				}
				i := bytes.Index(l, []byte(" VALUES "))
				if i < 0 {
					break
				}
				rows, perr := parseTuples(l[i+len(" VALUES "):])
				if perr != nil {
					return nil, fmt.Errorf("table %s: %w", name, perr)
				}
				out[name].rows = append(out[name].rows, rows...)
			}
		}
		if err != nil {
			if err == io.EOF {
				break
			}
			return nil, err
		}
	}
	return out, nil
}

func tableName(b []byte) string {
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '`' {
		if end := bytes.IndexByte(b[1:], '`'); end >= 0 {
			return strings.ReplaceAll(string(b[1:1+end]), "``", "`")
		}
	}
	if i := bytes.IndexAny(b, " ("); i > 0 {
		return string(b[:i])
	}
	return string(b)
}

// parseTuples reads (v,v,...),(v,...); where a value is NULL, a number or a quoted string with MariaDB escapes.
func parseTuples(b []byte) ([][]*string, error) {
	var rows [][]*string
	i := 0
	for i < len(b) {
		switch b[i] {
		case ' ', ',', '\t':
			i++
			continue
		case ';':
			return rows, nil
		case '(':
		default:
			return nil, fmt.Errorf("unexpected %q in an insert", b[i])
		}
		i++
		var row []*string
		for {
			for i < len(b) && b[i] == ' ' {
				i++
			}
			if i >= len(b) {
				return nil, fmt.Errorf("an insert ends inside a row")
			}
			if b[i] == '\'' {
				i++
				var sb []byte
				for {
					if i >= len(b) {
						return nil, fmt.Errorf("an insert ends inside a string")
					}
					c := b[i]
					if c == '\\' && i+1 < len(b) {
						i++
						switch b[i] {
						case '0':
							sb = append(sb, 0)
						case 'n':
							sb = append(sb, '\n')
						case 'r':
							sb = append(sb, '\r')
						case 'Z':
							sb = append(sb, 0x1a)
						default:
							sb = append(sb, b[i])
						}
						i++
						continue
					}
					if c == '\'' {
						if i+1 < len(b) && b[i+1] == '\'' {
							sb = append(sb, '\'')
							i += 2
							continue
						}
						i++
						break
					}
					sb = append(sb, c)
					i++
				}
				s := string(sb)
				row = append(row, &s)
			} else {
				j := i
				for j < len(b) && b[j] != ',' && b[j] != ')' {
					j++
				}
				tok := strings.TrimSpace(string(b[i:j]))
				if strings.EqualFold(tok, "NULL") {
					row = append(row, nil)
				} else {
					row = append(row, &tok)
				}
				i = j
			}
			if i >= len(b) {
				return nil, fmt.Errorf("an insert ends inside a row")
			}
			if b[i] == ',' {
				i++
				continue
			}
			if b[i] == ')' {
				i++
				break
			}
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// emItem is one rendered item of one side.
type emItem struct {
	id, kind, name, lang, text string
}

type emRenderer struct {
	d     dbDump
	m     *masker
	items map[string]*emItem
}

func (r *emRenderer) add(id, kind, name, lang string, lines []string, text string) {
	if lines != nil {
		sort.Strings(lines)
		text = strings.Join(lines, "\n")
		if text != "" {
			text += "\n"
		}
	}
	r.items[id] = &emItem{id: id, kind: kind, name: name, lang: lang, text: text}
}

func (r *emRenderer) sec(v string) string {
	return r.m.mask(v)
}

func enabled(u rec) string {
	if u["disabled"] == "1" {
		return "no"
	}
	return "yes"
}

func yesno(v string) string {
	if v == "1" || strings.EqualFold(v, "true") {
		return "yes"
	}
	return "no"
}

// tableSpec renders a whole table as one item: a line per record of the shown columns, the secret ones masked.
type tableSpec struct {
	id, kind, name, table string
	cols                  []string
	secret                map[string]bool
}

var emSpecs = []tableSpec{
	{"db:ownerships", "ownerships", "Product Ownership", "ownerships", []string{"product", "node_url", "node_pin", "account", "token_prefix", "token_ref"}, nil},
	{"db:log-destinations", "log-destinations", "Log Destinations", "log_destinations", []string{"name", "host", "port", "username", "remote_dir", "functions", "max_priority", "interval_seconds", "format", "gzip", "enabled", "public_key_fp", "host_key_fp"}, nil},
	{"db:secrets", "secrets", "Stored Secrets", "secrets", []string{"name", "description", "ciphertext"}, map[string]bool{"ciphertext": true}},
	{"db:pin-book", "pin-book", "Certificate Pin Book", "pin_book", []string{"pin", "spki", "next_spki"}, nil},
	{"db:learned-nodes", "learned-nodes", "Learned Nodes", "learned_nodes", []string{"product", "letter", "base", "pin"}, nil},
	{"db:preseeds", "preseeds", "Pre-Seeded Nodes", "preseeds", []string{"product", "node_url", "not_after"}, nil},
}

var secretKey = regexp.MustCompile(`(?i)(token|secret|passw|passphrase|hash|apikey|api_key|private|credential|cipher|psk|^key$)`)

// maskJSON replaces the value of a secret-looking key, anywhere in a JSON document.
func (r *emRenderer) maskJSON(v any, key string) any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			x[k] = r.maskJSON(e, k)
		}
		return x
	case []any:
		for i, e := range x {
			x[i] = r.maskJSON(e, key)
		}
		return x
	case string:
		if secretKey.MatchString(key) {
			return r.sec(x)
		}
	}
	return v
}

func (r *emRenderer) prettyJSON(raw string) string {
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return raw
	}
	v = r.maskJSON(v, "")
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return raw
	}
	return string(b) + "\n"
}

func (r *emRenderer) render() {
	d := r.d
	users := map[string]string{}
	for _, u := range d["users"].recs() {
		users[u["id"]] = u["username"]
	}
	roleName := map[string]string{}
	for _, ro := range d["roles"].recs() {
		roleName[ro["id"]] = ro["name"]
	}
	userRoles := map[string][]string{}
	for _, ur := range d["user_roles"].recs() {
		userRoles[ur["user_id"]] = append(userRoles[ur["user_id"]], roleName[ur["role_id"]])
	}
	rolePerms := map[string][]string{}
	for _, rp := range d["role_permissions"].recs() {
		rolePerms[rp["role_id"]] = append(rolePerms[rp["role_id"]], rp["permission"])
	}

	var ulines, slines []string
	for _, u := range d["users"].recs() {
		roles := append([]string(nil), userRoles[u["id"]]...)
		sort.Strings(roles)
		if u["kind"] == "service" {
			slines = append(slines, fmt.Sprintf("%s | roles: %s | enabled: %s | description: %s", u["username"], strings.Join(roles, ", "), enabled(u), u["description"]))
			continue
		}
		ulines = append(ulines, fmt.Sprintf("%s | display name: %s | roles: %s | enabled: %s | two-factor: %s | password: %s | two-factor secret: %s",
			u["username"], u["display_name"], strings.Join(roles, ", "), enabled(u), yesno(u["totp_enabled"]), r.sec(u["password_hash"]), r.sec(u["totp_secret_enc"])))
	}
	r.add("db:users", "users", "Users", "text", orEmptyLines(ulines), "")
	r.add("db:service-accounts", "service-accounts", "Service Accounts", "text", orEmptyLines(slines), "")

	var rlines []string
	for _, ro := range d["roles"].recs() {
		p := append([]string(nil), rolePerms[ro["id"]]...)
		sort.Strings(p)
		rlines = append(rlines, fmt.Sprintf("%s | builtin: %s | permissions: %s", ro["name"], yesno(ro["builtin"]), strings.Join(p, ", ")))
	}
	r.add("db:roles", "roles", "Roles and Permissions", "text", orEmptyLines(rlines), "")

	var tlines []string
	for _, t := range d["api_tokens"].recs() {
		scopes := "(the owner's roles)"
		if t["permissions"] != "" && t["permissions"] != "null" {
			var ps []string
			if json.Unmarshal([]byte(t["permissions"]), &ps) == nil {
				sort.Strings(ps)
				scopes = strings.Join(ps, ", ")
			}
		}
		tlines = append(tlines, fmt.Sprintf("%s / %s | prefix: %s | scopes: %s | expires: %s | revoked: %s | token hash: %s",
			users[t["user_id"]], t["name"], t["prefix"], scopes, orStr(t["expires_at"], "never"), yesno(t["revoked"]), r.sec(t["token_hash"])))
	}
	r.add("db:tokens", "api-tokens", "API Tokens", "text", orEmptyLines(tlines), "")

	var plines []string
	for _, p := range d["passkeys"].recs() {
		plines = append(plines, fmt.Sprintf("%s / %s | relying party: %s | credential: %s", users[p["user_id"]], p["name"], p["rp_id"], r.sec(p["credential_hash"])))
	}
	r.add("db:passkeys", "passkeys", "Passkeys", "text", orEmptyLines(plines), "")

	for _, st := range d["app_settings"].recs() {
		name := st["name"]
		if name == "alerts.state" {
			continue // runtime state, not configuration
		}
		title, kind := "Setting: "+name, "setting"
		switch name {
		case "alerts.rules":
			title, kind = "Alert Rules", "alert-rules"
		case "alerts.channels":
			title, kind = "Alert Channels", "alert-channels"
		}
		r.add("db:setting:"+name, kind, title, "json", nil, r.prettyJSON(st["value"]))
	}

	// Cluster, pairs and nodes as one block per pair (the volatile state is not shown).
	var clines []string
	pairsBy := map[string][]rec{}
	for _, p := range d["pairs"].recs() {
		pairsBy[p["cluster_id"]] = append(pairsBy[p["cluster_id"]], p)
	}
	nodesBy := map[string][]rec{}
	for _, n := range d["nodes"].recs() {
		nodesBy[n["pair_id"]] = append(nodesBy[n["pair_id"]], n)
	}
	for _, c := range d["clusters"].recs() {
		clines = append(clines, fmt.Sprintf("cluster %s | mode: %s | core url: %s | core pin: %s | core token: %s", c["name"], c["mode"], c["core_url"], c["core_pin"], r.sec(c["core_token_ref"])))
		for _, p := range pairsBy[c["id"]] {
			clines = append(clines, fmt.Sprintf("cluster %s / pair %s | product: %s | name: %s | paired: %s | active: %s", c["name"], p["kind"], p["product"], p["name"], yesno(p["paired"]), p["active"]))
			for _, n := range nodesBy[p["id"]] {
				clines = append(clines, fmt.Sprintf("cluster %s / pair %s / node %s | host: %s | management: %s | transit: %s | loopback: %s | link: %s | api: %s | pin: %s",
					c["name"], p["kind"], n["letter"], n["hostname"], n["mgmt_address"], n["transit_address"], n["loopback_address"], n["link_address"], n["api_url"], n["cert_pin"]))
			}
		}
	}
	r.add("db:cluster", "cluster", "Cluster and Nodes", "text", orEmptyLines(clines), "")
	for _, s := range d["site"].recs() {
		r.add("db:site", "plan", "Site Plan", "json", nil, r.prettyJSON(s["plan"]))
	}

	for _, sp := range emSpecs {
		var lines []string
		for _, rc := range d[sp.table].recs() {
			var parts []string
			for _, c := range sp.cols {
				v := rc[c]
				if sp.secret[c] {
					v = r.sec(v)
				}
				parts = append(parts, c+": "+v)
			}
			lines = append(lines, strings.Join(parts, " | "))
		}
		r.add(sp.id, sp.kind, sp.name, "text", orEmptyLines(lines), "")
	}
}

func orEmptyLines(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

func readDump(path string, w func(io.Writer) error, want map[string]bool) (dbDump, error) {
	if path != "" {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		return parseDump(f, want)
	}
	var buf bytes.Buffer
	if err := w(&buf); err != nil {
		return nil, err
	}
	return parseDump(&buf, want)
}

// previewManager compares EasyManager's database part with the database now.
func (s *Service) previewManager(ctx context.Context, path string, m *masker) ([]Item, map[string]ItemDiff, error) {
	if s.d.DumpDB == nil {
		return nil, nil, fmt.Errorf("EasyManager's own database cannot be read now")
	}
	bk, err := readDump(path, nil, emTables)
	if err != nil {
		return nil, nil, fmt.Errorf("reading the part: %w", err)
	}
	now, err := readDump("", func(w io.Writer) error { return s.d.DumpDB(ctx, w) }, emTables)
	if err != nil {
		return nil, nil, fmt.Errorf("reading the database now: %w", err)
	}
	b := &emRenderer{d: bk, m: m, items: map[string]*emItem{}}
	n := &emRenderer{d: now, m: m, items: map[string]*emItem{}}
	b.render()
	n.render()
	ids := map[string]bool{}
	for id := range b.items {
		ids[id] = true
	}
	for id := range n.items {
		ids[id] = true
	}
	var items []Item
	diffs := map[string]ItemDiff{}
	for id := range ids {
		bi, ni := b.items[id], n.items[id]
		it := Item{ID: id, Group: "database", Diffable: true}
		d := ItemDiff{ID: id}
		var cur, back string
		switch {
		case bi != nil && ni != nil:
			it.Kind, it.Name, d.Language = bi.kind, bi.name, bi.lang
			cur, back = ni.text, bi.text
		case bi != nil:
			it.Kind, it.Name, d.Language = bi.kind, bi.name, bi.lang
			back = bi.text
		default:
			it.Kind, it.Name, d.Language = ni.kind, ni.name, ni.lang
			cur = ni.text
		}
		// An item both sides hold empty is not worth a row.
		if cur == "" && back == "" {
			continue
		}
		switch {
		case bi == nil || back == "" && cur != "":
			it.Status, it.Summary = ItemRemoved, fmt.Sprintf("%d record(s) now, none in the backup", lineCount(cur))
		case ni == nil || cur == "" && back != "":
			it.Status, it.Summary = ItemAdded, fmt.Sprintf("%d record(s) in the backup, none now", lineCount(back))
		case cur == back:
			it.Status, it.Summary = ItemUnchanged, fmt.Sprintf("%d record(s), the same", lineCount(cur))
		default:
			it.Status = ItemChanged
			only := linesOnlyIn(cur, back)
			it.Summary = fmt.Sprintf("backup %d, now %d: %d differ", lineCount(back), lineCount(cur), only)
		}
		d.Name = it.Name
		d.Current, d.Backup = cur, back
		if len(d.Current) > maxDiffText {
			d.Current, d.Truncated = d.Current[:maxDiffText], true
		}
		if len(d.Backup) > maxDiffText {
			d.Backup, d.Truncated = d.Backup[:maxDiffText], true
		}
		d.Masked = strings.Contains(cur+back, "«secret ")
		if d.Masked {
			d.Note = "Secrets are shown as keyed fingerprints; equal fingerprints mean equal values."
		}
		items = append(items, it)
		diffs[id] = d
	}
	sortItems(items)
	return items, diffs, nil
}

func lineCount(t string) int {
	if t == "" {
		return 0
	}
	return strings.Count(strings.TrimRight(t, "\n"), "\n") + 1
}

// linesOnlyIn counts the lines found on one side only.
func linesOnlyIn(a, b string) int {
	set := map[string]int{}
	for _, l := range strings.Split(a, "\n") {
		set[l]++
	}
	n := 0
	for _, l := range strings.Split(b, "\n") {
		if set[l] > 0 {
			set[l]--
		} else {
			n++
		}
	}
	for _, v := range set {
		n += v
	}
	return n
}

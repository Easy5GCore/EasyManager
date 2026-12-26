package clusterbackup

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/Easy5GCore/EasyManager/internal/testdb"
)

func TestMain(m *testing.M) { os.Exit(testdb.Main(m)) }

func TestDumpSQLRoundTrip(t *testing.T) {
	db := testdb.New(t)
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, "CREATE TABLE zz_probe (id INT PRIMARY KEY, txt TEXT, blobv BLOB, n INT NULL)"); err != nil {
		t.Fatal(err)
	}
	tricky := "it's a \"test\"\\ with\nnewline and \x00 nul"
	if _, err := db.ExecContext(ctx, "INSERT INTO zz_probe VALUES (1, ?, ?, NULL), (2, 'b', 'x', 5)", tricky, []byte{0, 1, 2, 0xff, '\''}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO jobs (kind, title, status) VALUES ('k','t','succeeded')"); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := DumpSQL(ctx, db, &buf); err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(&buf)
	if err != nil {
		t.Fatal(err)
	}
	sqlb, _ := io.ReadAll(zr)
	dump := string(sqlb)
	if !strings.Contains(dump, "CREATE TABLE `zz_probe`") || !strings.Contains(dump, "CREATE TABLE `job_events`") {
		t.Fatal("tables are missing from the dump")
	}
	if strings.Contains(dump, "INSERT INTO `job_events`") {
		t.Fatal("history rows are in the dump")
	}
	// load it into a fresh database and compare
	db2 := testdb.New(t)
	conn, err := db2.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, stmt := range splitStatements(dump) {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("loading the dump: %v\n%.200s", err, stmt)
		}
	}
	var txt string
	var blob []byte
	var n *int
	if err := db2.QueryRowContext(ctx, "SELECT txt, blobv, n FROM zz_probe WHERE id = 1").Scan(&txt, &blob, &n); err != nil {
		t.Fatal(err)
	}
	if txt != tricky || !bytes.Equal(blob, []byte{0, 1, 2, 0xff, '\''}) || n != nil {
		t.Fatalf("round trip: %q %v %v", txt, blob, n)
	}
	var k int
	_ = db2.QueryRowContext(ctx, "SELECT n FROM zz_probe WHERE id = 2").Scan(&k)
	if k != 5 {
		t.Fatalf("n = %d", k)
	}
	var c int
	_ = db2.QueryRowContext(ctx, "SELECT COUNT(*) FROM jobs").Scan(&c)
	if c != 1 {
		t.Fatalf("jobs rows %d", c)
	}
}

// splitStatements splits a dump at the ";\n" that ends a statement (a quoted value never contains an unescaped newline
// followed by a statement end because newlines are escaped).
func splitStatements(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ";\n") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		var keep []string
		for _, l := range strings.Split(part, "\n") {
			if !strings.HasPrefix(l, "--") {
				keep = append(keep, l)
			}
		}
		if p := strings.TrimSpace(strings.Join(keep, "\n")); p != "" {
			out = append(out, p)
		}
	}
	return out
}

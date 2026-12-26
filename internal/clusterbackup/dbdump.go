package clusterbackup

import (
	"compress/gzip"
	"context"
	"database/sql"
	"fmt"
	"io"
	"strings"
)

// historyTables are dumped without rows (their structure only), like the products' backups without history: the job
// logs are the largest part of the database and are not configuration.
var historyTables = map[string]bool{"job_events": true, "job_files": true, "sessions": true}

// DumpSQL writes a gzip-compressed SQL dump of EasyManager's database (every table's structure and rows, except the
// history tables' rows and the sign-in sessions) using EasyManager's own connection: no external command, nothing secret
// on a command line. Owner tokens, provider credentials and API token material in it are already encrypted at rest
// under EasyManager's key-encryption key (the KEK), so the dump is only usable with that key: restoring onto a fresh
// EasyManager needs the KEK backed up too (see docs/guides/backup-restore.md), or the products are claimed again.
func DumpSQL(ctx context.Context, db *sql.DB, w io.Writer) error {
	gz := gzip.NewWriter(w)
	if err := dump(ctx, db, gz); err != nil {
		return err
	}
	return gz.Close()
}

func dump(ctx context.Context, db *sql.DB, w io.Writer) error {
	// One consistent read of every table.
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "START TRANSACTION WITH CONSISTENT SNAPSHOT"); err != nil {
		return err
	}
	defer func() { _, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK") }()
	rows, err := conn.QueryContext(ctx, "SHOW FULL TABLES WHERE Table_type = 'BASE TABLE'")
	if err != nil {
		return err
	}
	var tables []string
	for rows.Next() {
		var n, t string
		if err := rows.Scan(&n, &t); err != nil {
			rows.Close()
			return err
		}
		tables = append(tables, n)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	fmt.Fprint(w, "-- EasyManager database dump (easycore-backup part easymanager.sql.gz)\nSET NAMES binary;\nSET FOREIGN_KEY_CHECKS=0;\nSET SQL_MODE='NO_AUTO_VALUE_ON_ZERO';\n")
	for _, t := range tables {
		q := "`" + strings.ReplaceAll(t, "`", "``") + "`"
		var name, create string
		if err := conn.QueryRowContext(ctx, "SHOW CREATE TABLE "+q).Scan(&name, &create); err != nil {
			return fmt.Errorf("table %s: %w", t, err)
		}
		fmt.Fprintf(w, "\nDROP TABLE IF EXISTS %s;\n%s;\n", q, create)
		if historyTables[t] {
			continue
		}
		if err := dumpRows(ctx, conn, w, t, q); err != nil {
			return fmt.Errorf("table %s: %w", t, err)
		}
	}
	_, err = fmt.Fprint(w, "\nSET FOREIGN_KEY_CHECKS=1;\n")
	return err
}

func dumpRows(ctx context.Context, conn *sql.Conn, w io.Writer, t, q string) error {
	rows, err := conn.QueryContext(ctx, "SELECT * FROM "+q)
	if err != nil {
		return err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return err
	}
	vals := make([]sql.RawBytes, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	n := 0
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		if n%200 == 0 {
			if n > 0 {
				fmt.Fprint(w, ";\n")
			}
			fmt.Fprintf(w, "INSERT INTO %s VALUES ", q)
		} else {
			fmt.Fprint(w, ",")
		}
		fmt.Fprint(w, "(")
		for i, v := range vals {
			if i > 0 {
				fmt.Fprint(w, ",")
			}
			if v == nil {
				fmt.Fprint(w, "NULL")
			} else {
				fmt.Fprint(w, sqlQuote(v))
			}
		}
		fmt.Fprint(w, ")")
		n++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if n > 0 {
		fmt.Fprint(w, ";\n")
	}
	return nil
}

// sqlQuote quotes a value as a string literal MariaDB reads back (numbers and dates convert from their text).
func sqlQuote(b []byte) string {
	var sb strings.Builder
	sb.Grow(len(b) + 2)
	sb.WriteByte('\'')
	for _, c := range b {
		switch c {
		case 0:
			sb.WriteString(`\0`)
		case '\n':
			sb.WriteString(`\n`)
		case '\r':
			sb.WriteString(`\r`)
		case '\\':
			sb.WriteString(`\\`)
		case '\'':
			sb.WriteString(`\'`)
		case '"':
			sb.WriteString(`\"`)
		case 0x1a:
			sb.WriteString(`\Z`)
		default:
			sb.WriteByte(c)
		}
	}
	sb.WriteByte('\'')
	return sb.String()
}

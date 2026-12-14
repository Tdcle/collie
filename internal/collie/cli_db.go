package collie

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
)

func cliDB(args []string) error {
	if len(args) == 0 || args[0] != "sql" {
		return fmt.Errorf("usage: collie db sql [--db PATH] [--json] \"<SELECT ...>\"")
	}
	fs := flag.NewFlagSet("db sql", flag.ContinueOnError)
	dbPath := fs.String("db", filepath.Join(collieDir(), "herd.db"), "path to SQLite database")
	asJSON := fs.Bool("json", false, "output rows as JSON array")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	query := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if query == "" {
		return fmt.Errorf("usage: collie db sql [--db PATH] [--json] \"<SELECT ...>\"")
	}
	return runDBSQL(os.Stdout, *dbPath, query, *asJSON)
}

// validateReadOnlySQL rejects non-read-only or multi-statement SQL before
// hitting SQLite. SQLite itself is also opened with mode=ro and PRAGMA query_only=ON.
func validateReadOnlySQL(query string) error {
	trimmed := stripLeadingSQLComments(strings.TrimSpace(query))
	if trimmed == "" {
		return errors.New("empty SQL query")
	}
	// Strip optional single trailing semicolon and reject multiple statements.
	body := strings.TrimSpace(strings.TrimSuffix(trimmed, ";"))
	if hasMultipleSQLStatements(body) {
		return errors.New("only a single read-only SQL statement is allowed")
	}
	fields := strings.Fields(body)
	if len(fields) == 0 {
		return errors.New("empty SQL query")
	}
	verb := strings.ToUpper(fields[0])
	switch verb {
	case "SELECT", "WITH", "EXPLAIN", "VALUES":
		return nil
	case "PRAGMA":
		// Reject PRAGMA assignments like PRAGMA query_only=OFF.
		if strings.Contains(body, "=") {
			return errors.New("write PRAGMA statements are not allowed in read-only mode")
		}
		return nil
	default:
		return fmt.Errorf("read-only mode rejects %s statements", verb)
	}
}

func stripLeadingSQLComments(s string) string {
	for {
		s = strings.TrimSpace(s)
		if strings.HasPrefix(s, "--") {
			if idx := strings.IndexByte(s, '\n'); idx >= 0 {
				s = s[idx+1:]
				continue
			}
			return ""
		}
		if strings.HasPrefix(s, "/*") {
			if idx := strings.Index(s[2:], "*/"); idx >= 0 {
				s = s[idx+4:]
				continue
			}
			return ""
		}
		return s
	}
}

func hasMultipleSQLStatements(s string) bool {
	inSingle, inDouble := false, false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inSingle {
			if ch == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					i++
					continue
				}
				inSingle = false
			}
			continue
		}
		if inDouble {
			if ch == '"' {
				if i+1 < len(s) && s[i+1] == '"' {
					i++
					continue
				}
				inDouble = false
			}
			continue
		}
		switch ch {
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case ';':
			if strings.TrimSpace(s[i+1:]) != "" {
				return true
			}
		}
	}
	return false
}

func runDBSQL(out io.Writer, dbPath, query string, asJSON bool) error {
	if err := validateReadOnlySQL(query); err != nil {
		return err
	}
	if _, err := os.Stat(dbPath); err != nil {
		return fmt.Errorf("open %s: %w", dbPath, err)
	}
	uri := sqliteURI(dbPath, "mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(5000)")
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "PRAGMA query_only=ON"); err != nil {
		return err
	}

	rows, err := conn.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		return err
	}
	var records [][]any
	for rows.Next() {
		raw := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range raw {
			ptrs[i] = &raw[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		for i, v := range raw {
			if b, ok := v.([]byte); ok {
				raw[i] = string(b)
			}
		}
		records = append(records, raw)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	if asJSON {
		items := make([]map[string]any, 0, len(records))
		for _, rec := range records {
			obj := make(map[string]any, len(cols))
			for i, col := range cols {
				obj[col] = rec[i]
			}
			items = append(items, obj)
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(items)
	}

	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	if len(cols) > 0 {
		fmt.Fprintln(tw, strings.Join(cols, "\t"))
		seps := make([]string, len(cols))
		for i, c := range cols {
			seps[i] = strings.Repeat("-", max(len(c), 3))
		}
		fmt.Fprintln(tw, strings.Join(seps, "\t"))
	}
	for _, rec := range records {
		cells := make([]string, len(cols))
		for i, v := range rec {
			if v == nil {
				cells[i] = "NULL"
			} else {
				s := fmt.Sprint(v)
				s = strings.ReplaceAll(s, "\r\n", "\\n")
				s = strings.ReplaceAll(s, "\n", "\\n")
				s = strings.ReplaceAll(s, "\t", " ")
				cells[i] = s
			}
		}
		fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}
	return tw.Flush()
}

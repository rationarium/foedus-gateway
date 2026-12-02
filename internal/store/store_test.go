package store

import (
	"io/fs"
	"path/filepath"
	"testing"
)

func TestOpenCreatesTablesAndIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.db")
	for i := 0; i < 2; i++ {
		s, err := Open(path)
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		for _, table := range []string{"users", "tokens", "usage", "previews"} {
			var n int
			if err := s.DB.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&n); err != nil || n != 1 {
				t.Fatalf("open %d: table %s: n=%d err=%v", i, table, n, err)
			}
		}
		var applied int
		s.DB.QueryRow(`SELECT count(*) FROM schema_migrations`).Scan(&applied)
		files, _ := fs.Glob(migrations, "migrations/*.sql")
		if applied != len(files) {
			t.Fatalf("open %d: %d migrations recorded, want %d", i, applied, len(files))
		}
		s.Close()
	}
}

func TestMigration003DropsSessionsValidAfter(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rows, err := s.DB.Query(`SELECT name FROM pragma_table_info('users')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var cols []string
	for rows.Next() {
		var n string
		rows.Scan(&n)
		if n == "sessions_valid_after" {
			t.Fatalf("users still has sessions_valid_after: %v", cols)
		}
		cols = append(cols, n)
	}
	if len(cols) == 0 {
		t.Fatal("users has no columns")
	}
}

func TestMigration004AddsNullableDailyLimit(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var notnull int
	err = s.DB.QueryRow(`SELECT "notnull" FROM pragma_table_info('users') WHERE name = 'daily_limit'`).Scan(&notnull)
	if err != nil {
		t.Fatalf("users has no daily_limit: %v", err)
	}
	if notnull != 0 {
		t.Error("daily_limit is NOT NULL")
	}
}

package store

import (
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
		if applied != 1 {
			t.Fatalf("open %d: %d migrations recorded, want 1", i, applied)
		}
		s.Close()
	}
}

package database

import (
	"path/filepath"
	"testing"
)

// The local columns must exist after Migrate, must not take a migration number,
// and must come back when a table lost them.
func TestLocalColumns(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	for _, round := range []string{"new database", "columns lost", "nothing to do"} {
		if err := db.Migrate(); err != nil {
			t.Fatalf("%s: migrate: %v", round, err)
		}
		for _, c := range localColumns {
			var n int
			if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, c.table, c.column).Scan(&n); err != nil || n != 1 {
				t.Fatalf("%s: %s.%s found %d times, err %v", round, c.table, c.column, n, err)
			}
			if round == "new database" {
				if _, err := db.Exec(`ALTER TABLE ` + c.table + ` DROP COLUMN ` + c.column); err != nil {
					t.Fatal(err)
				}
			}
		}
	}

	var version int
	if err := db.QueryRow(`SELECT MAX(version) FROM migrations`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if want := migrations[len(migrations)-1].Version; version != want {
		t.Fatalf("version %d, want the last official one, %d", version, want)
	}
}

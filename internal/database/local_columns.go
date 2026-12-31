package database

import (
	"database/sql"
	"fmt"
)

// localColumn is a column that only this build needs.
type localColumn struct {
	table, column, definition string
}

// localColumns are the columns of the features in this build that are not in
// the official Aerion. They have no migration number on purpose: the next
// official migration would get the same number and then be skipped without an
// error. This way the official numbering stays intact, and the official
// version can still open the database (the columns are nullable or have a
// default).
//
// If an official migration ever adds one of these columns itself, it fails
// with "duplicate column name". Drop the entry here and the column then.
var localColumns = []localColumn{
	// Authentication-Results headers of a message (#552), as JSON, stored
	// unjudged. NULL means the headers have not been looked at yet.
	{"messages", "auth_results", "TEXT"},
	// Server whose Authentication-Results are trusted. Empty: detected from
	// the account's IMAP host.
	{"accounts", "trusted_auth_server", "TEXT NOT NULL DEFAULT ''"},
	// Per-folder opt-in for new-mail notifications outside the inbox (#553).
	{"folders", "notify_new_mail", "INTEGER NOT NULL DEFAULT 0"},
}

// ensureLocalColumns adds the missing local columns. It looks at the actual
// tables on every start, so it also repairs a table that an official migration
// rebuilt without them.
func (db *DB) ensureLocalColumns() error {
	for _, c := range localColumns {
		var found bool
		err := db.QueryRow(
			`SELECT EXISTS (SELECT 1 FROM pragma_table_info(?) WHERE name = ?)`, c.table, c.column,
		).Scan(&found)
		if err != nil && err != sql.ErrNoRows {
			return fmt.Errorf("check column %s.%s: %w", c.table, c.column, err)
		}
		if found {
			continue
		}
		if _, err := db.Exec(`ALTER TABLE ` + c.table + ` ADD COLUMN ` + c.column + ` ` + c.definition); err != nil {
			return fmt.Errorf("add column %s.%s: %w", c.table, c.column, err)
		}
	}
	return nil
}

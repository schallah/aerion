package contact

import (
	"slices"
	"testing"
)

func TestSearchIn(t *testing.T) {
	db := openTestDB(t)
	store := NewStore(db.DB)
	if err := store.AddOrUpdate("local@x.test", "Ann Local"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b", "off"} {
		for _, q := range []string{
			`INSERT INTO contact_sources (id, name, type, url, enabled) VALUES (?1, ?1, 'carddav', '', ?1 != 'off')`,
			`INSERT INTO contact_source_addressbooks (id, source_id, path, enabled) VALUES ('book-' || ?1, ?1, '/', 1)`,
			`INSERT INTO contact_records (id, source, source_ref, fn) VALUES ('rec-' || ?1, 'carddav', 'book-' || ?1, 'Ann ' || ?1)`,
			`INSERT INTO contact_emails (record_id, email) VALUES ('rec-' || ?1, ?1 || '@x.test')`,
			`INSERT INTO carddav_record_state (record_id, addressbook_id, href) VALUES ('rec-' || ?1, 'book-' || ?1, ?1)`,
		} {
			if _, err := db.Exec(q, id); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
		}
	}
	for name, c := range map[string]struct {
		scope SearchScope
		want  []string
	}{
		"nothing":        {SearchScope{}, nil},
		"local":          {SearchScope{Local: true}, []string{"local@x.test"}},
		"one source":     {SearchScope{SourceIDs: []string{"a"}}, []string{"a@x.test"}},
		"both":           {SearchScope{Local: true, SourceIDs: []string{"b"}}, []string{"b@x.test", "local@x.test"}},
		"switched off":   {SearchScope{SourceIDs: []string{"off"}}, nil},
		"unknown source": {SearchScope{SourceIDs: []string{"gone", "local"}}, nil},
	} {
		found, err := store.SearchIn("ann", c.scope, 10)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, contact := range found {
			got = append(got, contact.Email)
		}
		slices.Sort(got)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
	if all, err := store.Search("ann", 10); err != nil || len(all) != 3 {
		t.Errorf("without a scope: %d contacts, %v", len(all), err)
	}
}

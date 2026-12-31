package backend

import (
	"fmt"
	"reflect"
	"sort"
	"testing"

	"github.com/hkdb/aerion/internal/carddav"
	"github.com/hkdb/aerion/internal/contact"
	coreapi "github.com/hkdb/aerion/internal/core/api/v1"
)

type bookFixture struct {
	api             *API
	local           *contact.Store
	dav             *carddav.Store
	sourceID        string
	main, collected string
	extDir          string
}

// setupBooks seeds one CardDAV source with the addressbooks "Contacts"
// (Ann: Doctors+Family, Bob: Doctors, Cid: no group) and "Collected"
// (Dee: Doctors), plus the local contact Eve.
func setupBooks(t *testing.T) *bookFixture {
	t.Helper()
	api, local, dav := setupAPI(t)
	f := &bookFixture{api: api, local: local, dav: dav, extDir: t.TempDir()}
	f.openExtStore(t)

	src, err := dav.CreateSource(&carddav.SourceConfig{
		Name: "S1", Type: carddav.SourceTypeCardDAV, URL: "https://x", Enabled: true, SyncInterval: 60,
	})
	if err != nil {
		t.Fatalf("create source: %v", err)
	}
	f.sourceID = src.ID
	f.main = f.addBook(t, "/main/", "Contacts", true)
	f.collected = f.addBook(t, "/collected/", "Collected", true)

	f.addContact(t, f.main, "Ann", "Doctors", "Family")
	f.addContact(t, f.main, "Bob", "Doctors")
	f.addContact(t, f.main, "Cid")
	f.addContact(t, f.collected, "Dee", "Doctors")
	if err := local.AddOrUpdate("eve@x", "Eve"); err != nil {
		t.Fatalf("add local: %v", err)
	}
	return f
}

func (f *bookFixture) openExtStore(t *testing.T) {
	t.Helper()
	ext, err := NewStore(f.extDir)
	if err != nil {
		t.Fatalf("open extension store: %v", err)
	}
	t.Cleanup(func() { ext.Close() })
	f.api.extStore = ext
}

func (f *bookFixture) addBook(t *testing.T, path, name string, enabled bool) string {
	t.Helper()
	ab, err := f.dav.CreateAddressbook(f.sourceID, path, name, enabled)
	if err != nil {
		t.Fatalf("create addressbook %s: %v", name, err)
	}
	return ab.ID
}

func (f *bookFixture) addContact(t *testing.T, bookID, name string, groups ...string) {
	t.Helper()
	id := "id-" + name
	if err := f.dav.UpsertContact(&carddav.Contact{ID: id, AddressbookID: bookID, Email: name + "@x", DisplayName: name, Href: "/" + id}); err != nil {
		t.Fatalf("upsert %s: %v", name, err)
	}
	rec, err := f.local.GetRecord(id)
	if err != nil || rec == nil {
		t.Fatalf("get record %s: %v", id, err)
	}
	rec.Categories = groups
	if err := f.local.UpsertRecord(rec); err != nil {
		t.Fatalf("set groups of %s: %v", name, err)
	}
}

func pageNames(t *testing.T, page *ContactPage, err error) []string {
	t.Helper()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	names := []string{}
	for _, c := range page.Contacts {
		names = append(names, c.Name)
	}
	sort.Strings(names)
	return names
}

func wantNames(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if !reflect.DeepEqual(got, append([]string{}, want...)) {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

func (f *bookFixture) view(t *testing.T, bookID string) AddressbookView {
	t.Helper()
	views, err := f.api.ListAddressbookViews()
	if err != nil {
		t.Fatalf("list views: %v", err)
	}
	for _, v := range views {
		if v.ID == bookID {
			return v
		}
	}
	t.Fatalf("addressbook %s missing in %+v", bookID, views)
	return AddressbookView{}
}

func TestListAddressbookViews(t *testing.T) {
	f := setupBooks(t)
	f.addBook(t, "/off/", "Not synced", false)
	unnamed := f.addBook(t, "/unnamed/", "", true)
	google, err := f.dav.CreateSource(&carddav.SourceConfig{Name: "G", Type: carddav.SourceTypeGoogle, Enabled: true, SyncInterval: 60})
	if err != nil {
		t.Fatalf("create google source: %v", err)
	}
	if _, err := f.dav.CreateAddressbook(google.ID, "google", "Google", true); err != nil {
		t.Fatalf("create google addressbook: %v", err)
	}

	views, err := f.api.ListAddressbookViews()
	if err != nil {
		t.Fatalf("list views: %v", err)
	}
	if len(views) != 3 {
		t.Fatalf("got %d views, want 3 (no unsynced and no Google addressbook): %+v", len(views), views)
	}
	v := f.view(t, f.main)
	if v.SourceID != f.sourceID || v.Name != "Contacts" || v.Hidden || v.GroupsCollapsed {
		t.Errorf("main view = %+v", v)
	}
	if want := []ContactGroup{{"Doctors", 2}, {"Family", 1}}; !reflect.DeepEqual(v.Groups, want) {
		t.Errorf("groups = %v, want %v", v.Groups, want)
	}
	if v := f.view(t, unnamed); v.Name != "/unnamed/" || v.Groups == nil {
		t.Errorf("unnamed view = %+v, want the path as name and an empty group list", v)
	}
}

func TestListAddressbookContacts(t *testing.T) {
	f := setupBooks(t)

	page, err := f.api.ListAddressbookContacts(f.main, "", "", 10, 0)
	wantNames(t, "main", pageNames(t, page, err), "Ann", "Bob", "Cid")
	if page.Contacts[0].SourceID != f.sourceID {
		t.Errorf("SourceID = %q, want the source id %q", page.Contacts[0].SourceID, f.sourceID)
	}
	page, err = f.api.ListAddressbookContacts(f.main, "Doctors", "", 10, 0)
	wantNames(t, "Doctors in main", pageNames(t, page, err), "Ann", "Bob")
	page, err = f.api.ListAddressbookContacts(f.main, "Doctors", "bob", 10, 0)
	wantNames(t, "search in Doctors", pageNames(t, page, err), "Bob")
	page, err = f.api.ListAddressbookContacts(f.main, "Nobody", "", 10, 0)
	wantNames(t, "unknown group", pageNames(t, page, err))
	page, err = f.api.ListAddressbookContacts("missing", "", "", 10, 0)
	wantNames(t, "unknown addressbook", pageNames(t, page, err))
}

func TestListAddressbookContacts_Pages(t *testing.T) {
	f := setupBooks(t)
	for i := 0; i < 5; i++ {
		f.addContact(t, f.main, fmt.Sprintf("P%d", i), "Paged")
	}
	seen := []string{}
	offset := 0
	for range 10 {
		page, err := f.api.ListAddressbookContacts(f.main, "Paged", "", 2, offset)
		seen = append(seen, pageNames(t, page, err)...)
		offset = page.NextOffset
		if !page.HasMore {
			break
		}
	}
	wantNames(t, "all pages", seen, "P0", "P1", "P2", "P3", "P4")
}

func TestHiddenAddressbook(t *testing.T) {
	f := setupBooks(t)
	if err := f.api.SetAddressbookView(f.collected, true, false); err != nil {
		t.Fatalf("hide: %v", err)
	}

	page, err := f.api.ListContactsPage(coreapi.ContactFilter{Limit: 10})
	wantNames(t, "All", pageNames(t, page, err), "Ann", "Bob", "Cid", "Eve")
	page, err = f.api.ListContactsPage(coreapi.ContactFilter{SourceID: f.sourceID, Limit: 10})
	wantNames(t, "source", pageNames(t, page, err), "Ann", "Bob", "Cid")
	page, err = f.api.ListAddressbookContacts(f.collected, "", "", 10, 0)
	wantNames(t, "hidden addressbook opened", pageNames(t, page, err), "Dee")

	// Hiding is display-only: autocomplete, contact and sync flag stay.
	found, err := f.api.SearchContacts("dee", 10)
	if err != nil || len(found) != 1 {
		t.Errorf("autocomplete = %v, %v; want Dee", found, err)
	}
	ab, err := f.dav.GetAddressbook(f.collected)
	if err != nil || ab == nil || !ab.Enabled {
		t.Errorf("addressbook = %+v, %v; want it still enabled", ab, err)
	}

	if err := f.api.SetAddressbookView(f.collected, false, false); err != nil {
		t.Fatalf("show: %v", err)
	}
	page, err = f.api.ListContactsPage(coreapi.ContactFilter{Limit: 10})
	wantNames(t, "All after showing", pageNames(t, page, err), "Ann", "Bob", "Cid", "Dee", "Eve")
}

func TestHiddenAddressbook_FullPages(t *testing.T) {
	f := setupBooks(t)
	for i := 0; i < 5; i++ {
		f.addContact(t, f.collected, fmt.Sprintf("A%d", i))
	}
	if err := f.api.SetAddressbookView(f.collected, true, false); err != nil {
		t.Fatalf("hide: %v", err)
	}
	for _, sourceID := range []string{"", f.sourceID} {
		page, err := f.api.ListContactsPage(coreapi.ContactFilter{SourceID: sourceID, Limit: 3})
		wantNames(t, "first page of "+sourceID, pageNames(t, page, err), "Ann", "Bob", "Cid")
	}
}

func TestSetAddressbookView_Persists(t *testing.T) {
	f := setupBooks(t)
	if err := f.api.SetAddressbookView(f.main, true, true); err != nil {
		t.Fatalf("set: %v", err)
	}
	f.api.extStore.Close()
	f.openExtStore(t)
	if v := f.view(t, f.main); !v.Hidden || !v.GroupsCollapsed {
		t.Errorf("after reopening = %+v, want hidden and collapsed", v)
	}
	if v := f.view(t, f.collected); v.Hidden || v.GroupsCollapsed {
		t.Errorf("other addressbook changed: %+v", v)
	}
	if err := f.api.SetAddressbookView("missing", true, false); err == nil {
		t.Error("unknown addressbook: want an error")
	}
}

// Unlike the sidebar groups, the suggestions include local contacts.
func TestListCategories(t *testing.T) {
	f := setupBooks(t)
	if err := f.local.UpsertRecord(&contact.Record{
		ID: "local-1", Source: "local", Kind: "manual", Fn: "Fay", Categories: []string{"Choir"},
	}); err != nil {
		t.Fatalf("add local contact: %v", err)
	}
	got, err := f.api.ListCategories()
	if err != nil {
		t.Fatal(err)
	}
	wantNames(t, "categories", got, "Choir", "Doctors", "Family")
}

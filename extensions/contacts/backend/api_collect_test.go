package backend

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hkdb/aerion/internal/carddav"
	"github.com/hkdb/aerion/internal/contact"
	coreapi "github.com/hkdb/aerion/internal/core/api/v1"
	"github.com/hkdb/aerion/internal/credentials"
)

// collectCore is fakeCore plus the source sync that moveCollected runs first.
type collectCore struct {
	fakeCore
	sync func(sourceID string) error
}

func (c collectCore) Contacts() coreapi.Contacts { return collectContacts{sync: c.sync} }

type collectContacts struct {
	coreapi.Contacts // nil: any other method would panic
	sync             func(sourceID string) error
}

func (c collectContacts) SyncSource(id string) error { return c.sync(id) }

type collectFixture struct {
	api            *API
	local          *contact.Store
	dav            *carddav.Store
	sourceID, book string
	status         int      // answer to PUT
	puts           []string // vCards the server received
	syncs          int
	onSync         func() error
}

func setupCollect(t *testing.T) *collectFixture {
	t.Helper()
	api, local, dav, creds := setupAPIWithCreds(t)
	f := &collectFixture{api: api, local: local, dav: dav, status: http.StatusCreated}
	_, _, f.sourceID, f.book = seedWritableCardDAVRecord(t, dav, creds, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			t.Errorf("unexpected %s request", r.Method)
		}
		f.puts = append(f.puts, string(readAll(t, r)))
		w.Header().Set("ETag", `"new"`)
		w.WriteHeader(f.status)
	})
	ext, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("open extension store: %v", err)
	}
	t.Cleanup(func() { ext.Close() })
	api.extStore = ext
	f.useCreds(creds)
	return f
}

func (f *collectFixture) useCreds(creds *credentials.Store) {
	f.api.core = collectCore{fakeCore: fakeCore{creds: creds}, sync: func(string) error {
		f.syncs++
		if f.onSync == nil {
			return nil
		}
		return f.onSync()
	}}
}

func (f *collectFixture) enable(t *testing.T) {
	t.Helper()
	if err := f.api.SetCollectTarget(f.book); err != nil {
		t.Fatalf("set target: %v", err)
	}
}

// send does what core does after a mail was sent.
func (f *collectFixture) send(t *testing.T, email, name string) {
	t.Helper()
	if err := f.local.AddOrUpdate(email, name); err != nil {
		t.Fatalf("collect %s: %v", email, err)
	}
}

func (f *collectFixture) move(t *testing.T) int {
	t.Helper()
	n, err := f.api.moveCollected()
	if err != nil {
		t.Fatalf("move: %v", err)
	}
	return n
}

// wantRecords checks where an address is stored, e.g. "local/collected".
func (f *collectFixture) wantRecords(t *testing.T, email string, want ...string) {
	t.Helper()
	recs, err := f.local.ListRecords(contact.RecordFilter{Query: email})
	if err != nil {
		t.Fatalf("list %s: %v", email, err)
	}
	got := []string{}
	for _, r := range recs {
		got = append(got, r.Source+"/"+r.Kind)
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("records of %s = %v, want %v", email, got, want)
	}
}

func TestMoveCollected_OffByDefault(t *testing.T) {
	f := setupCollect(t)
	f.send(t, "new@example.com", "New")
	if n := f.move(t); n != 0 || f.syncs != 0 {
		t.Errorf("moved %d with %d syncs, want nothing without a target", n, f.syncs)
	}
	f.wantRecords(t, "new@example.com", "local/collected")
}

func TestMoveCollected_MovesOnlyNewRecipients(t *testing.T) {
	f := setupCollect(t)
	f.send(t, "old@example.com", "Old")
	f.enable(t)
	f.send(t, "new@example.com", "New Person")
	f.send(t, "new@example.com", "New Person")
	f.send(t, "noname@example.com", "")
	f.send(t, "carddav@example.com", "Known")

	if n := f.move(t); n != 2 {
		t.Errorf("moved %d, want 2", n)
	}
	f.wantRecords(t, "old@example.com", "local/collected")
	f.wantRecords(t, "new@example.com", "carddav/")
	f.wantRecords(t, "noname@example.com", "carddav/")
	f.wantRecords(t, "carddav@example.com", "carddav/")
	if len(f.puts) != 2 || !strings.Contains(f.puts[0], "FN:New Person") || !strings.Contains(f.puts[1], "FN:noname@example.com") {
		t.Errorf("server received %q", f.puts)
	}

	// Autocomplete still finds the contact and keeps its ranking.
	c, err := f.local.Get("new@example.com")
	if err != nil || c == nil || c.SendCount != 2 {
		t.Errorf("contact after move = %+v, %v; want send count 2", c, err)
	}

	// Writing again neither collects the address again nor contacts the server.
	f.send(t, "new@example.com", "New Person")
	if n := f.move(t); n != 0 || f.syncs != 1 {
		t.Errorf("second run moved %d with %d syncs, want 0 and still 1", n, f.syncs)
	}
}

func TestMoveCollected_ErrorsKeepContactLocal(t *testing.T) {
	f := setupCollect(t)
	f.enable(t)
	f.send(t, "new@example.com", "New")

	f.onSync = func() error { return errors.New("offline") }
	if _, err := f.api.moveCollected(); err == nil {
		t.Error("want an error while offline")
	}
	f.onSync = nil
	f.status = http.StatusInternalServerError
	if _, err := f.api.moveCollected(); err == nil {
		t.Error("want an error when the server rejects the contact")
	}
	f.wantRecords(t, "new@example.com", "local/collected")

	f.status = http.StatusCreated
	if n := f.move(t); n != 1 {
		t.Errorf("moved %d after the server recovered, want 1", n)
	}
	f.wantRecords(t, "new@example.com", "carddav/")
}

// The sync before the move brings in a contact another device added meanwhile.
func TestMoveCollected_NoDuplicates(t *testing.T) {
	f := setupCollect(t)
	f.enable(t)
	f.send(t, "ann@example.com", "Ann")
	f.send(t, "bob@example.com", "Bob")
	if err := f.local.UpdateName("bob@example.com", "Bob, edited"); err != nil {
		t.Fatalf("edit: %v", err)
	}
	f.onSync = func() error {
		for _, name := range []string{"ann", "bob"} {
			if err := f.dav.UpsertContact(&carddav.Contact{
				ID: "id-" + name, AddressbookID: f.book, Email: name + "@example.com", DisplayName: name, Href: "/addressbook/" + name + ".vcf",
			}); err != nil {
				return err
			}
		}
		return nil
	}

	f.move(t)
	if len(f.puts) != 0 {
		t.Errorf("server received duplicates: %q", f.puts)
	}
	f.wantRecords(t, "ann@example.com", "carddav/")
	// A contact edited by hand is kept as an ordinary local contact.
	f.wantRecords(t, "bob@example.com", "local/manual", "carddav/")
	if n := f.move(t); n != 0 {
		t.Errorf("second run moved %d, want 0", n)
	}
}

func TestMoveCollected_WriteAccessRemoved(t *testing.T) {
	f := setupCollect(t)
	f.enable(t)
	f.send(t, "new@example.com", "New")
	if err := f.dav.SetSourceWritable(f.sourceID, false); err != nil {
		t.Fatalf("set writable: %v", err)
	}
	if _, err := f.api.moveCollected(); err == nil || !strings.Contains(err.Error(), "write access") {
		t.Errorf("err = %v, want a write access error", err)
	}
	f.wantRecords(t, "new@example.com", "local/collected")
}

func TestSetCollectTarget(t *testing.T) {
	f := setupCollect(t)
	if err := f.api.SetCollectTarget("missing"); err == nil {
		t.Error("want an error for an unknown addressbook")
	}
	f.enable(t)
	f.send(t, "new@example.com", "New")

	// Switching to another addressbook keeps the waiting contacts.
	other, err := f.dav.CreateAddressbook(f.sourceID, "/other/", "Other", true)
	if err != nil {
		t.Fatalf("create addressbook: %v", err)
	}
	if err := f.api.SetCollectTarget(other.ID); err != nil {
		t.Fatalf("switch target: %v", err)
	}
	c := newCollector(f.api, func() bool { return true }, nil)
	got, err := c.target()
	if err != nil || got.AddressbookID != other.ID || got.Pending != 1 {
		t.Errorf("target = %+v, %v; want %s with 1 pending", got, err, other.ID)
	}

	if err := f.api.SetCollectTarget(""); err != nil {
		t.Fatalf("turn off: %v", err)
	}
	if got, err := c.target(); err != nil || got != (CollectTarget{}) {
		t.Errorf("target after turning off = %+v, %v", got, err)
	}
	if n := f.move(t); n != 0 {
		t.Errorf("moved %d while off, want 0", n)
	}
}

func TestCollector_RunOnce(t *testing.T) {
	f := setupCollect(t)
	f.enable(t)
	f.send(t, "new@example.com", "New")

	enabled, events := false, 0
	c := newCollector(f.api, func() bool { return enabled }, func(string, any) { events++ })
	if err := c.runOnce(); err != nil || f.syncs != 0 {
		t.Errorf("disabled extension: err %v, %d syncs; want nothing to happen", err, f.syncs)
	}

	enabled = true
	f.status = http.StatusInternalServerError
	if err := c.runOnce(); err == nil {
		t.Error("want an error from the server")
	}
	if got, _ := c.target(); got.LastError == "" || got.Pending != 1 || events != 0 {
		t.Errorf("after an error: %+v, %d events", got, events)
	}

	f.status = http.StatusCreated
	if err := c.runOnce(); err != nil {
		t.Fatalf("run: %v", err)
	}
	if got, _ := c.target(); got.LastError != "" || got.Pending != 0 || events != 1 {
		t.Errorf("after success: %+v, %d events", got, events)
	}
}

func TestNextCollectDelay(t *testing.T) {
	fail := errors.New("x")
	if d := nextCollectDelay(collectInterval, fail); d != 2*time.Minute {
		t.Errorf("first retry after %v, want 2m", d)
	}
	if d := nextCollectDelay(20*time.Minute, fail); d != collectMaxDelay {
		t.Errorf("retry after %v, want the maximum", d)
	}
	if d := nextCollectDelay(collectMaxDelay, nil); d != collectInterval {
		t.Errorf("pause after success %v, want %v", d, collectInterval)
	}
}

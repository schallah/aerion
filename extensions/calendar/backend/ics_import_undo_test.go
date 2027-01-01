package backend

import (
	"net/http"
	"strings"
	"testing"
)

func mustImport(t *testing.T, api *API, calID string) string {
	t.Helper()
	res, err := api.ImportICS(calID, "waste.ics", importTestICS, noProgress)
	if err != nil || res.ID == "" {
		t.Fatalf("import: %+v, %v", res, err)
	}
	return res.ID
}

func TestUndoICSImport_Local(t *testing.T) {
	api, calID := newLocalImportAPI(t)
	own, err := api.CreateEvent(EventInput{CalendarID: calID, Summary: "Mine", DTStartUnix: 1800000000, DTEndUnix: 1800003600})
	if err != nil {
		t.Fatal(err)
	}
	id := mustImport(t, api, calID)
	// Importing again creates nothing and must not take over the record.
	if res, err := api.ImportICS(calID, "again.ics", importTestICS, noProgress); err != nil || res.ID != "" {
		t.Fatalf("second import: %+v, %v", res, err)
	}
	list, err := api.ListICSImports()
	if err != nil || len(list) != 1 || list[0].ID != id || list[0].Events != 3 || list[0].FileName != "waste.ics" || list[0].CalendarName != "Waste" {
		t.Fatalf("list: %+v, %v", list, err)
	}

	steps := 0
	res, err := api.UndoICSImport(id, func(int, int) { steps++ })
	if err != nil || *res != (ICSUndoResult{Total: 3, Removed: 3}) || steps != 3 {
		t.Fatalf("undo: %+v, %v, %d steps", res, err, steps)
	}
	if ev, _ := api.store.GetEvent(own); ev == nil {
		t.Error("an event that was not imported is gone")
	}
	if stored, _ := api.store.listEventSyncStates(calID); len(stored) != 1 {
		t.Errorf("%d events left, want 1", len(stored))
	}
	if list, _ := api.ListICSImports(); len(list) != 0 {
		t.Errorf("undone import still listed: %+v", list)
	}
	if _, err := api.UndoICSImport(id, noProgress); err == nil {
		t.Error("second undo: want an error")
	}
	// The same file can be imported afresh.
	mustImport(t, api, calID)
}

// Events edited after the import stay, in this Aerion or on another device;
// a server that reformats the files does not make them look edited.
func TestUndoICSImport_CalDAVKeepsEdited(t *testing.T) {
	fake := &importServer{bodies: map[string]string{}}
	api, calID, _ := newCalDAVImportAPI(t, fake, SourceTypeCalDAV)
	id := mustImport(t, api, calID)

	for p, body := range fake.bodies {
		body = strings.Replace(body, "VERSION:2.0\r\n", "VERSION:2.0\r\nX-SERVER:1\r\n", 1)
		body = strings.Replace(body, "BEGIN:VEVENT\r\n", "BEGIN:VEVENT\r\nSEQUENCE:0\r\nLAST-MODIFIED:20270102T000000Z\r\n", 1)
		if strings.HasSuffix(p, "/waste2.ics") {
			body = strings.Replace(body, "Kühlgeräte", "Kühlgeräte und Fernseher", 1)
		}
		fake.bodies[p] = body
	}
	res, err := api.UndoICSImport(id, noProgress)
	if err != nil || *res != (ICSUndoResult{Total: 3, Removed: 2, Edited: 1}) {
		t.Fatalf("undo: %+v, %v", res, err)
	}
	if _, ok := fake.bodies["/cal/waste2.ics"]; !ok || len(fake.bodies) != 1 {
		t.Errorf("left on the server: %d", len(fake.bodies))
	}
}

func TestUndoICSImport_Failures(t *testing.T) {
	fake := &importServer{bodies: map[string]string{}}
	api, calID, closeServer := newCalDAVImportAPI(t, fake, SourceTypeCalDAV)
	id := mustImport(t, api, calID)

	fake.status = http.StatusForbidden
	res, err := api.UndoICSImport(id, noProgress)
	if err != nil || res.Removed != 0 || !strings.Contains(res.Error, "403") {
		t.Fatalf("refused: %+v, %v", res, err)
	}
	if list, _ := api.ListICSImports(); len(list) != 1 || list[0].Events != 3 {
		t.Fatalf("after a refusal: %+v", list)
	}

	closeServer()
	if _, err := api.UndoICSImport(id, noProgress); err == nil {
		t.Error("offline: want an error")
	}
	if stored, _ := api.store.listEventSyncStates(calID); len(stored) != 3 {
		t.Errorf("offline: %d events left, want 3", len(stored))
	}
}

func TestUndoICSImport_SeriesWithDeletedOccurrenceStays(t *testing.T) {
	ev := Event{Summary: "S", RRuleText: "FREQ=DAILY", ICSBlob: "BEGIN:VEVENT\r\nEXDATE:20270101T100000Z\r\nEND:VEVENT\r\n"}
	before := icsFingerprint(ev, 0)
	ev.ICSBlob = "BEGIN:VEVENT\r\nEXDATE:20270101T100000Z,20270102T100000Z\r\nEND:VEVENT\r\n"
	if icsFingerprint(ev, 0) == before || icsFingerprint(ev, 1) == icsFingerprint(ev, 0) {
		t.Error("a deleted or changed occurrence does not count as an edit")
	}
}

func TestICSImports_KeepsOnlyTheLast(t *testing.T) {
	api, calID := newLocalImportAPI(t)
	for range icsImportsKept + 2 {
		if _, err := api.beginICSImport(calID, "x"); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := api.store.DB().QueryRow(`SELECT COUNT(*) FROM ics_imports`).Scan(&n); err != nil || n != icsImportsKept {
		t.Errorf("%d records, %v", n, err)
	}
}

package app

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hkdb/aerion/internal/draft"
	"github.com/hkdb/aerion/internal/folder"
	"github.com/hkdb/aerion/internal/imap"
	"github.com/hkdb/aerion/internal/smtp"
)

// The header of a forwarded message names the recipients the way they are
// written in mail, not the way the database stores them.
func TestPrepareReply_ForwardHeader(t *testing.T) {
	for _, tc := range []struct {
		name, to, cc string
		want         []string
		unwanted     string
	}{
		{name: "names", to: `[{"name":"Toni Test","email":"toni@x.test"},{"name":"","email":"b@x.test"}]`, cc: `[{"name":"Mara <M>","email":"mara@x.test"}]`,
			want: []string{"To: Toni Test <toni@x.test>, b@x.test", "Cc: Mara <M> <mara@x.test>"}},
		{name: "comma in name", to: `[{"name":"Kern, Lea","email":"lea@x.test"}]`, want: []string{`To: "Kern, Lea" <lea@x.test>`}},
		{name: "no recipients", to: `[]`, cc: `[]`, unwanted: "To:"},
		{name: "no cc", to: `[{"name":"","email":"b@x.test"}]`, want: []string{"To: b@x.test"}, unwanted: "Cc:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newCryptoApp(t, offline)
			storeSynced(t, a, forwardTestMessage(`<p>Hi</p>`))
			if _, err := a.db.Exec(`UPDATE messages SET to_list = ?, cc_list = ?`, tc.to, tc.cc); err != nil {
				t.Fatal(err)
			}
			for window, msg := range prepareBoth(t, a, "forward") {
				for _, want := range tc.want {
					if !strings.Contains(msg.TextBody, want+"\n") {
						t.Errorf("%s: text has no %q: %q", window, want, msg.TextBody)
					}
					if !strings.Contains(msg.HTMLBody, escapeHTML(want)) {
						t.Errorf("%s: HTML has no %q: %q", window, want, msg.HTMLBody)
					}
				}
				if tc.unwanted != "" && strings.Contains(msg.TextBody+msg.HTMLBody, tc.unwanted) {
					t.Errorf("%s: has %q: %q", window, tc.unwanted, msg.TextBody)
				}
			}
		})
	}
}

// Both windows block remote images unless the user allowed them for everyone
// or for the sender of the original. Their own address does not count.
func TestPrepareReply_RemoteImages(t *testing.T) {
	const image = "https://img.test/a.png?x=1&y=2"
	a := newCryptoApp(t, offline)
	storeSynced(t, a, forwardTestMessage(`<p>Hi</p><img src="https://img.test/a.png?x=1&amp;y=2">`))
	check := func(step string, allowed bool) {
		t.Helper()
		for _, mode := range []string{"reply", "forward"} {
			for window, msg := range prepareBoth(t, a, mode) {
				if strings.Contains(msg.HTMLBody, ` src="https://`) {
					t.Errorf("%s: %s, %s: loads remote images unasked", step, window, mode)
				}
				if !strings.Contains(msg.HTMLBody, `data-original-src="`+escapeHTML(image)+`"`) {
					t.Errorf("%s: %s, %s: address of the image is lost: %s", step, window, mode, msg.HTMLBody)
				}
				if msg.RemoteImagesAllowed != allowed {
					t.Errorf("%s: %s, %s: allowed = %v", step, window, mode, msg.RemoteImagesAllowed)
				}
			}
		}
	}
	check("default", false)
	if err := a.imageAllowlistStore.Add("sender", "a@x.test"); err != nil {
		t.Fatal(err)
	}
	check("own address allowed", false)
	if err := a.imageAllowlistStore.Add("sender", "b@x.test"); err != nil {
		t.Fatal(err)
	}
	check("sender allowed", true)
}

// saveTestDraft stores msg the way the composer does.
func saveTestDraft(t *testing.T, a *App, msg smtp.ComposeMessage) *draft.Draft {
	t.Helper()
	enc, err := a.draftOps.encryptDraftBody("acct", "a@x.test", msg)
	if err != nil {
		t.Fatal(err)
	}
	d, err := a.draftOps.saveDraftToDB("acct", nil, msg, enc)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// openBoth opens a draft in the main window and in the detached composer.
func openBoth(t *testing.T, a *App, d *draft.Draft) (map[string]*smtp.ComposeMessage, map[string]error) {
	t.Helper()
	msgs, errs := map[string]*smtp.ComposeMessage{}, map[string]error{}
	loaded, err := a.GetDraft(d.ID)
	errs["main window"] = err
	if loaded != nil {
		msgs["main window"] = loaded.Message
	}
	c := NewComposerApp(ComposerConfig{AccountID: "acct", DraftID: d.ID})
	c.draftOps, c.composeOps, c.currentDraft = a.draftOps, a.composeOps, d
	msg, err := c.GetDraft()
	errs["detached"] = err
	if msg != nil {
		msgs["detached"] = msg
	}
	return msgs, errs
}

// A draft keeps the real addresses of the images it quotes. Opening it must not
// load them either, except for what the user put there: the own signature.
func TestGetDraft_RemoteImages(t *testing.T) {
	a := newCryptoApp(t, offline)
	storeSynced(t, a, forwardTestMessage(`<p>Hi</p>`))
	if _, err := a.db.Exec(`INSERT INTO identities (id, account_id, email, name, signature_html) VALUES ('i1', 'acct', 'a@x.test', 'A', ?)`,
		`<img src="https://own.test/logo.png?a=1&amp;b=2">`); err != nil {
		t.Fatal(err)
	}
	d := saveTestDraft(t, a, smtp.ComposeMessage{InReplyTo: "<m1@x.test>",
		HTMLBody: `<p>Hi</p><img src="https://own.test/logo.png?a=1&amp;b=2"><img src="https://img.test/a.png?x=1&amp;y=2">`})

	for _, allowed := range []bool{false, true} {
		msgs, errs := openBoth(t, a, d)
		for window, msg := range msgs {
			if errs[window] != nil {
				t.Fatal(errs[window])
			}
			if !strings.Contains(msg.HTMLBody, ` src="https://own.test/logo.png?a=1&amp;b=2"`) {
				t.Errorf("%s: blocks the own signature: %s", window, msg.HTMLBody)
			}
			if strings.Contains(msg.HTMLBody, ` src="https://img.test`) || !strings.Contains(msg.HTMLBody, `data-original-src="https://img.test/a.png?x=1&amp;y=2"`) {
				t.Errorf("%s: loads the quoted image unasked, or lost it: %s", window, msg.HTMLBody)
			}
			if msg.RemoteImagesAllowed != allowed {
				t.Errorf("%s: allowed = %v, want %v", window, msg.RemoteImagesAllowed, allowed)
			}
		}
		if err := a.imageAllowlistStore.Add("domain", "x.test"); err != nil {
			t.Fatal(err)
		}
	}
}

// A draft that cannot be decrypted is an error. Opened empty, the next save
// would replace its content, and a pending upload the copy on the server.
func TestDraft_CannotDecrypt(t *testing.T) {
	for _, kind := range cryptoKinds {
		t.Run(kind.name, func(t *testing.T) {
			config := serveInbox(t, forwardTestMessage(`<p>Hi</p>`))
			connections := 0
			a := newCryptoApp(t, func(string) (*imap.ClientConfig, error) { connections++; return config, nil })
			if err := a.folderStore.Create(&folder.Folder{ID: "f-drafts", AccountID: "acct", Name: "Drafts", Path: "Drafts", Type: folder.TypeDrafts}); err != nil {
				t.Fatal(err)
			}
			d := saveTestDraft(t, a, smtp.ComposeMessage{HTMLBody: "<p>Secret text</p>",
				EncryptMessage: kind.name == "S/MIME", PGPEncryptMessage: kind.name == "PGP"})
			msgs, errs := openBoth(t, a, d)
			for _, window := range []string{"main window", "detached"} {
				if errs[window] != nil || !strings.Contains(msgs[window].HTMLBody, "Secret text") {
					t.Errorf("%s: with the key: %v", window, errs[window])
				}
			}

			if _, err := a.db.Exec(kind.removeKeys); err != nil {
				t.Fatal(err)
			}
			_, errs = openBoth(t, a, d)
			for window, err := range errs {
				if !errors.Is(err, errDraftNotDecrypted) {
					t.Errorf("%s: without the key: %v", window, err)
				}
			}
			if err := a.SyncPendingDrafts("acct"); err != nil {
				t.Fatal(err)
			}
			if connections != 0 {
				t.Error("an unreadable draft was uploaded")
			}
			row, err := a.draftStore.Get(d.ID)
			if err != nil || len(row.EncryptedBody)+len(row.PGPEncryptedBody) == 0 {
				t.Errorf("the content of the draft is gone: %v", err)
			}
		})
	}
}

// Closing the detached composer waits for the upload of the draft, but not
// forever.
func TestWaitForDraftSync(t *testing.T) {
	c := NewComposerApp(ComposerConfig{})
	if !c.waitForDraftSync(0) {
		t.Error("waits without an upload")
	}
	done := make(chan struct{})
	c.draftSyncDone = done
	if c.waitForDraftSync(time.Millisecond) {
		t.Error("does not notice that the upload takes too long")
	}
	time.AfterFunc(20*time.Millisecond, func() { close(done) })
	if !c.waitForDraftSync(10 * time.Second) {
		t.Error("does not wait for the upload")
	}
}

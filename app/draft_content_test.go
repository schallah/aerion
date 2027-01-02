package app

import (
	"errors"
	"strings"
	"testing"

	"github.com/hkdb/aerion/internal/account"
	"github.com/hkdb/aerion/internal/message"
	"github.com/hkdb/aerion/internal/smtp"
)

// A draft that only exists on the server must come back complete: the next
// save replaces the server copy, so whatever is missing here is gone.
func TestResolveDraftForEditKeepsContent(t *testing.T) {
	ops, drafts, _ := newResolveOps(t)
	if _, err := ops.accountStore.CreateIdentity("acct", &account.IdentityConfig{Name: "Shop", Email: "shop@x.test"}); err != nil {
		t.Fatal(err)
	}
	m := &message.Message{ID: "m-full", AccountID: "acct", FolderID: drafts.ID, UID: 7, MessageID: "m-full@x.test", IsDraft: true,
		Subject: "Re: hello", FromEmail: "Shop@x.test", InReplyTo: "parent@x.test", References: `["root@x.test","parent@x.test"]`}
	if err := ops.messageStore.Create(m); err != nil {
		t.Fatal(err)
	}
	load := func(msg *message.Message) (*message.Message, []smtp.Attachment, error) {
		msg.BodyHTML = `<p>Hi<img src="cid:logo"></p>`
		return msg, []smtp.Attachment{
			{Filename: "logo.png", ContentType: "image/png", ContentID: "logo", Inline: true, Content: []byte("PNG")},
			{Filename: "offer.pdf", ContentType: "application/pdf", Content: []byte("PDF")},
		}, nil
	}
	d, err := ops.resolveDraftForEdit(m.ID, load)
	if err != nil || d == nil {
		t.Fatalf("resolve: %v, %v", d, err)
	}
	stored, err := ops.draftStore.Get(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	cm, err := ops.toComposeMessage(stored)
	if err != nil {
		t.Fatal(err)
	}
	if len(cm.Attachments) != 2 || string(cm.Attachments[0].Content) != "PNG" || !cm.Attachments[0].Inline || string(cm.Attachments[1].Content) != "PDF" {
		t.Errorf("attachments = %+v", cm.Attachments)
	}
	if cm.From.Address != "shop@x.test" {
		t.Errorf("sender = %q", cm.From.Address)
	}
	if got := strings.Join(cm.References, " "); got != "<root@x.test> <parent@x.test>" {
		t.Errorf("references = %q", got)
	}
	// Without the brackets servers don't parse it, and the draft leaves its thread
	if cm.InReplyTo != "<parent@x.test>" {
		t.Errorf("in-reply-to = %q", cm.InReplyTo)
	}
}

func TestResolveDraftForEditFailsInsteadOfLosingContent(t *testing.T) {
	ops, drafts, _ := newResolveOps(t)
	m := seedMessage(t, ops, "m-offline", drafts.ID, 8)
	_, err := ops.resolveDraftForEdit(m.ID, func(*message.Message) (*message.Message, []smtp.Attachment, error) {
		return nil, nil, errors.New("offline")
	})
	if err == nil {
		t.Fatal("an incomplete draft must not open for editing")
	}
	if d, _ := ops.draftStore.GetByIMAPUID(drafts.ID, m.UID); d != nil {
		t.Fatal("incomplete local row was created")
	}
}

func TestExtractDraftAttachments(t *testing.T) {
	raw := strings.ReplaceAll(`MIME-Version: 1.0
Content-Type: multipart/related; boundary=B

--B
Content-Type: text/html

<img src="cid:logo">
--B
Content-Type: image/png; name=logo.png
Content-ID: <logo>
Content-Disposition: inline; filename=logo.png
Content-Transfer-Encoding: base64

UE5H
--B
Content-Type: image/png; name=loose.png
Content-ID: <loose>
Content-Disposition: inline; filename=loose.png
Content-Transfer-Encoding: base64

TE9P
--B--
`, "\n", "\r\n")
	stored := []*message.Attachment{
		{Filename: "logo.png", ContentType: "image/png", ContentID: "logo", IsInline: true},
		{Filename: "loose.png", ContentType: "image/png", ContentID: "loose", IsInline: true},
	}
	got, err := extractDraftAttachments([]byte(raw), stored, `<img src="cid:logo">`)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || string(got[0].Content) != "PNG" || !got[0].Inline || got[0].ContentID != "logo" {
		t.Fatalf("embedded image = %+v", got)
	}
	if string(got[1].Content) != "LOO" || got[1].Inline {
		t.Fatalf("image the body doesn't show must become a regular attachment: %+v", got[1])
	}
	if _, err := extractDraftAttachments([]byte(raw), []*message.Attachment{{Filename: "missing.pdf"}}, ""); err == nil {
		t.Fatal("a missing attachment must be an error")
	}
}

func TestIsEncryptedMessage(t *testing.T) {
	for header, want := range map[string]bool{
		`multipart/encrypted; protocol="application/pgp-encrypted"; boundary=B`: true,
		`application/pkcs7-mime; smime-type=enveloped-data; name=smime.p7m`:     true,
		`text/plain; charset=utf-8`:   false,
		`multipart/mixed; boundary=B`: false,
	} {
		if got := isEncryptedMessage([]byte("Content-Type: " + header + "\r\n\r\nx")); got != want {
			t.Errorf("%s: %v, want %v", header, got, want)
		}
	}
}

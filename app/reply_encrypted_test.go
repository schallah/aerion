package app

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/hkdb/aerion/internal/credentials"
	"github.com/hkdb/aerion/internal/draft"
	"github.com/hkdb/aerion/internal/folder"
	"github.com/hkdb/aerion/internal/imap"
	"github.com/hkdb/aerion/internal/pgp"
	"github.com/hkdb/aerion/internal/smime"
	"github.com/hkdb/aerion/internal/smtp"
	"github.com/rs/zerolog"
	"github.com/zalando/go-keyring"
)

func offline(string) (*imap.ClientConfig, error) { return nil, errors.New("offline") }

// newCryptoApp returns an App whose account has an S/MIME certificate and a
// PGP key.
func newCryptoApp(t *testing.T, connect func(string) (*imap.ClientConfig, error)) *App {
	t.Helper()
	keyring.MockInit() // never the keyring of the desktop
	a := newComposeApp(t, connect)
	log := zerolog.Nop()
	credStore, err := credentials.NewStore(a.db.DB, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a.credStore = credStore
	a.smimeStore = smime.NewStore(a.db.DB, log)
	a.smimeSigner = smime.NewSigner(a.smimeStore, credStore, log)
	a.smimeVerifier = smime.NewVerifier(a.smimeStore, log)
	a.smimeEncryptor = smime.NewEncryptor(a.smimeStore, credStore, log)
	a.smimeDecryptor = smime.NewDecryptor(a.smimeStore, credStore, log)
	a.pgpStore = pgp.NewStore(a.db.DB, log)
	a.pgpSigner = pgp.NewSigner(a.pgpStore, credStore, log)
	a.pgpVerifier = pgp.NewVerifier(a.pgpStore, log)
	a.pgpEncryptor = pgp.NewEncryptor(a.pgpStore, credStore, log)
	a.pgpDecryptor = pgp.NewDecryptor(a.pgpStore, credStore, log)
	a.syncEngine.SetSMIMEVerifier(a.smimeVerifier)
	a.syncEngine.SetPGPVerifier(a.pgpVerifier)
	a.draftStore = draft.NewStore(a.db)
	a.draftOps = draftOps{
		accountStore: a.accountStore, folderStore: a.folderStore, messageStore: a.messageStore, draftStore: a.draftStore, imapPool: a.imapPool,
		smimeSigner: a.smimeSigner, smimeEncryptor: a.smimeEncryptor, smimeDecryptor: a.smimeDecryptor,
		pgpSigner: a.pgpSigner, pgpEncryptor: a.pgpEncryptor, pgpDecryptor: a.pgpDecryptor,
	}
	a.composeOps = composeOps{
		accountStore: a.accountStore, messageStore: a.messageStore, attachmentStore: a.attachmentStore, syncEngine: a.syncEngine,
		smimeDecryptor: a.smimeDecryptor, smimeVerifier: a.smimeVerifier, pgpDecryptor: a.pgpDecryptor, pgpVerifier: a.pgpVerifier,
		settingsStore: a.settingsStore, imageAllowlistStore: a.imageAllowlistStore,
	}

	addTestCertificate(t, a, "a@x.test")
	addTestPGPKey(t, a, "a@x.test")
	return a
}

func addTestCertificate(t *testing.T, a *App, address string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "A"}, EmailAddresses: []string{address},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageEmailProtection},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})
	certPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	if _, err := a.storeSMIMECert("acct", keyPEM, certPEM, &smime.Certificate{
		ID: "cert-" + address, Email: address, Subject: "A", Issuer: "A", SerialNumber: "1", Fingerprint: address,
		NotBefore: template.NotBefore, NotAfter: template.NotAfter, CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
}

func addTestPGPKey(t *testing.T, a *App, address string) {
	t.Helper()
	entity, err := openpgp.NewEntity("A", "", address, nil)
	if err != nil {
		t.Fatal(err)
	}
	armored, err := pgp.ArmorPrivateKey(entity)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "key.asc")
	if err := os.WriteFile(file, []byte(armored), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ImportPGPKeyFromPath("acct", file, ""); err != nil {
		t.Fatal(err)
	}
}

// cryptoKind is one of the two ways to encrypt a message.
type cryptoKind struct {
	name string
	// encrypt signs and encrypts raw the way a sent message is.
	encrypt func(t *testing.T, a *App, raw []byte) []byte
	// requested reports whether the message asks for this encryption, and for
	// no other.
	requested func(msg *smtp.ComposeMessage) bool
	// removeKeys makes the account unable to decrypt.
	removeKeys string
}

var cryptoKinds = []cryptoKind{
	{
		name: "S/MIME",
		encrypt: func(t *testing.T, a *App, raw []byte) []byte {
			signed, err := a.smimeSigner.SignMessage("acct", "a@x.test", raw)
			if err != nil {
				t.Fatal(err)
			}
			encrypted, err := a.smimeEncryptor.EncryptMessageToSelf("acct", "a@x.test", signed)
			if err != nil {
				t.Fatal(err)
			}
			return encrypted
		},
		requested:  func(msg *smtp.ComposeMessage) bool { return msg.EncryptMessage && !msg.PGPEncryptMessage },
		removeKeys: "DELETE FROM smime_certificates",
	},
	{
		name: "PGP",
		encrypt: func(t *testing.T, a *App, raw []byte) []byte {
			signed, err := a.pgpSigner.SignMessage("acct", "a@x.test", raw, true)
			if err != nil {
				t.Fatal(err)
			}
			encrypted, err := a.pgpEncryptor.EncryptMessage("acct", "a@x.test", []string{"a@x.test"}, signed)
			if err != nil {
				t.Fatal(err)
			}
			return encrypted
		},
		requested:  func(msg *smtp.ComposeMessage) bool { return msg.PGPEncryptMessage && !msg.EncryptMessage },
		removeKeys: "DELETE FROM pgp_keys",
	},
}

// prepareBoth prepares "m1" in the main window and in the detached composer.
func prepareBoth(t *testing.T, a *App, mode string) map[string]*smtp.ComposeMessage {
	t.Helper()
	msg, err := a.PrepareReply("m1", mode)
	if err != nil {
		t.Fatalf("PrepareReply: %v", err)
	}
	return map[string]*smtp.ComposeMessage{"main window": msg, "detached": prepareDetached(t, a, mode)}
}

// Replying to and forwarding an encrypted message takes its text and
// attachments along and asks for the same encryption.
func TestPrepareReply_Encrypted(t *testing.T) {
	large := "large pdf" + strings.Repeat("x", 5*1024*1024)
	raw := forwardTestMessage(`<p>Secret text</p><img src="cid:logo@x"><img src="https://tracker.test/pixel.png">`,
		mimePart("image/png", "inline", "logo.png", "logo@x", "logo"),
		mimePart("application/pdf", "attachment", "outlook.pdf", "outlook@x", "outlook"),
		mimePart("application/pdf", "attachment", "terms.pdf", "", "terms A"),
		mimePart("application/pdf", "attachment", "terms.pdf", "", "terms B"),
		mimePart("application/pdf", "attachment", "large.pdf", "", large),
	)
	for _, kind := range cryptoKinds {
		t.Run(kind.name, func(t *testing.T) {
			a := newCryptoApp(t, offline)
			storeSynced(t, a, kind.encrypt(t, a, raw))

			for _, mode := range []string{"reply", "reply-all", "forward"} {
				want := []string{"logo.png cid:logo@x logo 4"}
				if mode == "forward" {
					want = append(want, "outlook.pdf file outlook 7", "terms.pdf file terms A 7", "terms.pdf file terms B 7",
						"large.pdf file large pdfxxx 5242889")
				}
				for window, msg := range prepareBoth(t, a, mode) {
					if !strings.Contains(msg.HTMLBody, "Secret text") || !strings.Contains(msg.TextBody, "Secret text") {
						t.Errorf("%s, %s: original text is missing", window, mode)
					}
					if strings.Contains(msg.HTMLBody, ` src="https://`) {
						t.Errorf("%s, %s: loads remote images of an encrypted message", window, mode)
					}
					if !kind.requested(msg) {
						t.Errorf("%s, %s: S/MIME = %v, PGP = %v", window, mode, msg.EncryptMessage, msg.PGPEncryptMessage)
					}
					if msg.OriginalNotDecrypted || msg.AttachmentsIncomplete {
						t.Errorf("%s, %s: reports missing content", window, mode)
					}
					compareAttachments(t, describe(t, msg.Attachments), want...)
				}
			}

			// The text must not stay behind in the database
			stored, err := a.messageStore.Get("m1")
			if err != nil || stored.BodyHTML != "" || stored.BodyText != "" {
				t.Errorf("stored message has text %q %q, err %v", stored.BodyHTML, stored.BodyText, err)
			}
		})
	}
}

// Encrypted mail is often plain text only. The rich text editor needs it too.
func TestPrepareReply_EncryptedPlainText(t *testing.T) {
	raw := []byte("From: b@x.test\r\nTo: a@x.test\r\nSubject: Files\r\nMIME-Version: 1.0\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n\r\nSecret <text>\r\nline two\r\n")
	for _, kind := range cryptoKinds {
		t.Run(kind.name, func(t *testing.T) {
			a := newCryptoApp(t, offline)
			storeSynced(t, a, kind.encrypt(t, a, raw))
			for window, msg := range prepareBoth(t, a, "reply") {
				if !strings.Contains(msg.HTMLBody, "Secret &lt;text&gt;") || !strings.Contains(msg.TextBody, "> Secret <text>") {
					t.Errorf("%s: original text is missing: %q / %q", window, msg.HTMLBody, msg.TextBody)
				}
			}
		})
	}
}

// Without the key the draft says that the original is missing. There is
// nothing secret in it then, so it does not ask for encryption.
func TestPrepareReply_CannotDecrypt(t *testing.T) {
	raw := forwardTestMessage(`<p>Secret text</p>`, mimePart("application/pdf", "attachment", "a.pdf", "", "a"))
	for _, kind := range cryptoKinds {
		t.Run(kind.name, func(t *testing.T) {
			a := newCryptoApp(t, offline)
			storeSynced(t, a, kind.encrypt(t, a, raw))
			if _, err := a.db.Exec(kind.removeKeys); err != nil {
				t.Fatal(err)
			}
			for _, mode := range []string{"reply", "forward"} {
				for window, msg := range prepareBoth(t, a, mode) {
					if !msg.OriginalNotDecrypted {
						t.Errorf("%s, %s: does not say that the original could not be decrypted", window, mode)
					}
					if msg.EncryptMessage || msg.PGPEncryptMessage || len(msg.Attachments) > 0 {
						t.Errorf("%s, %s: unexpected encryption or attachments", window, mode)
					}
				}
			}
		})
	}
}

// A message whose text was not synced yet is fetched when it is answered. It
// has to be known as encrypted afterwards.
func TestPrepareReply_EncryptedNotFetchedYet(t *testing.T) {
	raw := forwardTestMessage(`<p>Secret text</p>`, mimePart("application/pdf", "attachment", "a.pdf", "", "a"))
	for _, kind := range cryptoKinds {
		for _, window := range []string{"main window", "detached"} {
			t.Run(kind.name+" "+window, func(t *testing.T) {
				var config *imap.ClientConfig
				a := newCryptoApp(t, func(string) (*imap.ClientConfig, error) { return config, nil })
				encrypted := kind.encrypt(t, a, raw)
				config = serveInbox(t, encrypted)
				storeSynced(t, a, encrypted)
				if _, err := a.db.Exec(`UPDATE messages SET body_fetched = 0, smime_raw_body = NULL, smime_encrypted = 0,
					pgp_raw_body = NULL, pgp_encrypted = 0`); err != nil {
					t.Fatal(err)
				}

				var msg *smtp.ComposeMessage
				if window == "detached" {
					msg = prepareDetached(t, a, "forward")
				} else {
					msg = prepareBoth(t, a, "forward")[window]
				}
				if !strings.Contains(msg.HTMLBody, "Secret text") || !kind.requested(msg) {
					t.Errorf("text or encryption is missing: %q", msg.HTMLBody)
				}
				compareAttachments(t, describe(t, msg.Attachments), "a.pdf file a 1")
			})
		}
	}
}

// The draft of such a reply is stored and uploaded encrypted only, and opens
// again with its content.
func TestEncryptedReplyDraftStaysEncrypted(t *testing.T) {
	raw := forwardTestMessage(`<p>Secret text</p>`, mimePart("application/pdf", "attachment", "a.pdf", "", "Secret file"))
	for _, kind := range cryptoKinds {
		t.Run(kind.name, func(t *testing.T) {
			config := serveInbox(t, raw)
			a := newCryptoApp(t, func(string) (*imap.ClientConfig, error) { return config, nil })
			if err := a.folderStore.Create(&folder.Folder{ID: "f-drafts", AccountID: "acct", Name: "Drafts", Path: "Drafts", Type: folder.TypeDrafts}); err != nil {
				t.Fatal(err)
			}
			// The original went to an alias with keys of its own
			if _, err := a.db.Exec(`INSERT INTO identities (id, account_id, email, name) VALUES ('alias', 'acct', 'alias@x.test', 'A')`); err != nil {
				t.Fatal(err)
			}
			addTestCertificate(t, a, "alias@x.test")
			addTestPGPKey(t, a, "alias@x.test")
			storeSynced(t, a, kind.encrypt(t, a, raw))
			msg, err := a.PrepareReply("m1", "forward")
			if err != nil {
				t.Fatal(err)
			}
			msg.From.Address = "alias@x.test"

			ops := &a.draftOps
			enc, err := ops.encryptDraftBody("acct", msg.From.Address, *msg)
			if err != nil {
				t.Fatal(err)
			}
			saved, err := ops.saveDraftToDB("acct", nil, *msg, enc)
			if err != nil {
				t.Fatal(err)
			}
			row, err := a.draftStore.Get(saved.ID)
			if err != nil {
				t.Fatal(err)
			}
			if row.BodyHTML != "" || row.BodyText != "" || len(row.AttachmentsData) > 0 {
				t.Errorf("draft has readable content: %q %q %q", row.BodyHTML, row.BodyText, row.AttachmentsData)
			}
			reopened, err := ops.toComposeMessage(row)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(reopened.HTMLBody, "Secret text") || !kind.requested(reopened) {
				t.Errorf("reopened draft lost its text or encryption: %q", reopened.HTMLBody)
			}
			compareAttachments(t, describe(t, reopened.Attachments), "a.pdf file Secret file 11")

			var status draft.SyncStatus
			var uid uint32
			upload := func() {
				ops.syncToIMAP(a.ctx, saved, *msg, func(s draft.SyncStatus, u uint32, _ string) { status, uid = s, u })
			}
			upload()
			if status != draft.SyncStatusSynced {
				t.Fatalf("draft upload: status %q", status)
			}
			uploaded, err := a.syncEngine.FetchRawMessage(a.ctx, "acct", "f-drafts", uid)
			if err != nil {
				t.Fatal(err)
			}
			parsed := a.syncEngine.ParseDecryptedBody(uploaded, "")
			if !parsed.SMIMEEncrypted && !parsed.PGPEncrypted {
				t.Error("the server copy is not encrypted")
			}

			// Without the keys nothing is uploaded rather than readable text
			if _, err := a.db.Exec(kind.removeKeys); err != nil {
				t.Fatal(err)
			}
			if upload(); status != draft.SyncStatusFailed {
				t.Errorf("upload without keys: status %q", status)
			}
		})
	}
}

// What the message asks for is not encrypted a second time by an "always"
// policy for the other method, and "always" never turns into no encryption.
func TestEncryptionSteps(t *testing.T) {
	for _, tc := range []struct {
		smime, pgp, smimeAlways, pgpAlways bool
		wantSMIME, wantPGP                 bool
	}{
		{},
		{smime: true, wantSMIME: true},
		{pgp: true, wantPGP: true},
		{smimeAlways: true, wantSMIME: true},
		{pgpAlways: true, wantPGP: true},
		{pgp: true, smimeAlways: true, wantPGP: true},
		{smime: true, pgpAlways: true, wantSMIME: true},
	} {
		msg := &smtp.ComposeMessage{EncryptMessage: tc.smime, PGPEncryptMessage: tc.pgp}
		if gotSMIME, gotPGP := encryptionSteps(msg, tc.smimeAlways, tc.pgpAlways); gotSMIME != tc.wantSMIME || gotPGP != tc.wantPGP {
			t.Errorf("%+v: S/MIME = %v, PGP = %v", tc, gotSMIME, gotPGP)
		}
	}
}

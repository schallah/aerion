package app

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/hkdb/aerion/internal/database"
	"github.com/hkdb/aerion/internal/folder"
	"github.com/hkdb/aerion/internal/message"
	"github.com/hkdb/aerion/internal/thumbnail"
)

// TestMain lets the test binary act as the PDF preview process, as main does.
func TestMain(m *testing.M) {
	thumbnail.RunWorker()
	os.Exit(m.Run())
}

// tinyPDF has one page of 200x100 points.
const tinyPDF = `%PDF-1.7
1 0 obj
<< /Type /Catalog /Pages 2 0 R >>
endobj
2 0 obj
<< /Type /Pages /Kids [3 0 R] /Count 1 >>
endobj
3 0 obj
<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 100] >>
endobj
trailer
<< /Root 1 0 R >>
%%EOF
`

type mailPart struct {
	name, contentType string
	content           []byte
}

func rawMail(parts ...mailPart) []byte {
	var b strings.Builder
	b.WriteString("From: a@x.test\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=BB\r\n\r\n")
	b.WriteString("--BB\r\nContent-Type: text/plain\r\n\r\nhello\r\n")
	for _, p := range parts {
		fmt.Fprintf(&b, "--BB\r\nContent-Type: %s\r\nContent-Disposition: attachment; filename=%q\r\nContent-Transfer-Encoding: base64\r\n\r\n%s\r\n",
			p.contentType, p.name, base64.StdEncoding.EncodeToString(p.content))
	}
	b.WriteString("--BB--\r\n")
	return []byte(b.String())
}

func pngOf(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	img.SetRGBA(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// thumbSize decodes a data URL as the UI would and returns the image size.
func thumbSize(t *testing.T, dataURL string) image.Point {
	t.Helper()
	_, encoded, ok := strings.Cut(dataURL, ";base64,")
	if !ok || !strings.HasPrefix(dataURL, "data:image/") {
		t.Fatalf("not an image data URL: %.40q", dataURL)
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	return image.Pt(cfg.Width, cfg.Height)
}

type thumbnailFixture struct {
	*attachmentThumbnailer
	db      *database.DB
	raw     []byte // what the mail server would return
	err     error
	fetches int
}

// newThumbnailFixture stores message "m1" with the given parts as attachments
// "att-0", "att-1", ... and serves it from a fake mail server.
func newThumbnailFixture(t *testing.T, parts ...mailPart) *thumbnailFixture {
	t.Helper()
	db, err := database.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("database.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if _, err := db.Exec(
		`INSERT INTO accounts (id, name, email, imap_host, smtp_host, username) VALUES ('acct', 'A', 'a@x.test', 'imap', 'smtp', 'a')`,
	); err != nil {
		t.Fatalf("seed account: %v", err)
	}
	if err := folder.NewStore(db).Create(&folder.Folder{ID: "f", AccountID: "acct", Name: "INBOX", Path: "INBOX", Type: folder.TypeInbox}); err != nil {
		t.Fatalf("seed folder: %v", err)
	}

	f := &thumbnailFixture{db: db, raw: rawMail(parts...)}
	f.attachmentThumbnailer = &attachmentThumbnailer{
		attachments: message.NewAttachmentStore(db),
		messages:    message.NewStore(db),
		fetchRaw: func(*message.Message) ([]byte, error) {
			f.fetches++
			return f.raw, f.err
		},
		fetchMu: &sync.Mutex{},
	}
	if err := f.messages.Create(&message.Message{ID: "m1", AccountID: "acct", FolderID: "f", UID: 7, Size: len(f.raw)}); err != nil {
		t.Fatalf("seed message: %v", err)
	}
	for i, p := range parts {
		if err := f.attachments.Create(&message.Attachment{
			ID: fmt.Sprintf("att-%d", i), MessageID: "m1", Filename: p.name, ContentType: p.contentType, Size: len(p.content),
		}); err != nil {
			t.Fatalf("seed attachment: %v", err)
		}
	}
	return f
}

func (f *thumbnailFixture) get(t *testing.T) map[string]string {
	t.Helper()
	thumbs, err := f.forMessage("m1")
	if err != nil {
		t.Fatalf("forMessage: %v", err)
	}
	return thumbs
}

// TestThumbnailsFetchedOnce: one fetch serves all images of a message and the
// outcome is kept, also for files that turn out not to be images.
func TestThumbnailsFetchedOnce(t *testing.T) {
	f := newThumbnailFixture(t,
		mailPart{"a.png", "image/png", pngOf(t, 320, 160)},
		mailPart{"really-a-png.jpg", "image/jpeg", pngOf(t, 100, 100)},
		mailPart{"no-type.png", "application/octet-stream", pngOf(t, 50, 50)},
		mailPart{"really-a-pdf.jpg", "image/jpeg", []byte("%PDF-1.7 not an image")},
		mailPart{"really-svg.png", "image/png", []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)},
		mailPart{"offer.pdf", "application/pdf", []byte(tinyPDF)},
		mailPart{"broken.pdf", "application/pdf", []byte("%PDF-1.7")},
		mailPart{"letter.docx", "application/msword", []byte("PK")},
	)
	for range 2 {
		thumbs := f.get(t)
		if len(thumbs) != 4 {
			t.Fatalf("%d previews, want 4: %v", len(thumbs), thumbs)
		}
		if got := thumbSize(t, thumbs["att-0"]); got != image.Pt(160, 80) {
			t.Errorf("a.png: %v, want 160x80", got)
		}
		if got := thumbSize(t, thumbs["att-1"]); got != image.Pt(100, 100) {
			t.Errorf("really-a-png.jpg: %v, want 100x100", got)
		}
		if got := thumbSize(t, thumbs["att-2"]); got != image.Pt(50, 50) {
			t.Errorf("no-type.png: %v, want 50x50", got)
		}
		if got := thumbSize(t, thumbs["att-5"]); got != image.Pt(160, 80) {
			t.Errorf("offer.pdf: %v, want 160x80", got)
		}
	}
	if f.fetches != 1 {
		t.Errorf("%d fetches, want 1", f.fetches)
	}
}

func TestThumbnailsWithoutFetch(t *testing.T) {
	img := pngOf(t, 50, 50)

	t.Run("other files", func(t *testing.T) {
		f := newThumbnailFixture(t, mailPart{"letter.docx", "application/msword", []byte("PK")})
		if thumbs := f.get(t); len(thumbs) != 0 || f.fetches != 0 {
			t.Errorf("%d previews, %d fetches, want none", len(thumbs), f.fetches)
		}
	})
	t.Run("opened before", func(t *testing.T) {
		f := newThumbnailFixture(t, mailPart{"a.png", "image/png", img})
		path := filepath.Join(t.TempDir(), "a.png")
		if err := os.WriteFile(path, img, 0600); err != nil {
			t.Fatal(err)
		}
		if err := f.attachments.UpdateLocalPath("att-0", path); err != nil {
			t.Fatal(err)
		}
		if thumbs := f.get(t); len(thumbs) != 1 || f.fetches != 0 {
			t.Errorf("%d previews, %d fetches, want 1 and 0", len(thumbs), f.fetches)
		}
	})
	t.Run("inline", func(t *testing.T) {
		f := newThumbnailFixture(t)
		if err := f.attachments.Create(&message.Attachment{
			ID: "inline", MessageID: "m1", Filename: "logo.png", ContentType: "image/png", ContentID: "c1", IsInline: true, Size: len(img), Content: img,
		}); err != nil {
			t.Fatal(err)
		}
		if thumbs := f.get(t); len(thumbs) != 1 || f.fetches != 0 {
			t.Errorf("%d previews, %d fetches, want 1 and 0", len(thumbs), f.fetches)
		}
	})
	for name, update := range map[string]string{
		"large message":     fmt.Sprintf("UPDATE messages SET size = %d", maxThumbnailFetchSize+1),
		"large attachment":  fmt.Sprintf("UPDATE attachments SET size = %d", thumbnail.MaxInputBytes+1),
		"encrypted message": "UPDATE messages SET pgp_raw_body = x'00', pgp_encrypted = 1",
	} {
		t.Run(name, func(t *testing.T) {
			f := newThumbnailFixture(t, mailPart{"a.png", "image/png", img})
			if _, err := f.db.Exec(update); err != nil {
				t.Fatal(err)
			}
			if thumbs := f.get(t); len(thumbs) != 0 || f.fetches != 0 {
				t.Errorf("%d previews, %d fetches, want none", len(thumbs), f.fetches)
			}
		})
	}
}

// TestThumbnailsRetryAfterFailedFetch: being offline must not leave the
// message without previews for good.
func TestThumbnailsRetryAfterFailedFetch(t *testing.T) {
	f := newThumbnailFixture(t, mailPart{"a.png", "image/png", pngOf(t, 50, 50)})
	f.err = errors.New("offline")
	if thumbs := f.get(t); len(thumbs) != 0 {
		t.Fatalf("previews without a server: %v", thumbs)
	}
	f.err = nil
	if thumbs := f.get(t); len(thumbs) != 1 {
		t.Fatalf("%d previews after the server is back, want 1", len(thumbs))
	}
}

// TestThumbnailsSameName: the content lookup goes by name, so a second file
// of the same name must not get the first one's preview.
func TestThumbnailsSameName(t *testing.T) {
	f := newThumbnailFixture(t,
		mailPart{"image.png", "image/png", pngOf(t, 100, 50)},
		mailPart{"image.png", "image/png", pngOf(t, 50, 100)},
	)
	thumbs := f.get(t)
	if got, ok := thumbs["att-1"]; ok && thumbSize(t, got) != image.Pt(50, 100) {
		t.Error("second image shows the preview of the first")
	}
	if got, ok := thumbs["att-0"]; ok && thumbSize(t, got) != image.Pt(100, 50) {
		t.Error("first image shows the preview of the second")
	}
}

// TestThumbnailsPasswordPDF: only a PDF that needs a password to open is
// reported as locked, and it stays so without fetching it again.
func TestThumbnailsPasswordPDF(t *testing.T) {
	read := func(name string) []byte {
		raw, err := os.ReadFile("../internal/thumbnail/testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	parts := []mailPart{
		{"password.pdf", "application/pdf", read("password.pdf")},
		{"no-copying.pdf", "application/pdf", read("no-copying.pdf")},
		{"broken.pdf", "application/pdf", []byte("%PDF-1.7")},
	}
	check := func(locked, restricted, broken string) {
		t.Helper()
		if locked != thumbnailLocked {
			t.Errorf("password.pdf: %.40q, want locked", locked)
		}
		if !strings.HasPrefix(restricted, "data:image/") {
			t.Errorf("no-copying.pdf: %.40q, want a preview", restricted)
		}
		if broken != "" {
			t.Errorf("broken.pdf: %.40q, want nothing", broken)
		}
	}

	f := newThumbnailFixture(t, parts...)
	for range 2 {
		thumbs := f.get(t)
		check(thumbs["att-0"], thumbs["att-1"], thumbs["att-2"])
	}
	if f.fetches != 1 {
		t.Errorf("%d fetches, want 1", f.fetches)
	}

	// The same inside an encrypted message
	var listed []*message.Attachment
	for i, p := range parts {
		listed = append(listed, &message.Attachment{ID: fmt.Sprint(i), Filename: p.name, ContentType: p.contentType, Size: len(p.content)})
	}
	got := thumbnailsFromRaw(rawMail(parts...), listed)
	check(got[0], got[1], got[2])
}

// TestThumbnailsFromRaw covers decrypted messages: previews follow the order
// of the attachment list.
func TestThumbnailsFromRaw(t *testing.T) {
	doc, img := []byte("PK"), pngOf(t, 50, 50)
	raw := rawMail(mailPart{"letter.docx", "application/msword", doc}, mailPart{"a.png", "image/png", img})
	got := thumbnailsFromRaw(raw, []*message.Attachment{
		{ID: "1", Filename: "letter.docx", ContentType: "application/msword", Size: len(doc)},
		{ID: "2", Filename: "a.png", ContentType: "image/png", Size: len(img)},
	})
	if len(got) != 2 || got[0] != "" || thumbSize(t, got[1]) != image.Pt(50, 50) {
		t.Errorf("got %.60q", got)
	}
}

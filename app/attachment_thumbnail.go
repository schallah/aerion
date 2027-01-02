package app

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/hkdb/aerion/internal/email"
	"github.com/hkdb/aerion/internal/logging"
	"github.com/hkdb/aerion/internal/message"
	"github.com/hkdb/aerion/internal/thumbnail"
)

const (
	// maxThumbnailFetchSize is the largest message fetched from the server
	// just to show previews of its attachments.
	maxThumbnailFetchSize = 20 * 1024 * 1024

	thumbnailFetchTimeout = time.Minute

	// thumbnailLocked stands in place of a preview, in the database and for
	// the UI, when a file needs a password to open.
	thumbnailLocked = "locked"
)

// GetAttachmentThumbnails returns small previews (data URLs) of a message's
// image and PDF attachments by attachment ID. Attachments without a preview are
// missing from the result; the UI keeps their file icon. For a PDF that needs
// a password to open, the value is "locked".
//
// Previews are made from what is stored locally where possible. Otherwise the
// message is fetched once from the mail server, if it is not too large, and
// the result is stored, so opening the message again needs no network.
func (a *App) GetAttachmentThumbnails(messageID string) (map[string]string, error) {
	t := &attachmentThumbnailer{
		attachments: a.attachmentStore,
		messages:    a.messageStore,
		fetchRaw: func(msg *message.Message) ([]byte, error) {
			if a.networkMonitor != nil && !a.networkMonitor.IsConnected() {
				return nil, fmt.Errorf("offline")
			}
			ctx, cancel := context.WithTimeout(a.ctx, thumbnailFetchTimeout)
			defer cancel()
			return a.syncEngine.FetchRawMessage(ctx, msg.AccountID, msg.FolderID, msg.UID)
		},
		fetchMu: &a.thumbnailFetchMu,
	}
	return t.forMessage(messageID)
}

// GetEncryptedAttachmentThumbnails returns previews for the attachments of an
// encrypted or signed message, in the order of the attachment list; entries
// without a preview are empty, or "locked" as above. The message is decrypted in memory from the
// stored raw body. Nothing is fetched, and nothing decrypted is written to
// disk, the previews included.
func (a *App) GetEncryptedAttachmentThumbnails(messageID string) ([]string, error) {
	msg, err := a.messageStore.Get(messageID)
	if err != nil {
		return nil, fmt.Errorf("failed to get message: %w", err)
	}
	if msg == nil {
		return nil, fmt.Errorf("message not found: %s", messageID)
	}

	innerBytes, err := a.decryptMessageBody(msg)
	if err != nil {
		return nil, fmt.Errorf("failed to decrypt message: %w", err)
	}

	var listed []*message.Attachment
	for _, att := range a.syncEngine.ParseDecryptedBody(innerBytes, messageID).Attachments {
		if !att.IsInline {
			listed = append(listed, att)
		}
	}
	return thumbnailsFromRaw(innerBytes, listed), nil
}

// attachmentThumbnailer finds or creates the previews for one message.
type attachmentThumbnailer struct {
	attachments *message.AttachmentStore
	messages    *message.Store
	fetchRaw    func(msg *message.Message) ([]byte, error)
	fetchMu     sync.Locker
}

func (t *attachmentThumbnailer) forMessage(messageID string) (map[string]string, error) {
	all, err := t.attachments.GetByMessage(messageID)
	if err != nil {
		return nil, fmt.Errorf("failed to get attachments: %w", err)
	}
	var candidates []*message.Attachment
	for _, att := range all {
		if att.Size <= thumbnail.MaxInputBytes && thumbnail.IsCandidate(att.Filename, att.ContentType) {
			candidates = append(candidates, att)
		}
	}
	if len(candidates) == 0 {
		return map[string]string{}, nil
	}

	known, err := t.attachments.GetThumbnails(messageID)
	if err != nil {
		return nil, err
	}
	for _, att := range candidates {
		if _, done := known[att.ID]; done {
			continue
		}
		if content := t.localContent(att); len(content) > 0 {
			known[att.ID] = t.create(att, content)
		}
	}

	if missing(candidates, known) {
		t.fetchMissing(messageID, all, candidates, known)
	}

	result := make(map[string]string)
	for _, att := range candidates {
		if thumb := known[att.ID]; len(thumb) > 0 {
			result[att.ID] = thumbnailValue(thumb)
		}
	}
	return result, nil
}

func missing(candidates []*message.Attachment, known map[string][]byte) bool {
	for _, att := range candidates {
		if _, done := known[att.ID]; !done {
			return true
		}
	}
	return false
}

// localContent returns an attachment's content if it is already on this
// computer: inline images in the database, or a file opened before.
func (t *attachmentThumbnailer) localContent(att *message.Attachment) []byte {
	if att.IsInline {
		if content, err := t.attachments.GetContent(att.ID); err == nil && len(content) > 0 {
			return content
		}
	}
	if att.LocalPath == "" {
		return nil
	}
	info, err := os.Stat(att.LocalPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() > thumbnail.MaxInputBytes {
		return nil
	}
	f, err := os.Open(att.LocalPath)
	if err != nil {
		return nil
	}
	defer f.Close()
	content, err := io.ReadAll(io.LimitReader(f, thumbnail.MaxInputBytes+1))
	if err != nil {
		return nil
	}
	return content
}

// fetchMissing fetches the message from the server and adds the previews that
// are not known yet. Failing to fetch is not recorded: the next time the
// message is opened tries again.
func (t *attachmentThumbnailer) fetchMissing(messageID string, all, candidates []*message.Attachment, known map[string][]byte) {
	log := logging.WithComponent("app")

	msg, err := t.messages.Get(messageID)
	if err != nil || msg == nil {
		return
	}
	// Signed and encrypted messages are shown through
	// GetEncryptedAttachmentThumbnails, from the stored raw body.
	if msg.HasSMIME || msg.HasPGP {
		return
	}
	if msg.UID == 0 || msg.Size <= 0 || msg.Size > maxThumbnailFetchSize {
		return
	}

	t.fetchMu.Lock()
	defer t.fetchMu.Unlock()

	// Another call may have done the work while this one was waiting
	if stored, err := t.attachments.GetThumbnails(messageID); err == nil {
		for id, thumb := range stored {
			known[id] = thumb
		}
	}
	if !missing(candidates, known) {
		return
	}

	raw, err := t.fetchRaw(msg)
	if err != nil {
		log.Debug().Err(err).Str("messageID", messageID).Msg("No attachment previews: message not available")
		return
	}
	for _, att := range candidates {
		if _, done := known[att.ID]; !done {
			known[att.ID] = t.create(att, attachmentContent(raw, att, all))
		}
	}
}

// create makes the preview and stores the outcome, also when there is none,
// so that a broken file is not fetched and decoded again every time.
func (t *attachmentThumbnailer) create(att *message.Attachment, content []byte) []byte {
	log := logging.WithComponent("app")

	thumb, err := createThumbnail(content)
	if err != nil {
		log.Debug().Err(err).Str("attachmentID", att.ID).Msg("No preview for attachment")
		if errors.Is(err, thumbnail.ErrWorker) {
			return nil // not the file's fault, so leave it for another time
		}
		thumb = nil
	}
	if err := t.attachments.SetThumbnail(att.ID, thumb); err != nil {
		log.Warn().Err(err).Str("attachmentID", att.ID).Msg("Failed to store attachment preview")
	}
	return thumb
}

// attachmentContent returns the content of one attachment from a raw message,
// or nil if it cannot be identified with certainty.
func attachmentContent(raw []byte, att *message.Attachment, all []*message.Attachment) []byte {
	content, err := email.NewAttachmentDownloader("").ExtractAttachmentContent(raw, att.Filename)
	if err != nil {
		return nil
	}
	// The lookup goes by name and returns the first match. With several
	// attachments of the same name only the size tells them apart, and no
	// preview is better than a wrong one.
	for _, other := range all {
		if other.ID != att.ID && other.Filename == att.Filename &&
			(len(content) != att.Size || other.Size == att.Size) {
			return nil
		}
	}
	return content
}

// thumbnailsFromRaw returns previews (data URLs) for the given attachments of
// a raw message, empty where there is none. Nothing is stored.
func thumbnailsFromRaw(raw []byte, attachments []*message.Attachment) []string {
	result := make([]string, len(attachments))
	for i, att := range attachments {
		if !thumbnail.IsCandidate(att.Filename, att.ContentType) {
			continue
		}
		thumb, err := createThumbnail(attachmentContent(raw, att, attachments))
		if err != nil {
			continue
		}
		result[i] = thumbnailValue(thumb)
	}
	return result
}

// createThumbnail is thumbnail.Create, with thumbnailLocked as the outcome for
// a file that needs a password.
func createThumbnail(content []byte) ([]byte, error) {
	thumb, err := thumbnail.Create(content)
	if errors.Is(err, thumbnail.ErrPassword) {
		return []byte(thumbnailLocked), nil
	}
	return thumb, err
}

// thumbnailValue is what the UI gets for a preview: a data URL, or
// thumbnailLocked. The bytes come from our own encoder, so the type is always
// image/png or image/jpeg.
func thumbnailValue(thumb []byte) string {
	if string(thumb) == thumbnailLocked {
		return thumbnailLocked
	}
	return "data:" + http.DetectContentType(thumb) + ";base64," + base64.StdEncoding.EncodeToString(thumb)
}

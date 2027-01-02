package message

import (
	"database/sql"
	"encoding/base64"
	"fmt"

	"github.com/hkdb/aerion/internal/database"
	"github.com/hkdb/aerion/internal/logging"
)

// AttachmentStore handles attachment metadata persistence
type AttachmentStore struct {
	db *database.DB
}

// NewAttachmentStore creates a new attachment store
func NewAttachmentStore(db *database.DB) *AttachmentStore {
	store := &AttachmentStore{db: db}
	store.ensureBlobColumn("content")
	store.ensureBlobColumn("thumbnail")
	return store
}

// ensureBlobColumn adds a BLOB column to the attachments table if it doesn't
// exist. This handles migration for existing databases
func (s *AttachmentStore) ensureBlobColumn(name string) {
	log := logging.WithComponent("attachment_store")

	// Check if the column exists
	var count int
	err := s.db.QueryRow(`
		SELECT COUNT(*) FROM pragma_table_info('attachments') WHERE name = ?
	`, name).Scan(&count)
	if err != nil {
		log.Warn().Err(err).Str("column", name).Msg("Failed to check for attachments column")
		return
	}

	if count == 0 {
		_, err := s.db.Exec(`ALTER TABLE attachments ADD COLUMN ` + name + ` BLOB`)
		if err != nil {
			log.Warn().Err(err).Str("column", name).Msg("Failed to add column to attachments table")
			return
		}
		log.Info().Str("column", name).Msg("Added column to attachments table")
	}
}

// Create creates a new attachment record
// For inline attachments, also stores the content for offline access
func (s *AttachmentStore) Create(a *Attachment) error {
	query := `
		INSERT INTO attachments (id, message_id, filename, content_type, size, content_id, is_inline, local_path, content)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`
	// Only store content for inline attachments to save space
	var content []byte
	if a.IsInline && len(a.Content) > 0 {
		content = a.Content
	}
	_, err := s.db.Exec(query, a.ID, a.MessageID, a.Filename, a.ContentType, a.Size, nullString(a.ContentID), boolToInt(a.IsInline), nullString(a.LocalPath), content)
	if err != nil {
		return fmt.Errorf("failed to create attachment: %w", err)
	}
	return nil
}

// GetByMessage returns all attachments for a message
func (s *AttachmentStore) GetByMessage(messageID string) ([]*Attachment, error) {
	query := `
		SELECT id, message_id, filename, content_type, size, content_id, is_inline, local_path
		FROM attachments
		WHERE message_id = ?
		ORDER BY filename, rowid
	`
	rows, err := s.db.Query(query, messageID)
	if err != nil {
		return nil, fmt.Errorf("failed to query attachments: %w", err)
	}
	defer rows.Close()

	var attachments []*Attachment
	for rows.Next() {
		a := &Attachment{}
		var contentID, localPath sql.NullString
		var isInline int

		err := rows.Scan(&a.ID, &a.MessageID, &a.Filename, &a.ContentType, &a.Size, &contentID, &isInline, &localPath)
		if err != nil {
			return nil, fmt.Errorf("failed to scan attachment: %w", err)
		}

		if contentID.Valid {
			a.ContentID = contentID.String
		}
		if localPath.Valid {
			a.LocalPath = localPath.String
		}
		a.IsInline = isInline == 1

		attachments = append(attachments, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read attachments: %w", err)
	}

	NumberOccurrences(attachments)
	return attachments, nil
}

// Get returns a single attachment by ID, or nil if there is none
func (s *AttachmentStore) Get(id string) (*Attachment, error) {
	var messageID string
	err := s.db.QueryRow("SELECT message_id FROM attachments WHERE id = ?", id).Scan(&messageID)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get attachment: %w", err)
	}

	// Through the whole list, because Occurrence depends on the others
	attachments, err := s.GetByMessage(messageID)
	if err != nil {
		return nil, err
	}
	for _, a := range attachments {
		if a.ID == id {
			return a, nil
		}
	}
	return nil, nil
}

// GetContent returns the stored content of an attachment. It is empty for file
// attachments and large inline parts, which are only on the server.
func (s *AttachmentStore) GetContent(id string) ([]byte, error) {
	var content []byte
	err := s.db.QueryRow("SELECT content FROM attachments WHERE id = ?", id).Scan(&content)
	if err != nil {
		return nil, fmt.Errorf("failed to get attachment content: %w", err)
	}
	return content, nil
}

// UpdateLocalPath updates the local path for a downloaded attachment
func (s *AttachmentStore) UpdateLocalPath(id, localPath string) error {
	query := `UPDATE attachments SET local_path = ? WHERE id = ?`
	_, err := s.db.Exec(query, localPath, id)
	if err != nil {
		return fmt.Errorf("failed to update attachment path: %w", err)
	}
	return nil
}

// GetThumbnails returns the stored preview images of a message's attachments
// by attachment ID. An empty entry means a preview was tried and is not
// possible; attachments nobody tried yet are missing.
func (s *AttachmentStore) GetThumbnails(messageID string) (map[string][]byte, error) {
	rows, err := s.db.Query(`SELECT id, thumbnail FROM attachments WHERE message_id = ? AND thumbnail IS NOT NULL`, messageID)
	if err != nil {
		return nil, fmt.Errorf("failed to query thumbnails: %w", err)
	}
	defer rows.Close()

	result := make(map[string][]byte)
	for rows.Next() {
		var id string
		var thumb []byte
		if err := rows.Scan(&id, &thumb); err != nil {
			return nil, fmt.Errorf("failed to scan thumbnail: %w", err)
		}
		result[id] = thumb
	}
	return result, rows.Err()
}

// SetThumbnail stores the preview image of an attachment. Pass nil to record
// that no preview is possible.
func (s *AttachmentStore) SetThumbnail(id string, thumb []byte) error {
	if thumb == nil {
		thumb = []byte{} // NULL means "not tried yet"
	}
	_, err := s.db.Exec(`UPDATE attachments SET thumbnail = ? WHERE id = ?`, thumb, id)
	if err != nil {
		return fmt.Errorf("failed to store thumbnail: %w", err)
	}
	return nil
}

// DeleteByMessage deletes all attachments for a message
func (s *AttachmentStore) DeleteByMessage(messageID string) error {
	_, err := s.db.Exec("DELETE FROM attachments WHERE message_id = ?", messageID)
	if err != nil {
		return fmt.Errorf("failed to delete attachments: %w", err)
	}
	return nil
}

// GetInlineByMessage returns inline attachments with content as data URLs
// Returns a map of content_id -> data URL (e.g., "data:image/png;base64,...")
func (s *AttachmentStore) GetInlineByMessage(messageID string) (map[string]string, error) {
	query := `
		SELECT content_id, content_type, content
		FROM attachments
		WHERE message_id = ? AND is_inline = 1 AND content IS NOT NULL AND content_id IS NOT NULL
	`
	rows, err := s.db.Query(query, messageID)
	if err != nil {
		return nil, fmt.Errorf("failed to query inline attachments: %w", err)
	}
	defer rows.Close()

	result := make(map[string]string)
	for rows.Next() {
		var contentID, contentType string
		var content []byte

		err := rows.Scan(&contentID, &contentType, &content)
		if err != nil {
			continue // Skip malformed rows
		}

		if len(content) > 0 && contentID != "" {
			// Build data URL
			dataURL := fmt.Sprintf("data:%s;base64,%s", contentType, base64.StdEncoding.EncodeToString(content))
			result[contentID] = dataURL
		}
	}

	return result, nil
}

// CreateBatch creates multiple attachment records in a single transaction.
// It is all or nothing: on error no record is stored, so the caller must not
// treat the messages as complete. Attachments of a message that was deleted
// in the meantime are skipped.
func (s *AttachmentStore) CreateBatch(attachments []*Attachment) error {
	if len(attachments) == 0 {
		return nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.Prepare(`
		INSERT INTO attachments (id, message_id, filename, content_type, size, content_id, is_inline, local_path, content)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?
		WHERE EXISTS (SELECT 1 FROM messages WHERE id = ?)
	`)
	if err != nil {
		return fmt.Errorf("failed to prepare statement: %w", err)
	}
	defer stmt.Close()

	// Reconcile against rows the message already has (a body re-fetch:
	// self-heal retry, failed body write, on-demand overlapping background).
	// Matched rows are left alone so a downloaded file keeps its row, ID and
	// local path; only genuinely new ones are inserted and only rows nothing
	// matched are removed. Force resync still wipes per folder before it
	// gets here, so that path is a plain insert (#482).
	toInsert, stale, err := reconcileExisting(tx, attachments)
	if err != nil {
		return err
	}

	for _, a := range toInsert {
		// Only store content for inline attachments to save space
		var content []byte
		if a.IsInline && len(a.Content) > 0 {
			content = a.Content
		}
		_, err := stmt.Exec(a.ID, a.MessageID, a.Filename, a.ContentType, a.Size, nullString(a.ContentID), boolToInt(a.IsInline), nullString(a.LocalPath), content, a.MessageID)
		if err != nil {
			return fmt.Errorf("failed to create attachment %q: %w", a.Filename, err)
		}
	}

	for _, id := range stale {
		if _, err := tx.Exec("DELETE FROM attachments WHERE id = ?", id); err != nil {
			return fmt.Errorf("failed to delete stale attachment: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}

	return nil
}

// existingAttachment is the subset of a stored row needed to match it
// against a freshly parsed attachment.
type existingAttachment struct {
	id        string
	filename  string
	contentID string
	isInline  bool
	used      bool
}

// reconcileExisting matches the incoming attachments, per message and in
// order, against the rows already stored for that message. Each incoming
// attachment takes the first unused existing row with the same filename,
// content ID and inline flag (two same-named parts consume one row each)
// and gets that row's ID copied back so callers see stable IDs. Returns the
// attachments that need inserting and the IDs of existing rows nothing
// matched.
func reconcileExisting(tx *sql.Tx, attachments []*Attachment) (toInsert []*Attachment, stale []string, err error) {
	byMessage := make(map[string][]*existingAttachment)
	for _, a := range attachments {
		if _, seen := byMessage[a.MessageID]; seen {
			continue
		}
		rows, qerr := tx.Query(
			"SELECT id, filename, content_id, is_inline FROM attachments WHERE message_id = ?",
			a.MessageID,
		)
		if qerr != nil {
			return nil, nil, fmt.Errorf("failed to load existing attachments: %w", qerr)
		}
		var existing []*existingAttachment
		for rows.Next() {
			var e existingAttachment
			var contentID sql.NullString
			var inline int
			if serr := rows.Scan(&e.id, &e.filename, &contentID, &inline); serr != nil {
				rows.Close()
				return nil, nil, fmt.Errorf("failed to scan existing attachment: %w", serr)
			}
			e.contentID = contentID.String
			e.isInline = inline != 0
			existing = append(existing, &e)
		}
		rows.Close()
		byMessage[a.MessageID] = existing
	}

	for _, a := range attachments {
		match := firstUnusedMatch(byMessage[a.MessageID], a)
		if match == nil {
			toInsert = append(toInsert, a)
			continue
		}
		match.used = true
		a.ID = match.id
	}

	for _, existing := range byMessage {
		for _, e := range existing {
			if !e.used {
				stale = append(stale, e.id)
			}
		}
	}
	return toInsert, stale, nil
}

func firstUnusedMatch(existing []*existingAttachment, a *Attachment) *existingAttachment {
	for _, e := range existing {
		if e.used || e.filename != a.Filename || e.contentID != a.ContentID || e.isInline != a.IsInline {
			continue
		}
		return e
	}
	return nil
}

// DeleteAttachmentsForFolder deletes all attachment records for messages in a folder.
// This is used during force re-sync to clear stale attachment data before re-extracting.
func (s *AttachmentStore) DeleteAttachmentsForFolder(folderID string) (int64, error) {
	log := logging.WithComponent("attachment_store")

	// Delete attachments where message_id belongs to the folder
	query := `
		DELETE FROM attachments
		WHERE message_id IN (
			SELECT id FROM messages WHERE folder_id = ?
		)
	`
	result, err := s.db.Exec(query, folderID)
	if err != nil {
		return 0, fmt.Errorf("failed to delete attachments for folder: %w", err)
	}

	affected, _ := result.RowsAffected()
	log.Info().Str("folderID", folderID).Int64("deleted", affected).Msg("Deleted attachments for folder")
	return affected, nil
}

// boolToInt converts bool to int for SQLite storage
func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

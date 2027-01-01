package app

import (
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	goImap "github.com/emersion/go-imap/v2"
	"github.com/hkdb/aerion/internal/draft"
	"github.com/hkdb/aerion/internal/folder"
	"github.com/hkdb/aerion/internal/imap"
	"github.com/hkdb/aerion/internal/logging"
	"github.com/hkdb/aerion/internal/message"
)

const (
	// How long an undo waits for the move it reverses: first for the server
	// to have moved the messages, then, only on servers without UIDPLUS, for
	// the folder sync that tells where they went.
	undoMoveWait = 20 * time.Second
	undoSyncWait = 30 * time.Second
)

// serverMove is the server side of a move, which runs in the background after
// the local database was updated. An undo needs its outcome: until the move is
// through there is nothing to move back, and the local rows don't know the
// messages' new UIDs.
type serverMove struct {
	mu      sync.Mutex
	results map[string]serverMoveResult // by source folder ID

	copied, done         chan struct{}
	copiedOnce, doneOnce sync.Once
}

type serverMoveResult struct {
	uids []goImap.UID // in the destination folder; empty without UIDPLUS
	err  error
}

func newServerMove() *serverMove {
	return &serverMove{
		results: make(map[string]serverMoveResult),
		copied:  make(chan struct{}),
		done:    make(chan struct{}),
	}
}

func (m *serverMove) record(sourceFolderID string, uids []goImap.UID, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.results[sourceFolderID] = serverMoveResult{uids: uids, err: err}
}

// result reports a folder the move never got to as failed.
func (m *serverMove) result(sourceFolderID string) serverMoveResult {
	m.mu.Lock()
	defer m.mu.Unlock()
	res, ok := m.results[sourceFolderID]
	if !ok {
		res.err = errors.New("not moved on the server")
	}
	return res
}

func (m *serverMove) markCopied() { m.copiedOnce.Do(func() { close(m.copied) }) }

func (m *serverMove) finish() {
	m.markCopied()
	m.doneOnce.Do(func() { close(m.done) })
}

func waitFor(ch <-chan struct{}, limit time.Duration) error {
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-ch:
		return nil
	case <-timer.C:
		return errors.New("the move is still running")
	}
}

// moveBack returns the undo function of a move. Folders already moved back are
// not repeated when the user retries after an error.
func (a *App) moveBack(dest *folder.Folder, byFolder map[string][]*message.Message, move *serverMove) func() error {
	pending := make(map[string][]*message.Message, len(byFolder))
	for sourceFolderID, msgs := range byFolder {
		pending[sourceFolderID] = msgs
	}
	return func() error {
		if err := waitFor(move.copied, undoMoveWait); err != nil {
			return err
		}
		var firstErr error
		for sourceFolderID, msgs := range pending {
			if err := a.moveBackToFolder(dest, sourceFolderID, msgs, move); err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			delete(pending, sourceFolderID)
		}
		return firstErr
	}
}

func (a *App) moveBackToFolder(dest *folder.Folder, sourceFolderID string, msgs []*message.Message, move *serverMove) error {
	source, err := a.folderStore.Get(sourceFolderID)
	if err != nil || source == nil {
		return fmt.Errorf("source folder not found: %s", sourceFolderID)
	}
	res := move.result(sourceFolderID)

	// The server never removed the messages from their folder
	if res.err != nil {
		if len(res.uids) > 0 {
			if err := a.deleteUIDs(dest, res.uids); err != nil {
				return err
			}
		}
		for _, m := range msgs {
			if err := a.messageStore.RestoreMoved(m.ID, sourceFolderID, m.UID); err != nil {
				return err
			}
		}
		a.syncAfterMoveBack(source, dest)
		return nil
	}

	// Fewer UIDs than messages: no UIDPLUS, or some were already in the
	// destination folder (Gmail labels) and only left the source.
	uids := res.uids
	if len(uids) < len(msgs) {
		synced, err := a.syncedUIDs(dest, msgs, move)
		if err != nil && len(uids) == 0 {
			return err
		}
		for _, uid := range synced {
			if !slices.Contains(uids, uid) {
				uids = append(uids, uid)
			}
		}
	}

	// See ownExpungeEchoSuppress
	a.noteOwnExpunge(source.AccountID)
	defer a.noteOwnExpunge(source.AccountID)

	var restored []goImap.UID
	copied := false
	err = a.withIMAPRetry(source.AccountID, func(conn *imap.Client) error {
		if _, err := conn.SelectMailbox(a.ctx, dest.Path); err != nil {
			return fmt.Errorf("failed to select mailbox: %w", err)
		}
		if !copied {
			newUIDs, err := conn.CopyMessages(uids, source.Path)
			if err != nil {
				return fmt.Errorf("failed to copy messages back: %w", err)
			}
			restored, copied = newUIDs, true
		}
		return conn.DeleteMessagesByUID(uids)
	})
	if err != nil && !copied {
		return err
	}
	if err != nil {
		// They are back; only the copies in the other folder are left over
		log := logging.WithComponent("app.undo")
		log.Warn().Err(err).Str("folder", dest.Path).Msg("Failed to remove messages after moving them back")
	}

	if err := a.moveRowsBack(dest, sourceFolderID, msgs); err != nil {
		return err
	}
	a.relinkDraft(sourceFolderID, msgs, restored)
	a.syncAfterMoveBack(source, dest)
	return nil
}

// syncedUIDs finds the moved messages in the destination folder by Message-ID,
// for servers that don't report the new UIDs.
func (a *App) syncedUIDs(dest *folder.Folder, msgs []*message.Message, move *serverMove) ([]goImap.UID, error) {
	if err := waitFor(move.done, undoSyncWait); err != nil {
		return nil, err
	}
	rows, err := a.syncedRows(dest, msgs)
	if err != nil {
		return nil, err
	}
	uids := make([]goImap.UID, 0, len(rows))
	for _, m := range rows {
		uids = append(uids, goImap.UID(m.UID))
	}
	if len(uids) == 0 {
		return nil, errors.New("messages not found in destination folder")
	}
	return uids, nil
}

// syncedRows returns the rows a sync created for the moved messages.
func (a *App) syncedRows(dest *folder.Folder, msgs []*message.Message) ([]*message.Message, error) {
	var messageIDs []string
	for _, m := range msgs {
		if m.MessageID != "" {
			messageIDs = append(messageIDs, m.MessageID)
		}
	}
	ids, err := a.messageStore.GetIDsByMessageIDs(dest.AccountID, dest.ID, messageIDs)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	return a.messageStore.GetByIDs(ids)
}

// moveRowsBack moves the local rows, so the messages reappear at once. Those
// are the rows the move left behind, or the ones a sync replaced them with.
func (a *App) moveRowsBack(dest *folder.Folder, sourceFolderID string, msgs []*message.Message) error {
	ids := make([]string, len(msgs))
	for i, m := range msgs {
		ids[i] = m.ID
	}
	current, err := a.messageStore.GetByIDs(ids)
	if err != nil {
		return fmt.Errorf("failed to get messages: %w", err)
	}
	synced, err := a.syncedRows(dest, msgs)
	if err != nil {
		return err
	}

	var moved, replaced []string
	known := make(map[string]bool)
	for _, m := range current {
		if m.FolderID == dest.ID {
			moved = append(moved, m.ID)
			known[m.ID], known[m.MessageID] = true, true
		}
	}
	for _, m := range synced {
		switch {
		case known[m.ID]:
		case known[m.MessageID]:
			replaced = append(replaced, m.ID)
		default:
			moved = append(moved, m.ID)
		}
	}
	if len(replaced) > 0 {
		if err := a.DeleteLocalMessages(replaced); err != nil {
			return err
		}
	}
	if len(moved) == 0 {
		return nil // the sync brings them back
	}
	return a.MoveLocalMessages(moved, sourceFolderID)
}

// relinkDraft points the local draft at its new server copy. Without it,
// editing a restored draft would start over from the server copy, and saving
// would leave the old row behind.
func (a *App) relinkDraft(folderID string, msgs []*message.Message, uids []goImap.UID) {
	if len(msgs) != 1 || len(uids) != 1 {
		return // which message got which UID is unknown
	}
	log := logging.WithComponent("app.undo")
	d, err := a.draftStore.GetByIMAPUID(folderID, msgs[0].UID)
	if err != nil {
		log.Warn().Err(err).Msg("Failed to look up restored draft")
	}
	if d == nil {
		return
	}
	if err := a.draftStore.UpdateSyncStatus(d.ID, draft.SyncStatusSynced, uint32(uids[0]), folderID, ""); err != nil {
		log.Warn().Err(err).Str("draftID", d.ID).Msg("Failed to link restored draft")
	}
}

func (a *App) deleteUIDs(f *folder.Folder, uids []goImap.UID) error {
	a.noteOwnExpunge(f.AccountID)
	defer a.noteOwnExpunge(f.AccountID)
	return a.withIMAPRetry(f.AccountID, func(conn *imap.Client) error {
		if _, err := conn.SelectMailbox(a.ctx, f.Path); err != nil {
			return fmt.Errorf("failed to select mailbox: %w", err)
		}
		return conn.DeleteMessagesByUID(uids)
	})
}

// syncAfterMoveBack gives the restored messages their real UIDs and clears
// what a sync of the other folder may have picked up in between.
func (a *App) syncAfterMoveBack(source, dest *folder.Folder) {
	go func() {
		defer recoverPanic("app.undo", "sync folders after undo")
		log := logging.WithComponent("app.undo")
		for _, f := range []*folder.Folder{source, dest} {
			// Clear the debounce timestamp so the request isn't dropped
			a.syncMu.Lock()
			delete(a.syncLastRequest, f.AccountID+":"+f.ID)
			a.syncMu.Unlock()
			if err := a.SyncFolder(f.AccountID, f.ID); err != nil {
				// Keep the placeholder rows: they are all there is to show
				log.Warn().Err(err).Str("folder", f.Path).Msg("Failed to sync folder after undo")
				continue
			}
			if err := a.messageStore.DeleteTempUIDs(f.ID); err != nil {
				log.Warn().Err(err).Str("folder", f.Path).Msg("Failed to clean up temp UIDs after undo")
			}
		}
	}()
}

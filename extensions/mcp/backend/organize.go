package backend

import (
	"errors"
	"fmt"

	coreapi "github.com/hkdb/aerion/internal/core/api/v1"
)

// maxBatch bounds how much mail one call can change.
const maxBatch = 100

type markArgs struct {
	MessageIDs []string `json:"message_ids"`
	Read       *bool    `json:"read"`
	Starred    *bool    `json:"starred"`
}

type moveArgs struct {
	MessageIDs []string `json:"message_ids"`
	FolderID   string   `json:"folder_id"`
}

type batchArgs struct {
	MessageIDs []string `json:"message_ids"`
}

// batch checks every ID before anything is changed and returns local IDs.
func (m *mailbox) batch(ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, errors.New("message_ids is empty")
	}
	if len(ids) > maxBatch {
		return nil, fmt.Errorf("at most %d messages at a time", maxBatch)
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		msg, err := m.message(id)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", id, err)
		}
		out = append(out, msg.ID)
	}
	return out, nil
}

// change runs one of the changing calls on a checked batch.
func (m *mailbox) change(ids []string, do func(ids []string) error) (any, error) {
	checked, err := m.batch(ids)
	if err != nil {
		return nil, err
	}
	if err := do(checked); err != nil {
		return nil, err
	}
	return map[string]any{"changed": len(checked)}, nil
}

func (m *mailbox) markMessages(args markArgs) (any, error) {
	if args.Read == nil && args.Starred == nil {
		return nil, errors.New("set read, starred or both")
	}
	return m.change(args.MessageIDs, func(ids []string) error {
		return m.core.Mail().SetFlags(ids, coreapi.FlagChange{Seen: args.Read, Flagged: args.Starred})
	})
}

func (m *mailbox) moveMessages(args moveArgs) (any, error) {
	if _, err := m.folder(args.FolderID); err != nil {
		return nil, err
	}
	return m.change(args.MessageIDs, func(ids []string) error {
		return m.core.Mail().MoveMessages(ids, args.FolderID)
	})
}

func (m *mailbox) archiveMessages(args batchArgs) (any, error) {
	return m.change(args.MessageIDs, m.core.Mail().ArchiveMessages)
}

func (m *mailbox) trashMessages(args batchArgs) (any, error) {
	return m.change(args.MessageIDs, m.core.Mail().TrashMessages)
}

package app

import (
	"errors"
	"fmt"

	"github.com/hkdb/aerion/internal/folder"
	"github.com/hkdb/aerion/internal/message"
)

// agentMaxBatch bounds how much mail one call can change.
const agentMaxBatch = 100

type agentMarkArgs struct {
	MessageIDs []string `json:"message_ids"`
	Read       *bool    `json:"read"`
	Starred    *bool    `json:"starred"`
}

type agentMoveArgs struct {
	MessageIDs []string `json:"message_ids"`
	FolderID   string   `json:"folder_id"`
}

type agentBatchArgs struct {
	MessageIDs []string `json:"message_ids"`
}

// agentResolveBatch checks every ID before anything is changed.
func (a *App) agentResolveBatch(ids []string) ([]*message.Message, []string, error) {
	if len(ids) == 0 {
		return nil, nil, errors.New("message_ids is empty")
	}
	if len(ids) > agentMaxBatch {
		return nil, nil, fmt.Errorf("at most %d messages at a time", agentMaxBatch)
	}
	messages := make([]*message.Message, 0, len(ids))
	resolved := make([]string, 0, len(ids))
	for _, id := range ids {
		msg, err := a.messageStore.Get(id)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to get message: %w", err)
		}
		if msg == nil {
			// Server-only search result, or an ID that does not exist
			msg, err = a.agentResolveMessage(id)
		}
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", id, err)
		}
		messages = append(messages, msg)
		resolved = append(resolved, msg.ID)
	}
	return messages, resolved, nil
}

func agentDone(count int) map[string]any {
	return map[string]any{"changed": count}
}

func (a *App) agentMarkMessages(args agentMarkArgs) (any, error) {
	if args.Read == nil && args.Starred == nil {
		return nil, errors.New("set read, starred or both")
	}
	_, ids, err := a.agentResolveBatch(args.MessageIDs)
	if err != nil {
		return nil, err
	}
	if args.Read != nil {
		if err := a.setReadStatus(ids, *args.Read); err != nil {
			return nil, fmt.Errorf("failed to change read status: %w", err)
		}
	}
	if args.Starred != nil {
		if err := a.setStarredStatus(ids, *args.Starred); err != nil {
			return nil, fmt.Errorf("failed to change stars: %w", err)
		}
	}
	return agentDone(len(ids)), nil
}

func (a *App) agentMoveMessages(args agentMoveArgs) (any, error) {
	if _, err := a.agentGetFolder(args.FolderID); err != nil {
		return nil, err
	}
	messages, ids, err := a.agentResolveBatch(args.MessageIDs)
	if err != nil {
		return nil, err
	}
	for _, msg := range messages {
		if msg.FolderID == args.FolderID {
			return nil, fmt.Errorf("message %s is already in that folder", msg.ID)
		}
	}
	if err := a.MoveToFolder(ids, args.FolderID); err != nil {
		return nil, fmt.Errorf("failed to move messages: %w", err)
	}
	return agentDone(len(ids)), nil
}

// agentRefuseInside makes sure no message already lies in its account's
// folder of the given type.
func (a *App) agentRefuseInside(messages []*message.Message, kind folder.Type) error {
	for _, msg := range messages {
		special, err := a.GetSpecialFolder(msg.AccountID, kind)
		if err != nil {
			return fmt.Errorf("failed to get %s folder: %w", kind, err)
		}
		if special == nil {
			return fmt.Errorf("the account has no %s folder", kind)
		}
		if msg.FolderID == special.ID {
			return fmt.Errorf("message %s is already in the %s folder", msg.ID, kind)
		}
	}
	return nil
}

func (a *App) agentArchiveMessages(args agentBatchArgs) (any, error) {
	messages, ids, err := a.agentResolveBatch(args.MessageIDs)
	if err != nil {
		return nil, err
	}
	if err := a.agentRefuseInside(messages, folder.TypeArchive); err != nil {
		return nil, err
	}
	if err := a.Archive(ids); err != nil {
		return nil, fmt.Errorf("failed to archive messages: %w", err)
	}
	return agentDone(len(ids)), nil
}

func (a *App) agentTrashMessages(args agentBatchArgs) (any, error) {
	messages, ids, err := a.agentResolveBatch(args.MessageIDs)
	if err != nil {
		return nil, err
	}
	if err := a.agentRefuseInside(messages, folder.TypeTrash); err != nil {
		return nil, err
	}
	if _, err := a.Trash(ids); err != nil {
		return nil, fmt.Errorf("failed to move messages to the trash: %w", err)
	}
	return agentDone(len(ids)), nil
}

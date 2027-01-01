package backend

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	coreapi "github.com/hkdb/aerion/internal/core/api/v1"
)

// Level is what the user lets agents do. Each level includes the ones before.
type Level string

const (
	LevelRead     Level = "read"     // list, search and read (default)
	LevelDrafts   Level = "drafts"   // also create and change drafts
	LevelOrganize Level = "organize" // also mark, move, archive and trash
)

var levels = []Level{LevelRead, LevelDrafts, LevelOrganize}

// allows tells whether a tool that needs the given level may be used. An
// unknown level allows nothing.
func (l Level) allows(needed Level) bool {
	return slices.Contains(levels, needed) && slices.Index(levels, l) >= slices.Index(levels, needed)
}

const (
	keyLevel     = "level"
	keyAccounts  = "accounts"
	keyBooks     = "address_books"
	keyCalendars = "calendars"
)

// access is what the user has allowed. It is read again for every call, so
// that taking something back takes effect at once.
type access struct {
	level Level
	// IDs; empty until the user picks some
	accounts  []string
	books     []string // contact sources without a mail account, and localBook
	calendars []string
}

func loadAccess(kv coreapi.KVStore) (access, error) {
	out := access{level: LevelRead}
	level, err := kv.Get(keyLevel)
	if err != nil {
		return access{}, err
	}
	if level != "" {
		out.level = Level(level)
	}
	for key, ids := range map[string]*[]string{keyAccounts: &out.accounts, keyBooks: &out.books, keyCalendars: &out.calendars} {
		stored, err := kv.Get(key)
		if err != nil {
			return access{}, err
		}
		if stored == "" {
			continue
		}
		if err := json.Unmarshal([]byte(stored), ids); err != nil {
			return access{}, fmt.Errorf("unreadable list of %s: %w", key, err)
		}
	}
	return out, nil
}

func saveLevel(kv coreapi.KVStore, level Level) error {
	if !slices.Contains(levels, level) {
		return fmt.Errorf("invalid access level: %q", level)
	}
	return kv.Set(keyLevel, string(level))
}

// saveIDs stores one of the lists of access.
func saveIDs(kv coreapi.KVStore, key string, ids []string) error {
	if ids == nil {
		ids = []string{}
	}
	data, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	return kv.Set(key, string(data))
}

var (
	errNoAccounts     = errors.New("the user has not chosen any account for agents yet; that is done under Settings > Extensions > AI Agents (MCP) > Edit")
	errUnknownMessage = errors.New("unknown message ID; it may have been moved or deleted, list or search again")
	errUnknownFolder  = errors.New("unknown folder_id; see list_folders")
)

// mailbox is the mail an agent may touch. Every ID an agent hands in has to go
// through it; mail of other accounts is reported as unknown.
type mailbox struct {
	core     coreapi.Core
	accounts []coreapi.MailAccount
	books    []string // see access
}

// openMailbox finds the accounts the user has chosen, which can be none.
func openMailbox(core coreapi.Core, current access) (*mailbox, error) {
	all, err := core.Mail().ListAccounts()
	if err != nil {
		return nil, err
	}
	box := &mailbox{core: core, books: current.books}
	for _, acc := range all {
		if slices.Contains(current.accounts, acc.ID) {
			box.accounts = append(box.accounts, acc)
		}
	}
	return box, nil
}

func (m *mailbox) allowed(accountID string) bool {
	return slices.ContainsFunc(m.accounts, func(acc coreapi.MailAccount) bool { return acc.ID == accountID })
}

func (m *mailbox) accountIDs() []string {
	out := make([]string, 0, len(m.accounts))
	for _, acc := range m.accounts {
		out = append(out, acc.ID)
	}
	return out
}

// folder returns a folder of an allowed account.
func (m *mailbox) folder(id string) (*coreapi.Folder, error) {
	f, err := m.core.Mail().GetFolder(id)
	if err != nil {
		return nil, err
	}
	if f == nil || !m.allowed(f.AccountID) {
		return nil, errUnknownFolder
	}
	return f, nil
}

// message returns a message of an allowed account without its text. A message
// that is only on the server is downloaded.
func (m *mailbox) message(id string) (*coreapi.Message, error) {
	if id == "" {
		return nil, errors.New("message ID is empty")
	}
	var msg *coreapi.Message
	var err error
	folderID, uid, onServer := parseServerID(id)
	switch {
	case onServer:
		if _, folderErr := m.folder(folderID); folderErr != nil {
			return nil, errUnknownMessage
		}
		msg, err = m.core.Mail().LoadServerMessage(folderID, uid)
	default:
		msg, err = m.core.Mail().GetMessage(id, false)
	}
	if err != nil {
		return nil, err
	}
	if msg == nil || !m.allowed(msg.AccountID) {
		return nil, errUnknownMessage
	}
	return msg, nil
}

// fullMessage is message with the text, downloaded if needed.
func (m *mailbox) fullMessage(id string) (*coreapi.Message, error) {
	found, err := m.message(id)
	if err != nil {
		return nil, err
	}
	msg, err := m.core.Mail().LoadMessage(found.ID)
	if err != nil {
		return nil, err
	}
	if msg == nil {
		return nil, errUnknownMessage
	}
	return msg, nil
}

package backend

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	coreapi "github.com/hkdb/aerion/internal/core/api/v1"
)

// localBook stands for the contacts stored on this computer in the list of
// chosen address books.
const localBook = "local"

var errNoContacts = errors.New("the user has not chosen any account or address book for agents yet; that is done under Settings > Extensions > AI Agents (MCP) > Edit")

type contactArgs struct {
	Query string `json:"query"`
	Limit int    `json:"limit"`
}

// contactScope is what an agent may search: contacts synced with an allowed
// mail account, and the address books without an account the user has chosen.
func (m *mailbox) contactScope(books []string) (coreapi.ContactScope, error) {
	scope := coreapi.ContactScope{Local: slices.Contains(books, localBook), AccountIDs: m.accountIDs()}
	sources, err := m.core.Contacts().ListSources()
	if err != nil {
		return coreapi.ContactScope{}, err
	}
	for _, src := range sources {
		allowed := m.allowed(src.AccountID)
		if src.AccountID == "" {
			allowed = slices.Contains(books, src.ID)
		}
		if allowed {
			scope.SourceIDs = append(scope.SourceIDs, src.ID)
		}
	}
	if !scope.Local && len(scope.SourceIDs) == 0 && len(scope.AccountIDs) == 0 {
		return coreapi.ContactScope{}, errNoContacts
	}
	return scope, nil
}

func (m *mailbox) searchContacts(args contactArgs) (any, error) {
	if strings.TrimSpace(args.Query) == "" {
		return nil, errors.New("query is empty")
	}
	scope, err := m.contactScope(m.books)
	if err != nil {
		return nil, err
	}
	contacts, err := m.core.Contacts().SearchContactsIn(args.Query, scope, clampLimit(args.Limit))
	if err != nil {
		return nil, fmt.Errorf("failed to search contacts: %w", err)
	}
	out := []string{}
	for _, c := range contacts {
		for _, address := range c.Emails {
			out = append(out, formatAddress(coreapi.Address{Name: c.Name, Email: address}))
		}
	}
	result := map[string]any{"contacts": out}
	if len(out) == 0 {
		result["note"] = "Nothing found. Only contacts of the accounts and address books the user has chosen for agents are searched."
	}
	return result, nil
}

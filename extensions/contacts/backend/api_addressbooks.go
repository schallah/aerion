package backend

import (
	"fmt"

	"github.com/hkdb/aerion/internal/carddav"
	"github.com/hkdb/aerion/internal/contact"
	coreapi "github.com/hkdb/aerion/internal/core/api/v1"
)

// ContactGroup is a vCard category used by at least one contact.
type ContactGroup struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// AddressbookView is one addressbook as the sidebar shows it.
type AddressbookView struct {
	ID              string         `json:"id"`
	SourceID        string         `json:"sourceId"`
	Name            string         `json:"name"`
	Hidden          bool           `json:"hidden"`
	GroupsCollapsed bool           `json:"groupsCollapsed"`
	Groups          []ContactGroup `json:"groups"`
}

// addressbookViewState is the stored part of an AddressbookView.
type addressbookViewState struct {
	hidden          bool
	groupsCollapsed bool
}

// listAddressbookViewStates returns the stored states by addressbook id.
// Addressbooks without an entry are visible and expanded.
func (s *Store) listAddressbookViewStates() (map[string]addressbookViewState, error) {
	rows, err := s.DB().Query(`SELECT addressbook_id, hidden, groups_collapsed FROM addressbook_view`)
	if err != nil {
		return nil, fmt.Errorf("list addressbook views: %w", err)
	}
	defer rows.Close()

	out := make(map[string]addressbookViewState)
	for rows.Next() {
		var id string
		var st addressbookViewState
		if err := rows.Scan(&id, &st.hidden, &st.groupsCollapsed); err != nil {
			return nil, fmt.Errorf("scan addressbook view: %w", err)
		}
		out[id] = st
	}
	return out, rows.Err()
}

func (s *Store) setAddressbookViewState(addressbookID string, st addressbookViewState) error {
	_, err := s.DB().Exec(
		`INSERT INTO addressbook_view (addressbook_id, hidden, groups_collapsed)
		 VALUES (?, ?, ?)
		 ON CONFLICT(addressbook_id) DO UPDATE SET
		     hidden = excluded.hidden,
		     groups_collapsed = excluded.groups_collapsed`,
		addressbookID, st.hidden, st.groupsCollapsed,
	)
	if err != nil {
		return fmt.Errorf("set addressbook view: %w", err)
	}
	return nil
}

// ListCategories returns every category in use, across all sources.
func (a *API) ListCategories() ([]string, error) {
	if a.localStore == nil {
		return nil, nil
	}
	return a.localStore.ListCategories()
}

func (a *API) addressbookViewStates() (map[string]addressbookViewState, error) {
	if a.extStore == nil {
		return nil, nil
	}
	return a.extStore.listAddressbookViewStates()
}

// hiddenAddressbooks returns the ids to leave out of the "All" and source views.
func (a *API) hiddenAddressbooks() ([]string, error) {
	states, err := a.addressbookViewStates()
	if err != nil {
		return nil, err
	}
	var ids []string
	for id, st := range states {
		if st.hidden {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// ListAddressbookViews returns the synced addressbooks of every enabled
// CardDAV source. Google and Microsoft sources have no entries: their contacts
// are synced into a single addressbook.
func (a *API) ListAddressbookViews() ([]AddressbookView, error) {
	if a.carddavStore == nil || a.localStore == nil {
		return nil, nil
	}
	sources, err := a.carddavStore.ListSources()
	if err != nil {
		return nil, fmt.Errorf("contacts.ListAddressbookViews: %w", err)
	}
	states, err := a.addressbookViewStates()
	if err != nil {
		return nil, fmt.Errorf("contacts.ListAddressbookViews: %w", err)
	}
	counts, err := a.localStore.ListCategoryCounts()
	if err != nil {
		return nil, fmt.Errorf("contacts.ListAddressbookViews: %w", err)
	}

	out := []AddressbookView{}
	for _, src := range sources {
		if !src.Enabled || src.Type != carddav.SourceTypeCardDAV {
			continue
		}
		books, err := a.listCardDAVAddressbooks(src.ID)
		if err != nil {
			return nil, err
		}
		for _, ab := range books {
			out = append(out, newAddressbookView(ab, states[ab.ID], counts[ab.ID]))
		}
	}
	return out, nil
}

func newAddressbookView(ab coreapi.Addressbook, st addressbookViewState, counts []contact.CategoryCount) AddressbookView {
	view := AddressbookView{
		ID:              ab.ID,
		SourceID:        ab.SourceID,
		Name:            ab.Name,
		Hidden:          st.hidden,
		GroupsCollapsed: st.groupsCollapsed,
		Groups:          make([]ContactGroup, 0, len(counts)),
	}
	if view.Name == "" {
		view.Name = ab.Path
	}
	for _, c := range counts {
		view.Groups = append(view.Groups, ContactGroup{Name: c.Category, Count: c.Count})
	}
	return view
}

// SetAddressbookView stores the sidebar state of an addressbook.
func (a *API) SetAddressbookView(addressbookID string, hidden, groupsCollapsed bool) error {
	if a.extStore == nil || a.carddavStore == nil {
		return fmt.Errorf("contacts.SetAddressbookView: store unavailable")
	}
	ab, err := a.carddavStore.GetAddressbook(addressbookID)
	if err != nil {
		return fmt.Errorf("contacts.SetAddressbookView: %w", err)
	}
	if ab == nil {
		return fmt.Errorf("contacts.SetAddressbookView: addressbook %q not found", addressbookID)
	}
	return a.extStore.setAddressbookViewState(addressbookID, addressbookViewState{hidden: hidden, groupsCollapsed: groupsCollapsed})
}

// ListAddressbookContacts returns one page of an addressbook, optionally
// narrowed to a contact group. It ignores the hidden flag: hiding takes an
// addressbook out of the combined views, opening it still shows its contacts.
func (a *API) ListAddressbookContacts(addressbookID, group, query string, limit, offset int) (*ContactPage, error) {
	if a.carddavStore == nil || a.localStore == nil {
		return nil, nil
	}
	ab, err := a.carddavStore.GetAddressbook(addressbookID)
	if err != nil {
		return nil, fmt.Errorf("contacts.ListAddressbookContacts: %w", err)
	}
	if ab == nil || !ab.Enabled {
		return &ContactPage{Contacts: []coreapi.Contact{}}, nil
	}
	if limit <= 0 {
		limit = 50
	}
	records, err := a.localStore.ListRecords(contact.RecordFilter{
		Source:    "carddav",
		SourceRef: ab.ID,
		Category:  group,
		Query:     query,
		Limit:     limit,
		Offset:    offset,
	})
	if err != nil {
		return nil, fmt.Errorf("contacts.ListAddressbookContacts: %w", err)
	}
	out := make([]coreapi.Contact, 0, len(records))
	for _, rec := range records {
		c := fromRecord(rec)
		c.SourceID = ab.SourceID
		out = append(out, c)
	}
	return pageOf(out, coreapi.ContactFilter{Limit: limit, Offset: offset}), nil
}

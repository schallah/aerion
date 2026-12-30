package backend

import (
	"errors"
	"fmt"
	"time"

	"github.com/hkdb/aerion/internal/carddav"
	"github.com/hkdb/aerion/internal/contact"
)

// Sending a mail stores unknown recipients as local "collected" contacts, in
// core and without any network access. When the user picks a CardDAV
// addressbook, the extension moves those contacts there afterwards. A contact
// stays local until the server has it, so the local list doubles as the queue
// and a server error can neither delay sending nor lose a recipient.

const (
	collectAddressbookKey = "collect_addressbook"
	collectSinceKey       = "collect_since"
)

// collectConfig is the stored setting. An empty addressbookID means "local only".
type collectConfig struct {
	addressbookID string
	since         time.Time // contacts collected earlier stay local
}

func (a *API) collectConfig() (collectConfig, error) {
	if a.extStore == nil {
		return collectConfig{}, nil
	}
	kv := a.extStore.KV()
	id, err := kv.Get(collectAddressbookKey)
	if err != nil || id == "" {
		return collectConfig{}, err
	}
	raw, err := kv.Get(collectSinceKey)
	if err != nil {
		return collectConfig{}, err
	}
	since, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return collectConfig{}, fmt.Errorf("parse %s: %w", collectSinceKey, err)
	}
	return collectConfig{addressbookID: id, since: since}, nil
}

// SetCollectTarget chooses the addressbook for new recipients; "" keeps them
// local. Contacts collected before the option was turned on are not moved.
func (a *API) SetCollectTarget(addressbookID string) error {
	if a.extStore == nil {
		return fmt.Errorf("contacts.SetCollectTarget: store unavailable")
	}
	kv := a.extStore.KV()
	if addressbookID == "" {
		return kv.Set(collectAddressbookKey, "")
	}
	if _, err := a.collectSource(addressbookID); err != nil {
		return fmt.Errorf("contacts.SetCollectTarget: %w", err)
	}
	current, err := a.collectConfig()
	if err != nil {
		return fmt.Errorf("contacts.SetCollectTarget: %w", err)
	}
	if current.addressbookID == "" {
		if err := kv.Set(collectSinceKey, time.Now().Format(time.RFC3339Nano)); err != nil {
			return fmt.Errorf("contacts.SetCollectTarget: %w", err)
		}
	}
	return kv.Set(collectAddressbookKey, addressbookID)
}

// collectSource returns the source of an addressbook that can take new contacts.
func (a *API) collectSource(addressbookID string) (*carddav.Source, error) {
	if a.carddavStore == nil {
		return nil, errors.New("carddav store unavailable")
	}
	ab, err := a.carddavStore.GetAddressbook(addressbookID)
	if err != nil {
		return nil, err
	}
	if ab == nil || !ab.Enabled {
		return nil, errors.New("the address book is no longer available")
	}
	source, err := a.carddavStore.GetSourceForAddressbook(addressbookID)
	if err != nil {
		return nil, err
	}
	if source == nil || !source.Enabled || source.Type != carddav.SourceTypeCardDAV {
		return nil, errors.New("the contact source is not available")
	}
	if !source.Writable {
		return nil, fmt.Errorf("write access is not enabled for %q", source.Name)
	}
	return source, nil
}

// pendingCollected returns the collected contacts that still have to be moved.
func (a *API) pendingCollected(cfg collectConfig) ([]string, error) {
	if cfg.addressbookID == "" || a.localStore == nil {
		return nil, nil
	}
	return a.localStore.ListCollectedSince(cfg.since)
}

// moveCollected moves newly collected contacts to the chosen addressbook and
// returns how many local contacts it changed. Contacts it could not move stay
// local; the first error is returned.
func (a *API) moveCollected() (int, error) {
	cfg, err := a.collectConfig()
	if err != nil {
		return 0, err
	}
	ids, err := a.pendingCollected(cfg)
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	source, err := a.collectSource(cfg.addressbookID)
	if err != nil {
		return 0, err
	}
	if a.core == nil || a.core.Contacts() == nil {
		return 0, errors.New("core contacts unavailable")
	}
	// Another device may have added the same person, or an earlier attempt may
	// have reached the server without us seeing the answer. Syncing first makes
	// the duplicate check below reliable.
	if err := a.core.Contacts().SyncSource(source.ID); err != nil {
		return 0, fmt.Errorf("sync before moving collected contacts: %w", err)
	}
	client, _, err := a.cardDAVClientForAddressbook(cfg.addressbookID)
	if err != nil {
		return 0, err
	}

	moved := 0
	var firstErr error
	for _, id := range ids {
		if err := a.moveCollectedContact(id, cfg.addressbookID, client); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		moved++
	}
	return moved, firstErr
}

func (a *API) moveCollectedContact(id, addressbookID string, client *carddav.Client) error {
	rec, err := a.localStore.GetRecord(id)
	if err != nil {
		return err
	}
	// Deleted or changed since the list was read.
	if rec == nil || rec.Kind != "collected" || len(rec.Emails) == 0 {
		return nil
	}

	known, err := a.localStore.HasSyncedEmail(rec.Emails[0].Email)
	if err != nil {
		return err
	}
	if known && isEdited(rec) {
		// Keep what the user typed: it becomes an ordinary local contact.
		rec.Kind = "manual"
		return a.localStore.UpsertRecord(rec)
	}
	if known {
		return a.localStore.DeleteRecord(id)
	}

	// The copy keeps the usage counts, so autocomplete ranks it as before.
	remote := *rec
	remote.ID = ""
	remote.Kind = ""
	if remote.Fn == "" {
		remote.Fn = rec.Emails[0].Email
	}
	if _, err := a.carddavStore.CreateRecord(addressbookID, &remote, client); err != nil {
		return fmt.Errorf("save collected contact on the server: %w", err)
	}
	return a.localStore.DeleteRecord(id)
}

// isEdited reports whether the user changed an auto-collected contact by hand.
func isEdited(rec *contact.Record) bool {
	for _, e := range rec.Emails {
		if e.NameOverridden {
			return true
		}
	}
	return false
}

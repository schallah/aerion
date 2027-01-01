package backend

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"

	coreapi "github.com/hkdb/aerion/internal/core/api/v1"
	"github.com/hkdb/aerion/internal/extensions"
	"github.com/hkdb/aerion/internal/platform"

	"github.com/hkdb/aerion/extensions/mcp/protocol"
)

// extensionID is the key for the enabled state and the name of the
// extension's own database.
const extensionID = "mcp"

var errDisabled = errors.New("mcp: extension disabled")

// McpBridge is the MCP extension: the methods for its settings dialog
// (Mcp_*, bound through the embedding in App) and the server agents connect to.
// While the extension is disabled it is nothing but this struct.
type McpBridge struct {
	deps McpBridgeDeps

	mu     sync.Mutex // protects the fields below
	store  *extensions.Store
	server *protocol.Server
}

// McpBridgeDeps bundles what the host provides. Mail is only reached through
// Core.
type McpBridgeDeps struct {
	SettingsStore SettingsStore
	Paths         *platform.Paths
	Core          coreapi.Core
}

// SettingsStore tells whether the extension is enabled.
type SettingsStore interface {
	IsExtensionEnabled(id string) (bool, error)
}

// NewMcpBridge constructs the bridge. It opens nothing.
func NewMcpBridge(deps McpBridgeDeps) *McpBridge {
	return &McpBridge{deps: deps}
}

func (b *McpBridge) gateEnabled() bool {
	if b.deps.SettingsStore == nil {
		return false
	}
	enabled, err := b.deps.SettingsStore.IsExtensionEnabled(extensionID)
	return err == nil && enabled
}

// kv opens the extension's database on first use.
func (b *McpBridge) kv() (coreapi.KVStore, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.store == nil {
		if b.deps.Paths == nil {
			return nil, errors.New("mcp: missing paths")
		}
		store, err := extensions.OpenStore(b.deps.Paths.Data, extensionID, nil)
		if err != nil {
			return nil, err
		}
		b.store = store
	}
	return b.store.KV(), nil
}

func (b *McpBridge) start() error {
	if _, err := b.kv(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.server != nil {
		return nil
	}
	server, err := protocol.Listen(handler{b})
	if err != nil {
		return err
	}
	b.server = server
	b.deps.Core.Log().Info("Listening for AI agents")
	return nil
}

func (b *McpBridge) stop() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.server == nil {
		return
	}
	if err := b.server.Close(); err != nil {
		b.deps.Core.Log().Warn(fmt.Sprintf("Failed to close the agent socket: %v", err))
	}
	b.server = nil
	b.deps.Core.Log().Info("Stopped listening for AI agents")
}

// McpAccount is one account in the settings dialog.
type McpAccount struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Email   string `json:"email"`
	Allowed bool   `json:"allowed"`
}

// McpChoice is an address book or a calendar in the settings dialog. The
// contacts stored on this computer have the ID "local" and no name.
type McpChoice struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Source  string `json:"source"` // what a calendar belongs to
	Allowed bool   `json:"allowed"`
}

// McpSettings is what the settings dialog shows.
type McpSettings struct {
	Level        string       `json:"level"` // "read", "drafts" or "organize"
	Accounts     []McpAccount `json:"accounts"`
	AddressBooks []McpChoice  `json:"addressBooks"` // those without a mail account
	CalendarOn   bool         `json:"calendarOn"`   // the Calendar extension is enabled
	Calendars    []McpChoice  `json:"calendars"`
	Command      string       `json:"command"` // starts the MCP server for an agent
}

// Mcp_GetSettings returns the current settings.
func (b *McpBridge) Mcp_GetSettings() (*McpSettings, error) {
	out := &McpSettings{Accounts: []McpAccount{}, AddressBooks: []McpChoice{}, Calendars: []McpChoice{}}
	if !b.gateEnabled() {
		return out, nil
	}
	kv, err := b.kv()
	if err != nil {
		return nil, err
	}
	current, err := loadAccess(kv)
	if err != nil {
		return nil, err
	}
	accounts, err := b.deps.Core.Mail().ListAccounts()
	if err != nil {
		return nil, err
	}
	out.Level, out.Command = string(current.level), agentCommand()
	for _, acc := range accounts {
		out.Accounts = append(out.Accounts, McpAccount{
			ID: acc.ID, Name: acc.Name, Email: acc.Email, Allowed: slices.Contains(current.accounts, acc.ID),
		})
	}

	sources, err := b.deps.Core.Contacts().ListSources()
	if err != nil {
		return nil, err
	}
	sources = append([]coreapi.ContactSource{{ID: localBook}}, sources...)
	for _, src := range sources {
		if src.AccountID == "" { // the others go with their account
			out.AddressBooks = append(out.AddressBooks, McpChoice{
				ID: src.ID, Name: src.Name, Allowed: slices.Contains(current.books, src.ID),
			})
		}
	}

	calendar := publishedCalendar(b.deps.Core)
	if calendar == nil {
		return out, nil
	}
	out.CalendarOn = true
	calendars, err := calendar.ListCalendars()
	if err != nil {
		return nil, err
	}
	for _, cal := range calendars {
		out.Calendars = append(out.Calendars, McpChoice{
			ID: cal.ID, Name: cal.Name, Source: cal.SourceName, Allowed: slices.Contains(current.calendars, cal.ID),
		})
	}
	return out, nil
}

// Mcp_SetLevel sets what agents may do.
func (b *McpBridge) Mcp_SetLevel(level string) error {
	if !b.gateEnabled() {
		return errDisabled
	}
	kv, err := b.kv()
	if err != nil {
		return err
	}
	return saveLevel(kv, Level(level))
}

// Mcp_SetAccounts sets the accounts agents may work with.
func (b *McpBridge) Mcp_SetAccounts(accountIDs []string) error {
	return b.setIDs(keyAccounts, accountIDs)
}

// Mcp_SetAddressBooks sets which address books without a mail account agents
// may search. Those with one go with the account.
func (b *McpBridge) Mcp_SetAddressBooks(ids []string) error {
	return b.setIDs(keyBooks, ids)
}

// Mcp_SetCalendars sets the calendars agents may read.
func (b *McpBridge) Mcp_SetCalendars(ids []string) error {
	return b.setIDs(keyCalendars, ids)
}

func (b *McpBridge) setIDs(key string, ids []string) error {
	if !b.gateEnabled() {
		return errDisabled
	}
	kv, err := b.kv()
	if err != nil {
		return err
	}
	return saveIDs(kv, key, ids)
}

// agentCommand returns the command an AI agent has to start to connect.
func agentCommand() string {
	if platform.IsFlatpak() {
		return "flatpak run " + os.Getenv("FLATPAK_ID") + " --mcp"
	}
	// Inside an AppImage the executable path is a temporary mount.
	path := os.Getenv("APPIMAGE")
	if path == "" {
		path, _ = os.Executable()
	}
	if path == "" {
		path = "aerion"
	}
	if strings.ContainsAny(path, " \t") {
		path = `"` + path + `"`
	}
	return path + " --mcp"
}

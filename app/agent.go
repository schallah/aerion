package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/hkdb/aerion/internal/logging"
	"github.com/hkdb/aerion/internal/mcp"
	"github.com/hkdb/aerion/internal/platform"
	"github.com/hkdb/aerion/internal/settings"
)

// ============================================================================
// AI agent access: tool calls from `aerion --mcp` (see internal/mcp)
// ============================================================================

// GetAgentAccess returns what AI agents may do: "off", "drafts" or "organize".
func (a *App) GetAgentAccess() (string, error) {
	return a.settingsStore.GetAgentAccess()
}

// SetAgentAccess sets what AI agents may do and starts or stops listening.
func (a *App) SetAgentAccess(level string) error {
	if err := a.settingsStore.SetAgentAccess(level); err != nil {
		return err
	}
	return a.applyAgentAccess()
}

// GetAgentCommand returns the command an AI agent has to start to connect.
func (a *App) GetAgentCommand() string {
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

// applyAgentAccess listens for agents exactly while access is switched on.
func (a *App) applyAgentAccess() error {
	log := logging.WithComponent("app.agent")

	level, err := a.settingsStore.GetAgentAccess()
	if err != nil {
		log.Error().Err(err).Msg("Failed to read agent access setting, keeping agents out")
	}
	if level == settings.AgentAccessOff {
		a.stopAgentServer()
		return err
	}

	a.agentServerMu.Lock()
	defer a.agentServerMu.Unlock()
	if a.agentServer != nil {
		return nil
	}
	server, err := mcp.Listen(a.ctx, a.handleAgentCall)
	if err != nil {
		log.Error().Err(err).Msg("Failed to listen for AI agents")
		return err
	}
	a.agentServer = server
	log.Info().Str("access", level).Msg("Listening for AI agents")
	return nil
}

func (a *App) stopAgentServer() {
	a.agentServerMu.Lock()
	defer a.agentServerMu.Unlock()
	if a.agentServer == nil {
		return
	}
	log := logging.WithComponent("app.agent")
	if err := a.agentServer.Close(); err != nil {
		log.Warn().Err(err).Msg("Failed to close agent socket")
	}
	a.agentServer = nil
	log.Info().Msg("Stopped listening for AI agents")
}

// handleAgentCall checks the access level and runs one tool call. The level is
// read on every call, so lowering it takes effect at once.
func (a *App) handleAgentCall(ctx context.Context, name string, arguments json.RawMessage) (result any, err error) {
	log := logging.WithComponent("app.agent")
	start := time.Now()

	// The deferred order matters: recoverPanic swallows the panic, so set the
	// error first and clear it only when the call really returned.
	err = errors.New("internal error in Aerion")
	defer recoverPanic("app.agent", name)

	tool, ok := mcp.FindTool(name)
	if !ok {
		return nil, fmt.Errorf("unknown tool: %s", name)
	}
	level, levelErr := a.settingsStore.GetAgentAccess()
	if levelErr != nil || level == settings.AgentAccessOff {
		return nil, mcp.ErrUnavailable
	}
	if tool.Organize && level != settings.AgentAccessOrganize {
		return nil, errors.New("the user allows agents to read mail and write drafts only; organizing mail can be allowed under Settings > General > AI agents")
	}

	value, callErr := a.runAgentTool(ctx, name, arguments)
	// Never log arguments or results: they are the user's mail.
	log.Info().Str("tool", name).Bool("ok", callErr == nil).Dur("elapsed", time.Since(start)).Msg("Agent tool call")
	return value, callErr
}

func (a *App) runAgentTool(ctx context.Context, name string, arguments json.RawMessage) (any, error) {
	switch name {
	case mcp.ToolListAccounts:
		return a.agentListAccounts()
	case mcp.ToolListFolders:
		return withArgs(arguments, a.agentListFolders)
	case mcp.ToolListMessages:
		return withArgs(arguments, a.agentListMessages)
	case mcp.ToolSearchMessages:
		return withArgs(arguments, func(args agentSearchArgs) (any, error) { return a.agentSearchMessages(ctx, args) })
	case mcp.ToolGetMessage:
		return withArgs(arguments, a.agentGetMessage)
	case mcp.ToolGetThread:
		return withArgs(arguments, a.agentGetThread)
	case mcp.ToolGetAttachment:
		return withArgs(arguments, func(args agentAttachmentArgs) (any, error) { return a.agentGetAttachment(ctx, args) })
	case mcp.ToolSearchContacts:
		return withArgs(arguments, a.agentSearchContacts)
	case mcp.ToolCreateDraft:
		return withArgs(arguments, func(args agentDraftArgs) (any, error) { return a.agentCreateDraft(ctx, args) })
	case mcp.ToolCreateReplyDraft:
		return withArgs(arguments, func(args agentReplyArgs) (any, error) { return a.agentCreateReplyDraft(ctx, args) })
	case mcp.ToolUpdateDraft:
		return withArgs(arguments, func(args agentUpdateDraftArgs) (any, error) { return a.agentUpdateDraft(ctx, args) })
	case mcp.ToolMarkMessages:
		return withArgs(arguments, a.agentMarkMessages)
	case mcp.ToolMoveMessages:
		return withArgs(arguments, a.agentMoveMessages)
	case mcp.ToolArchiveMessages:
		return withArgs(arguments, a.agentArchiveMessages)
	case mcp.ToolTrashMessages:
		return withArgs(arguments, a.agentTrashMessages)
	default:
		return nil, fmt.Errorf("unknown tool: %s", name)
	}
}

// withArgs decodes tool arguments strictly, so a misspelled parameter is
// reported instead of ignored, and passes them to run.
func withArgs[T any](arguments json.RawMessage, run func(T) (any, error)) (any, error) {
	var args T
	decoder := json.NewDecoder(bytes.NewReader(arguments))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&args); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	return run(args)
}

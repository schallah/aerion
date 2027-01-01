package backend

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime/debug"
	"time"

	"github.com/hkdb/aerion/extensions/mcp/protocol"
	coreapi "github.com/hkdb/aerion/internal/core/api/v1"
)

// Serve is `aerion --mcp`: it connects the agent on in and out with the running
// app. It needs neither the database nor a window.
func Serve(ctx context.Context, in io.Reader, out io.Writer, version string) error {
	return protocol.Serve(ctx, in, out, protocol.Options{
		Name:         "aerion",
		Title:        "Aerion",
		Version:      version,
		Instructions: instructions,
		Tools:        toolsFor(LevelOrganize),
		List:         protocol.List,
		Call:         protocol.Call,
	})
}

// handler answers the bridge processes in the running app. It is a type of its
// own because every exported method of McpBridge would be bound to the frontend.
type handler struct{ b *McpBridge }

func (h handler) access() (access, error) {
	if !h.b.gateEnabled() {
		return access{}, protocol.ErrUnavailable
	}
	kv, err := h.b.kv()
	if err != nil {
		return access{}, err
	}
	return loadAccess(kv)
}

// Tools returns the tools the user's level allows.
func (h handler) Tools() []protocol.Tool {
	current, err := h.access()
	if err != nil {
		return []protocol.Tool{}
	}
	return toolsFor(current.level)
}

// Call checks level and accounts and runs one tool.
func (h handler) Call(ctx context.Context, name string, arguments json.RawMessage) (result any, err error) {
	log := h.b.deps.Core.Log()
	start := time.Now()
	defer func() {
		if r := recover(); r != nil {
			log.Error(fmt.Sprintf("Agent tool %s panicked: %v\n%s", name, r, debug.Stack()))
			result, err = nil, errors.New("internal error in Aerion")
		}
	}()

	t, ok := findTool(name)
	if !ok {
		return nil, fmt.Errorf("unknown tool: %s", name)
	}
	current, err := h.access()
	if err != nil {
		return nil, err
	}
	if !current.level.allows(t.level) {
		return nil, fmt.Errorf("the user does not allow agents to use %s; the access level can be changed under Settings > Extensions > AI Agents (MCP) > Edit", name)
	}

	switch t.area {
	case areaCalendar:
		result, err = runCalendar(h.b.deps.Core, current, name, arguments)
	default:
		result, err = runMail(ctx, h.b.deps.Core, current, t, arguments)
	}
	// Never log arguments or results: they are the user's mail.
	log.Info(fmt.Sprintf("Agent tool call %s: ok=%t after %s", name, err == nil, time.Since(start).Round(time.Millisecond)))
	return result, err
}

func runCalendar(core coreapi.Core, current access, name string, arguments json.RawMessage) (any, error) {
	d, err := openDiary(core, current.calendars)
	if err != nil {
		return nil, err
	}
	switch name {
	case toolListCalendars:
		return d.listCalendars()
	case toolListEvents:
		return withArgs(arguments, d.listEvents)
	case toolGetEvent:
		return withArgs(arguments, d.getEvent)
	default:
		return nil, fmt.Errorf("unknown tool: %s", name)
	}
}

func runMail(ctx context.Context, core coreapi.Core, current access, t tool, arguments json.RawMessage) (any, error) {
	box, err := openMailbox(core, current)
	if err != nil {
		return nil, err
	}
	if t.area == areaMail && len(box.accounts) == 0 {
		return nil, errNoAccounts
	}
	return box.run(ctx, t.Name, arguments)
}

func (m *mailbox) run(ctx context.Context, name string, arguments json.RawMessage) (any, error) {
	switch name {
	case toolListAccounts:
		return m.listAccounts()
	case toolListFolders:
		return withArgs(arguments, m.listFolders)
	case toolListMessages:
		return withArgs(arguments, m.listMessages)
	case toolSearchMessages:
		return withArgs(arguments, func(args searchArgs) (any, error) { return m.searchMessages(ctx, args) })
	case toolGetMessage:
		return withArgs(arguments, m.getMessage)
	case toolGetThread:
		return withArgs(arguments, m.getThread)
	case toolGetAttachment:
		return withArgs(arguments, func(args attachmentArgs) (any, error) { return m.getAttachment(ctx, args) })
	case toolSearchContacts:
		return withArgs(arguments, m.searchContacts)
	case toolCreateDraft:
		return withArgs(arguments, func(args draftArgs) (any, error) { return m.createDraft(ctx, args) })
	case toolCreateReplyDraft:
		return withArgs(arguments, func(args replyArgs) (any, error) { return m.createReplyDraft(ctx, args) })
	case toolUpdateDraft:
		return withArgs(arguments, func(args updateDraftArgs) (any, error) { return m.updateDraft(ctx, args) })
	case toolMarkMessages:
		return withArgs(arguments, m.markMessages)
	case toolMoveMessages:
		return withArgs(arguments, m.moveMessages)
	case toolArchiveMessages:
		return withArgs(arguments, m.archiveMessages)
	case toolTrashMessages:
		return withArgs(arguments, m.trashMessages)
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

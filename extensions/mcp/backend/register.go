package backend

import (
	"errors"

	"github.com/hkdb/aerion/extensions/mcp"
	coreapi "github.com/hkdb/aerion/internal/core/api/v1"
)

// Extension is the MCP extension's lifecycle handle. Unlike extensions that
// only answer the frontend it also runs something while enabled: the socket AI
// agents connect to. See coreapi.Runner.
type Extension struct {
	manifest coreapi.Manifest
	bridge   *McpBridge
}

var (
	_ coreapi.Extension = (*Extension)(nil)
	_ coreapi.Runner    = (*Extension)(nil)
)

// NewExtension constructs the lifecycle handle. It does nothing until the host
// has attached the bridge.
func NewExtension() *Extension {
	return &Extension{manifest: mcp.Manifest()}
}

// Attach tells the handle which bridge to start and stop.
func (e *Extension) Attach(bridge *McpBridge) { e.bridge = bridge }

// Manifest returns the parsed manifest embedded at build time.
func (e *Extension) Manifest() coreapi.Manifest { return e.manifest }

// Register has nothing to register: no rail tab, no account hook. The settings
// dialog is dispatched by extension ID in the frontend.
func (e *Extension) Register(coreapi.Core) (coreapi.Unregister, error) {
	return func() {}, nil
}

// Start listens for agents.
func (e *Extension) Start() error {
	if e.bridge == nil {
		return errors.New("mcp: no bridge attached")
	}
	return e.bridge.start()
}

// Stop shuts agents out. A call that is still running is not waited for, but
// its result is dropped.
func (e *Extension) Stop() {
	if e.bridge != nil {
		e.bridge.stop()
	}
}

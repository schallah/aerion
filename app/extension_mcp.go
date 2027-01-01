package app

import (
	"context"
	"os"

	extmcpbe "github.com/hkdb/aerion/extensions/mcp/backend"
)

// initMcpExtension wires the MCP extension's Bridge into App during Startup.
// Nothing is opened here; the host starts the extension after Startup if it is
// enabled (see startExtensions).
func (a *App) initMcpExtension() {
	a.McpBridge = extmcpbe.NewMcpBridge(extmcpbe.McpBridgeDeps{
		SettingsStore: a.settingsStore,
		Paths:         a.paths,
		Core:          newCoreForExtension(a, a.mcpExt),
	})
	a.mcpExt.Attach(a.McpBridge)
}

// ServeMCP is `aerion --mcp`: a process without a window that connects an AI
// agent on stdin/stdout with the running app.
func ServeMCP() error {
	return extmcpbe.Serve(context.Background(), os.Stdin, os.Stdout, Version)
}

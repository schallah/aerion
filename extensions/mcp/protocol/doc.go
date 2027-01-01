// Package protocol speaks the Model Context Protocol
// (https://modelcontextprotocol.io). It knows nothing about mail.
//
// Two processes are involved. An AI agent starts `aerion --mcp`, a windowless
// bridge that speaks MCP on stdin/stdout (Serve). It asks the running main
// window for the tools on offer and passes each tool call on to it, over a
// per-user socket or named pipe (List, Call and Server). There is no network
// port, and the main window only listens while the extension is enabled.
package protocol

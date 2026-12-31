// Package mcp lets a local AI agent work with the mail in a running Aerion
// through the Model Context Protocol (https://modelcontextprotocol.io).
//
// Two processes are involved. The agent starts `aerion --mcp`, a windowless
// bridge that speaks MCP on stdin/stdout (Serve). Each tool call is passed on
// to the running main window over a per-user socket or named pipe (Call and
// Server), where the app layer carries it out with the same code the UI uses.
//
// The main window only listens while the user has switched agent access on, and
// it decides what is allowed on every call. There is deliberately no tool that
// sends mail or deletes it permanently.
package mcp

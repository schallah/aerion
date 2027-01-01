package protocol

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
)

// protocolVersions lists the MCP revisions this server can speak, newest
// first. The parts used here are identical in all of them.
var protocolVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

// JSON-RPC 2.0 error codes.
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
)

// Caller runs one tool call and returns its result.
type Caller func(ctx context.Context, tool string, arguments json.RawMessage) ([]Content, error)

// Lister returns the tools on offer.
type Lister func(ctx context.Context) ([]Tool, error)

// Options describe the server to the agent.
type Options struct {
	Name, Title, Version string
	// Instructions are handed to the agent when it connects.
	Instructions string
	// Tools are all tools there are. They are listed when List fails, because
	// agents ask only once, often before the app is running. Calls that are not
	// allowed then fail with an explanation.
	Tools []Tool
	List  Lister
	Call  Caller
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolResult struct {
	Content []Content `json:"content"`
	IsError bool      `json:"isError"`
}

// Serve speaks MCP over in/out (one JSON message per line) until in is closed,
// then waits for calls still running.
func Serve(ctx context.Context, in io.Reader, out io.Writer, options Options) error {
	s := &stdioServer{encoder: json.NewEncoder(out), options: options}
	s.encoder.SetEscapeHTML(false)
	defer s.running.Wait()

	reader := bufio.NewReader(in)
	for {
		line, err := reader.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 {
			s.handleLine(ctx, line)
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("failed to read request: %w", err)
		}
	}
}

type stdioServer struct {
	encoder *json.Encoder
	mu      sync.Mutex // protects encoder writes
	running sync.WaitGroup
	options Options
}

func (s *stdioServer) reply(id json.RawMessage, result any, rpcErr *rpcError) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// A failed write means the agent is gone; the read loop ends on its own.
	_ = s.encoder.Encode(rpcResponse{JSONRPC: "2.0", ID: id, Result: result, Error: rpcErr})
}

func (s *stdioServer) handleLine(ctx context.Context, line []byte) {
	if !json.Valid(line) {
		s.reply(nil, nil, &rpcError{codeParseError, "invalid JSON"})
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(line, &req); err != nil || req.JSONRPC != "2.0" {
		s.reply(req.ID, nil, &rpcError{codeInvalidRequest, "not a JSON-RPC 2.0 request"})
		return
	}
	// Notifications (no id) and stray responses (no method) need no answer.
	if len(req.ID) == 0 || req.Method == "" {
		return
	}

	switch req.Method {
	case "initialize":
		s.reply(req.ID, s.initialize(req.Params), nil)
	case "ping":
		s.reply(req.ID, struct{}{}, nil)
	case "tools/list":
		s.reply(req.ID, map[string]any{"tools": s.listTools(ctx)}, nil)
	case "tools/call":
		s.callTool(ctx, req)
	default:
		s.reply(req.ID, nil, &rpcError{codeMethodNotFound, "unknown method: " + req.Method})
	}
}

func (s *stdioServer) initialize(params json.RawMessage) map[string]any {
	var requested struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	// Unreadable params leave the version empty, which selects the newest.
	_ = json.Unmarshal(params, &requested)
	version := protocolVersions[0]
	if slices.Contains(protocolVersions, requested.ProtocolVersion) {
		version = requested.ProtocolVersion
	}
	return map[string]any{
		"protocolVersion": version,
		"capabilities":    map[string]any{"tools": struct{}{}},
		"serverInfo":      map[string]any{"name": s.options.Name, "title": s.options.Title, "version": s.options.Version},
		"instructions":    s.options.Instructions,
	}
}

func (s *stdioServer) listTools(ctx context.Context) []Tool {
	tools, err := s.options.List(ctx)
	if err != nil {
		tools = s.options.Tools
	}
	if tools == nil {
		tools = []Tool{} // the protocol requires a list
	}
	return tools
}

// callTool runs the call in the background so a slow server search does not
// hold up other requests.
func (s *stdioServer) callTool(ctx context.Context, req rpcRequest) {
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		s.reply(req.ID, nil, &rpcError{codeInvalidParams, "invalid tool call"})
		return
	}
	if !slices.ContainsFunc(s.options.Tools, func(t Tool) bool { return t.Name == params.Name }) {
		s.reply(req.ID, nil, &rpcError{codeInvalidParams, "unknown tool: " + params.Name})
		return
	}

	s.running.Add(1)
	go func() {
		defer s.running.Done()
		result, err := s.options.Call(ctx, params.Name, params.Arguments)
		if err != nil {
			s.reply(req.ID, toolResult{Content: []Content{TextContent(err.Error())}, IsError: true}, nil)
			return
		}
		s.reply(req.ID, toolResult{Content: result}, nil)
	}()
}

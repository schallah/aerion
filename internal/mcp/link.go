package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

const (
	dialTimeout    = 3 * time.Second
	requestTimeout = 10 * time.Second // reading the request once connected
	callTimeout    = 2 * time.Minute  // the whole call, seen from the bridge
	maxRequestSize = 4 << 20
)

// ErrUnavailable tells the agent (and through it the user) what to do when
// nothing answers on the socket.
var ErrUnavailable = errors.New("cannot reach Aerion: start the app and allow access under Settings > General > AI agents")

// linkRequest and linkResponse travel between bridge and main window, one of
// each per connection.
type linkRequest struct {
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

type linkResponse struct {
	Content []Content `json:"content,omitempty"`
	Error   string    `json:"error,omitempty"`
}

// Handler carries out a tool call in the main window. Its result is encoded as
// JSON text unless it already is []Content.
type Handler func(ctx context.Context, tool string, arguments json.RawMessage) (any, error)

// Server accepts tool calls from bridges on this computer.
type Server struct {
	listener net.Listener
	handler  Handler
	ctx      context.Context
	cancel   context.CancelFunc
	done     chan struct{} // closed when the accept loop has ended
}

// Listen starts accepting tool calls on the per-user address.
func Listen(ctx context.Context, handler Handler) (*Server, error) {
	listener, err := listen()
	if err != nil {
		return nil, err
	}
	return newServer(ctx, listener, handler), nil
}

func newServer(ctx context.Context, listener net.Listener, handler Handler) *Server {
	s := &Server{listener: listener, handler: handler, done: make(chan struct{})}
	s.ctx, s.cancel = context.WithCancel(ctx)
	go func() {
		defer close(s.done)
		s.accept()
	}()
	return s
}

// Close stops accepting calls and cancels running ones. It does not wait for
// them, because a call may be stuck on a slow mail server; their results are
// dropped instead of being handed out.
func (s *Server) Close() error {
	s.cancel()
	err := s.listener.Close()
	<-s.done
	return err
}

func (s *Server) accept() {
	for {
		conn, err := s.listener.Accept()
		if s.ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
			if conn != nil {
				conn.Close()
			}
			return
		}
		if err != nil {
			// Out of file descriptors or similar: wait instead of spinning.
			time.Sleep(100 * time.Millisecond)
			continue
		}
		go s.serve(conn)
	}
}

func (s *Server) serve(conn net.Conn) {
	defer conn.Close()

	_ = conn.SetReadDeadline(time.Now().Add(requestTimeout))
	var req linkRequest
	if err := json.NewDecoder(io.LimitReader(conn, maxRequestSize)).Decode(&req); err != nil {
		s.respond(conn, linkResponse{Error: "unreadable or oversized request"})
		return
	}

	result, err := s.handler(s.ctx, req.Tool, req.Arguments)
	if s.ctx.Err() != nil {
		return // access was withdrawn meanwhile
	}
	if err != nil {
		s.respond(conn, linkResponse{Error: err.Error()})
		return
	}
	content, err := toContent(result)
	if err != nil {
		s.respond(conn, linkResponse{Error: fmt.Sprintf("failed to encode result: %v", err)})
		return
	}
	s.respond(conn, linkResponse{Content: content})
}

func (s *Server) respond(conn net.Conn, resp linkResponse) {
	_ = conn.SetWriteDeadline(time.Now().Add(requestTimeout))
	data, err := encode(resp)
	if err != nil {
		return
	}
	// A failed write means the bridge is gone; there is nobody left to tell.
	_, _ = conn.Write(data)
}

// encode is json.Marshal without HTML escaping, which would only cost the
// agent tokens ("<" is common in addresses).
func encode(value any) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(buf.Bytes()), nil
}

// Call passes one tool call to the running main window. It is the Caller used
// by `aerion --mcp`.
func Call(ctx context.Context, tool string, arguments json.RawMessage) ([]Content, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()

	dialCtx, dialCancel := context.WithTimeout(ctx, dialTimeout)
	defer dialCancel()
	conn, err := dial(dialCtx)
	if err != nil {
		return nil, ErrUnavailable
	}
	return exchange(ctx, conn, linkRequest{Tool: tool, Arguments: arguments})
}

func exchange(ctx context.Context, conn net.Conn, req linkRequest) ([]Content, error) {
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	data, err := encode(req)
	if err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	if len(data) > maxRequestSize {
		return nil, errors.New("the request is too large")
	}
	if _, err := conn.Write(data); err != nil {
		return nil, fmt.Errorf("failed to reach Aerion: %w", err)
	}
	var resp linkResponse
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		if ctx.Err() != nil {
			return nil, errors.New("Aerion took too long to answer")
		}
		return nil, errors.New("Aerion closed the connection before answering")
	}
	if resp.Error != "" {
		return nil, errors.New(resp.Error)
	}
	return resp.Content, nil
}

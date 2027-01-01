//go:build linux || darwin

package protocol

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// useSocketDir points the per-user socket directory at a short temp path
// (socket paths are limited to about 100 bytes).
func useSocketDir(t *testing.T) {
	t.Helper()
	dir, err := os.MkdirTemp("", "mcp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("XDG_RUNTIME_DIR", dir)
}

// testHandler offers one tool and runs the function for every call.
type testHandler func(ctx context.Context, tool string, arguments json.RawMessage) (any, error)

func (testHandler) Tools() []Tool { return testTools[:1] }
func (h testHandler) Call(ctx context.Context, tool string, arguments json.RawMessage) (any, error) {
	return h(ctx, tool, arguments)
}

func TestLinkRoundTrip(t *testing.T) {
	useSocketDir(t)
	server, err := Listen(testHandler(func(_ context.Context, tool string, arguments json.RawMessage) (any, error) {
		if tool == "fail" {
			return nil, errors.New("not allowed")
		}
		if tool == "file" {
			return []Content{TextContent("info"), FileContent("aerion://x", "application/pdf", []byte("%PDF\x00"))}, nil
		}
		return map[string]any{"tool": tool, "arguments": arguments, "text": "a <b@c>"}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	if tools, err := List(context.Background()); err != nil || len(tools) != 1 || tools[0].Name != "list_folders" {
		t.Errorf("tools = %v, %v", tools, err)
	}
	result, err := Call(context.Background(), "echo", json.RawMessage(`{"x":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"arguments":{"x":1},"text":"a <b@c>","tool":"echo"}`; len(result) != 1 || result[0].Text != want {
		t.Errorf("result = %v, want %s", result, want)
	}
	result, err = Call(context.Background(), "file", nil)
	if err != nil || len(result) != 2 || string(result[1].Resource.Blob) != "%PDF\x00" {
		t.Errorf("file = %v, %v", result, err)
	}
	if _, err := Call(context.Background(), "fail", nil); err == nil || err.Error() != "not allowed" {
		t.Errorf("error = %v, want the handler's own text", err)
	}
	if _, err := Call(context.Background(), "echo", json.RawMessage(`"`+strings.Repeat("x", maxRequestSize)+`"`)); err == nil {
		t.Error("an oversized request must be refused")
	}
}

func TestCallWithoutServer(t *testing.T) {
	useSocketDir(t)
	if _, err := Call(context.Background(), "echo", nil); !errors.Is(err, ErrUnavailable) {
		t.Errorf("error = %v, want ErrUnavailable", err)
	}
	if _, err := List(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Errorf("list error = %v, want ErrUnavailable", err)
	}
}

// Switching access off must not wait for a stuck call, nor hand out its result.
func TestCloseDropsRunningCall(t *testing.T) {
	useSocketDir(t)
	started, release := make(chan struct{}), make(chan struct{})
	server, err := Listen(testHandler(func(context.Context, string, json.RawMessage) (any, error) {
		close(started)
		<-release
		return "secret", nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	outcome := make(chan error, 1)
	go func() {
		_, err := Call(context.Background(), "slow", nil)
		outcome <- err
	}()
	<-started

	closed := make(chan struct{})
	go func() {
		_ = server.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close waits for a running call")
	}
	close(release)
	if err := <-outcome; err == nil {
		t.Error("the result was delivered after access was switched off")
	}
	if _, err := Call(context.Background(), "slow", nil); !errors.Is(err, ErrUnavailable) {
		t.Errorf("error = %v, want ErrUnavailable", err)
	}
}

func TestListenReplacesStaleSocket(t *testing.T) {
	useSocketDir(t)
	path, err := socketPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	server, err := Listen(nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = server.Close()
}

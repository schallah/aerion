//go:build linux || darwin

package protocol

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"

	"github.com/hkdb/aerion/internal/platform"
)

// socketPath lies in the verified per-user directory (owner and mode 0700
// checked), next to the composer and single-instance sockets.
func socketPath() (string, error) {
	dir, err := platform.SocketDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "mcp.sock"), nil
}

func listen() (net.Listener, error) {
	path, err := socketPath()
	if err != nil {
		return nil, err
	}
	// The single-instance lock guarantees that a leftover file is stale.
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("failed to remove stale socket: %w", err)
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("failed to listen on socket: %w", err)
	}
	return listener, nil
}

func dial(ctx context.Context) (net.Conn, error) {
	path, err := socketPath()
	if err != nil {
		return nil, err
	}
	var dialer net.Dialer
	return dialer.DialContext(ctx, "unix", path)
}

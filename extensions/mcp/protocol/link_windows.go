//go:build windows

package protocol

import (
	"context"
	"fmt"
	"net"
	"os/user"

	"github.com/Microsoft/go-winio"
)

// pipeAddress returns the pipe name and the user's SID, which is part of the
// name and the only identity the pipe admits.
func pipeAddress() (name, sid string, err error) {
	current, err := user.Current()
	if err != nil {
		return "", "", fmt.Errorf("failed to get current user: %w", err)
	}
	return `\\.\pipe\aerion-mcp-` + current.Uid, current.Uid, nil
}

func listen() (net.Listener, error) {
	name, sid, err := pipeAddress()
	if err != nil {
		return nil, err
	}
	// Protected DACL with a single entry: full access for this user.
	listener, err := winio.ListenPipe(name, &winio.PipeConfig{SecurityDescriptor: "D:P(A;;GA;;;" + sid + ")"})
	if err != nil {
		return nil, fmt.Errorf("failed to listen on pipe: %w", err)
	}
	return listener, nil
}

func dial(ctx context.Context) (net.Conn, error) {
	name, _, err := pipeAddress()
	if err != nil {
		return nil, err
	}
	return winio.DialPipeContext(ctx, name)
}

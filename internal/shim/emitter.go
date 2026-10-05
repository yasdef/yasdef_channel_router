package shim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// channelNotificationMethod is the notification Claude Code turns into a
// <channel> event (channel-shim.md §1.4).
const channelNotificationMethod = "notifications/claude/channel"

var errNotConnected = errors.New("mcp connection not established")

// channelTransport keeps the connection the SDK serves on, because the SDK
// has no API for sending a custom notification (D-4). The connection is
// returned unwrapped so the SDK still sees its own optional interfaces.
type channelTransport struct {
	inner mcp.Transport

	mu   sync.Mutex
	conn mcp.Connection
}

// Connect implements mcp.Transport.
func (t *channelTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	conn, err := t.inner.Connect(ctx)
	if err != nil {
		return nil, fmt.Errorf("connect stdio: %w", err)
	}
	t.mu.Lock()
	t.conn = conn
	t.mu.Unlock()
	return conn, nil
}

type channelParams struct {
	Content string `json:"content"`
}

// emit writes one notifications/claude/channel message. Connection.Write is
// documented as safe for concurrent calls, so this needs no lock of its own.
func (t *channelTransport) emit(ctx context.Context, content string) error {
	t.mu.Lock()
	conn := t.conn
	t.mu.Unlock()
	if conn == nil {
		return errNotConnected
	}

	params, err := json.Marshal(channelParams{Content: content})
	if err != nil {
		return fmt.Errorf("encode channel notification: %w", err)
	}
	// No ID: a JSON-RPC notification, which Claude Code never answers.
	msg := &jsonrpc.Request{Method: channelNotificationMethod, Params: params}
	if err := conn.Write(ctx, msg); err != nil {
		return fmt.Errorf("write channel notification: %w", err)
	}
	return nil
}

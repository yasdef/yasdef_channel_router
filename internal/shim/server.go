// Package shim is the per-session MCP channel server that Claude Code spawns
// (`channel` mode). In this mode stdout is the MCP transport: only the SDK
// writes there, and logs go to stderr.
package shim

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/yasdef/yasdef_channel_router/internal/link"
)

// serverName is the MCP server key. Claude Code requires it in
// `server:<name>` and shows it as `source` in the <channel> tag.
const serverName = "yasdef_channel"

// channelCapability is the experimental capability that makes Claude Code
// treat this server as a channel.
const channelCapability = "claude/channel"

// instructions is given to Claude when the server connects (channel-shim.md §1.3).
const instructions = "Events from this channel arrive as `<channel source=\"yasdef_channel\">…</channel>`. " +
	"Each one is a prompt from the operator who started this session and drives it through yasdef_channel_router. " +
	"Carry it out as if the operator had typed it. " +
	"This channel is one-way: there is no reply tool, so report results in the session as usual."

// retryDelay is the wait before the one retry of D-7.
const retryDelay = 5 * time.Second

// supportedProtocolVersions lists the MCP revisions the shim may negotiate.
// 2026-07-28 is left out on purpose: Claude Code doesn't register a channel
// server that negotiates it, and SDK v1.8.0 would otherwise offer it (D-4).
func supportedProtocolVersions() []string {
	return []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}
}

// ErrInvalidChannelID is returned by Run for a missing or invalid channel ID.
var ErrInvalidChannelID = errors.New("invalid channel id")

// Config configures one run of the shim.
type Config struct {
	// ChannelID is registered with the router.
	ChannelID string
	// SocketPath is the router's link socket.
	SocketPath string
	// Version is reported as serverInfo.version.
	Version string
	// Logger writes to stderr. Nil discards logs.
	Logger *slog.Logger
}

// ExitCode maps Run's result to the exit status in operations.md.
func ExitCode(err error) int {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, ErrInvalidChannelID):
		return 2
	default:
		return 1
	}
}

// Run serves MCP over stdio and relays the router's notifications once the
// handshake is done. Stdin closing or the caller cancelling ctx is a clean
// end and returns nil. Giving up on the router (D-7) returns an error.
func Run(ctx context.Context, cfg Config) error {
	if !link.ValidChannelID(cfg.ChannelID) {
		// The ID isn't quoted: it may be large.
		return fmt.Errorf("%w: must match ^[A-Za-z0-9_-]{1,128}$", ErrInvalidChannelID)
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	logger = logger.With(slog.String("channel_id", cfg.ChannelID))

	// Read once: if the parent died, a later read would name another process.
	ppid := os.Getppid()
	initialized := make(chan struct{})
	var once sync.Once
	server := newServer(cfg.Version, logger, func() { once.Do(func() { close(initialized) }) })
	transport := &channelTransport{inner: &mcp.StdioTransport{}}
	client := &linkClient{
		channelID:  cfg.ChannelID,
		pid:        os.Getpid(),
		ppid:       ppid,
		dial:       unixDialer(cfg.SocketPath),
		retryDelay: retryDelay,
		emit:       transport.emit,
		logger:     logger,
	}

	sessionCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var linkErr error
	var wg sync.WaitGroup
	// Ends when sessionCtx is cancelled, or on giving up on the router, which
	// then ends the MCP session too.
	wg.Go(func() {
		select {
		case <-initialized:
		case <-sessionCtx.Done():
			return
		}
		if linkErr = client.run(sessionCtx); linkErr != nil {
			cancel()
		}
	})

	err := server.Run(sessionCtx, transport)
	cancel()
	wg.Wait()

	switch {
	case ctx.Err() != nil:
		return nil // SIGINT or SIGTERM
	case linkErr != nil:
		return linkErr
	case err != nil:
		return fmt.Errorf("serve mcp: %w", err)
	default:
		return nil // stdin closed
	}
}

func unixDialer(path string) func(context.Context) (net.Conn, error) {
	return func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		conn, err := d.DialContext(ctx, "unix", path)
		if err != nil {
			return nil, fmt.Errorf("dial router: %w", err)
		}
		return conn, nil
	}
}

func newServer(version string, logger *slog.Logger, onInitialized func()) *mcp.Server {
	return mcp.NewServer(
		&mcp.Implementation{Name: serverName, Version: version},
		&mcp.ServerOptions{
			Instructions: instructions,
			// A non-nil value replaces the SDK's default {"logging":{}}: the
			// shim declares the channel capability and nothing else.
			Capabilities: &mcp.ServerCapabilities{
				Experimental: map[string]any{channelCapability: map[string]any{}},
			},
			SupportedProtocolVersions: supportedProtocolVersions(),
			Logger:                    newSDKLogger(logger),
			InitializedHandler: func(ctx context.Context, req *mcp.InitializedRequest) {
				logInitialized(ctx, logger, req.Session.InitializeParams())
				onInitialized()
			},
		},
	)
}

// logInitialized records who connected. Never message parameters beyond
// client info and the protocol version (operations.md, Data handling).
func logInitialized(ctx context.Context, logger *slog.Logger, params *mcp.InitializeParams) {
	var attrs []slog.Attr
	if params != nil {
		attrs = append(attrs, slog.String("protocol_version_requested", params.ProtocolVersion))
		if params.ClientInfo != nil {
			attrs = append(attrs,
				slog.String("client_name", params.ClientInfo.Name),
				slog.String("client_version", params.ClientInfo.Version))
		}
	}
	logger.LogAttrs(ctx, slog.LevelInfo, "mcp initialized", attrs...)
}

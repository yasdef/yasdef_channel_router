// Package shim is the per-session MCP channel server that Claude Code spawns
// (`channel` mode). In this mode stdout is the MCP transport: only the SDK
// writes there, and logs go to stderr.
package shim

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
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

// supportedProtocolVersions lists the MCP revisions the shim may negotiate.
// 2026-07-28 is left out on purpose: Claude Code doesn't register a channel
// server that negotiates it, and SDK v1.8.0 would otherwise offer it (D-4).
func supportedProtocolVersions() []string {
	return []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}
}

// Config configures one run of the shim.
type Config struct {
	// Version is reported as serverInfo.version.
	Version string
	// Logger writes to stderr. Nil discards logs.
	Logger *slog.Logger
	// Spike drives the M0 spike trigger and traffic log. spike: removed in M3.
	Spike SpikeConfig
}

// Run serves MCP over stdio until stdin closes or the caller cancels ctx.
// Both are a clean end and return nil. Any other end is an error, including
// the session being stopped from inside the shim.
func Run(ctx context.Context, cfg Config) error {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	initialized := make(chan struct{})
	var once sync.Once
	versions := supportedProtocolVersions()
	if cfg.Spike.AllVersions {
		// spike: E-4b checks what happens without the D-4 restriction.
		logger.Warn("spike: protocol version restriction lifted")
		versions = nil
	}
	markInitialized := func() { once.Do(func() { close(initialized) }) }
	server := newServer(cfg.Version, versions, logger, markInitialized)
	if cfg.Spike.AllVersions {
		// spike: 2026-07-28 has no initialize/initialized handshake, so E-4b
		// starts the trigger's delay at process start instead.
		markInitialized()
	}

	var inner mcp.Transport = &mcp.StdioTransport{}
	// spike: traffic log, removed in M3. It records whole messages, content
	// included, so it is only ever written to the scratch directory.
	if cfg.Spike.LogPath != "" {
		f, err := os.OpenFile(cfg.Spike.LogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return fmt.Errorf("open spike traffic log: %w", err)
		}
		defer func() { _ = f.Close() }()
		inner = &mcp.LoggingTransport{Transport: inner, Writer: f}
	}
	transport := &channelTransport{inner: inner}

	// ctx stays the caller's: sessionResult needs to tell the caller's
	// cancellation apart from the session's.
	sessionCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// spike: the trigger goroutine ends after one emit or when sessionCtx is
	// cancelled, which happens right after the MCP session ends.
	var wg sync.WaitGroup
	if cfg.Spike.enabled() {
		wg.Go(func() { runSpikeTrigger(sessionCtx, cfg.Spike, initialized, transport, logger) })
	}

	err := server.Run(sessionCtx, transport)
	cancel()
	wg.Wait()

	return sessionResult(ctx, err)
}

// sessionResult decides from why the MCP session ended, not from the error's
// value, whether Run ended cleanly. A context.Canceled also comes back when
// the shim stops the session itself, and that must stay an error: giving up
// on the router exits 1 (D-7). Likewise an io.EOF isn't clean on its own: the
// SDK already reports stdin EOF as nil, so any other io.EOF (the router link
// closing, for one) is a failure.
func sessionResult(ctx context.Context, err error) error {
	select {
	case <-ctx.Done():
		return nil // the caller stopped the shim (SIGINT or SIGTERM)
	default:
	}
	if err != nil {
		return fmt.Errorf("serve mcp: %w", err)
	}
	return nil // stdin closed
}

func newServer(version string, versions []string, logger *slog.Logger, onInitialized func()) *mcp.Server {
	return mcp.NewServer(
		&mcp.Implementation{Name: serverName, Version: version},
		&mcp.ServerOptions{
			Instructions: instructions,
			// A non-nil value replaces the SDK's default {"logging":{}}: the
			// shim declares the channel capability and nothing else.
			Capabilities: &mcp.ServerCapabilities{
				Experimental: map[string]any{channelCapability: map[string]any{}},
			},
			SupportedProtocolVersions: versions,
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

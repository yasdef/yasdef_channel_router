// Command yasdef-channel-router is the router (serve) and the per-session
// Claude Code channel shim (channel) in one binary (spec D-1).
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"

	"github.com/yasdef/yasdef_channel_router/internal/shim"
)

// Build metadata, set through -ldflags (see Makefile).
var (
	version = "dev"
	commit  = "none"
)

// Exit codes from operations.md.
const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

const usage = "yasdef-channel-router serve | channel | version"

var (
	errInvalidLogLevel  = errors.New("must be debug, info, warn or error")
	errInvalidLogFormat = errors.New("must be json or text")
	errNoHome           = errors.New("HOME is not set")
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, os.Getenv))
}

// run dispatches to a subcommand. Logs always go to stderr: in channel mode
// stdout is the MCP transport.
func run(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	if len(args) == 0 {
		startupLogger(stderr).Error("missing subcommand", slog.String("usage", usage))
		return exitUsage
	}
	switch args[0] {
	case "serve":
		return runServe(args[1:], stderr, getenv)
	case "channel":
		return runChannel(stderr, getenv)
	case "version":
		if _, err := fmt.Fprintf(stdout, "yasdef-channel-router %s (commit %s, %s)\n", version, commit, runtime.Version()); err != nil {
			return exitError
		}
		return exitOK
	default:
		startupLogger(stderr).Error("unknown subcommand", slog.String("subcommand", args[0]), slog.String("usage", usage))
		return exitUsage
	}
}

func runChannel(stderr io.Writer, getenv func(string) string) int {
	cfg, err := channelConfig(stderr, getenv)
	if err != nil {
		startupLogger(stderr).Error("invalid channel configuration", slog.Any("error", err))
		return exitUsage
	}
	logger := cfg.Logger

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	logger.Info("channel starting", slog.String("version", version), slog.String("commit", commit))
	err = shim.Run(ctx, cfg)
	code := shim.ExitCode(err)
	if err != nil {
		logger.Error("channel stopped", slog.Int("exit_code", code), slog.Any("error", err))
		return code
	}
	logger.Info("channel stopped")
	return exitOK
}

// channelConfig reads the shim's settings from the environment, which the
// session's MCP config sets in its env block (channel-shim.md §1.1). The
// shim always logs JSON (operations.md).
func channelConfig(stderr io.Writer, getenv func(string) string) (shim.Config, error) {
	level := slog.LevelInfo
	if s := getenv("YASDEF_LOG_LEVEL"); s != "" {
		var err error
		if level, err = parseLogLevel(s); err != nil {
			return shim.Config{}, fmt.Errorf("YASDEF_LOG_LEVEL: %w", err)
		}
	}
	socket := getenv("YASDEF_ROUTER_SOCKET")
	if socket == "" {
		path, err := defaultSocketPath(getenv)
		if err != nil {
			return shim.Config{}, err
		}
		socket = path
	}
	return shim.Config{
		ChannelID:  getenv("YASDEF_CHANNEL_ID"),
		SocketPath: socket,
		Version:    version,
		Logger:     newLogger(stderr, level, "json"),
	}, nil
}

// defaultSocketPath is the link socket both serve and channel use by default.
// It reads HOME as os.UserHomeDir does on macOS and Linux, through getenv so
// tests never touch the real one.
func defaultSocketPath(getenv func(string) string) (string, error) {
	home := getenv("HOME")
	if home == "" {
		return "", fmt.Errorf("default socket path: %w", errNoHome)
	}
	return filepath.Join(home, ".yasdef", "channel_router", "router.sock"), nil
}

func parseLogLevel(s string) (slog.Level, error) {
	switch s {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("%q: %w", s, errInvalidLogLevel)
	}
}

func newLogger(w io.Writer, level slog.Level, format string) *slog.Logger {
	opts := &slog.HandlerOptions{Level: level}
	if format == "text" {
		return slog.New(slog.NewTextHandler(w, opts))
	}
	return slog.New(slog.NewJSONHandler(w, opts))
}

// startupLogger reports problems found before the configured logger exists.
func startupLogger(stderr io.Writer) *slog.Logger {
	return newLogger(stderr, slog.LevelInfo, "json")
}

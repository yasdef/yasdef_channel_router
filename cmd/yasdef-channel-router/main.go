// Command yasdef-channel-router is the router (serve) and the per-session
// Claude Code channel shim (channel) in one binary (spec D-1).
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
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

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	// Logs always go to stderr: in channel mode stdout is the MCP transport.
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))

	if len(args) == 0 {
		logger.Error("missing subcommand", slog.String("usage", "yasdef-channel-router channel"))
		return exitUsage
	}
	switch args[0] {
	case "channel":
		return runChannel(logger)
	default:
		logger.Error("unknown subcommand", slog.String("subcommand", args[0]))
		return exitUsage
	}
}

func runChannel(logger *slog.Logger) int {
	cfg, err := channelConfig(os.Getenv)
	if err != nil {
		logger.Error("invalid channel configuration", slog.Any("error", err))
		return exitUsage
	}
	cfg.Version = version
	cfg.Logger = logger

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
// session's MCP config sets in its env block (channel-shim.md §1.1).
func channelConfig(getenv func(string) string) (shim.Config, error) {
	socket := getenv("YASDEF_ROUTER_SOCKET")
	if socket == "" {
		path, err := defaultSocketPath()
		if err != nil {
			return shim.Config{}, err
		}
		socket = path
	}
	return shim.Config{ChannelID: getenv("YASDEF_CHANNEL_ID"), SocketPath: socket}, nil
}

// defaultSocketPath is the link socket both serve and channel use by default.
func defaultSocketPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("default socket path: %w", err)
	}
	return filepath.Join(home, ".yasdef", "channel_router", "router.sock"), nil
}

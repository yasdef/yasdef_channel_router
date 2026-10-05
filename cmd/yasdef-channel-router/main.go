// Command yasdef-channel-router is the router (serve) and the per-session
// Claude Code channel shim (channel) in one binary (spec D-1).
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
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
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	spike, err := shim.SpikeConfigFromEnv(os.Getenv) // spike: removed in M3
	if err != nil {
		logger.Error("invalid spike configuration", slog.Any("error", err))
		return exitUsage
	}

	logger.Info("channel starting", slog.String("version", version), slog.String("commit", commit))
	err = shim.Run(ctx, shim.Config{Version: version, Logger: logger, Spike: spike})
	if err != nil {
		logger.Error("channel stopped", slog.Any("error", err))
		return exitError
	}
	logger.Info("channel stopped")
	return exitOK
}

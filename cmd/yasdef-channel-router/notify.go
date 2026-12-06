package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os/signal"
	"syscall"
	"time"

	"github.com/yasdef/yasdef_channel_router/internal/client"
	"github.com/yasdef/yasdef_channel_router/internal/link"
)

const notifyUsage = "yasdef-channel-router notify [flags] <channel-id> <content>"

var (
	errNotifyArgs       = errors.New("want exactly <channel-id> <content> after the flags")
	errInvalidChannelID = errors.New("must match ^[A-Za-z0-9_-]{1,128}$")
)

// notifyConfig holds the notify flags and arguments (operations.md).
type notifyConfig struct {
	client    client.Config
	channelID string
	content   string
}

func runNotify(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	logger := clientLogger(stderr)
	cfg, err := parseNotifyFlags(args, stderr, getenv)
	if errors.Is(err, flag.ErrHelp) {
		return exitOK
	}
	if err != nil {
		logger.Error("invalid notify arguments", slog.Any("error", err), slog.String("usage", notifyUsage))
		return exitUsage
	}
	c, err := client.New(cfg.client)
	if err != nil {
		logger.Error("invalid notify arguments", slog.Any("error", err))
		return exitUsage
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	body, err := c.Notify(ctx, cfg.channelID, cfg.content)
	return reportClient(stdout, logger, "notify", body, err)
}

// parseNotifyFlags checks the arguments without quoting them; the flag
// parser's own messages on output may repeat them (AC-20).
func parseNotifyFlags(args []string, output io.Writer, getenv func(string) string) (notifyConfig, error) {
	var cfg notifyConfig
	fs := flag.NewFlagSet("notify", flag.ContinueOnError)
	fs.SetOutput(output)
	fs.Usage = func() {
		_, _ = fmt.Fprintln(output, "usage: "+notifyUsage)
		fs.PrintDefaults()
	}
	socket := fs.String("socket", "", "the router's link socket, as serve --socket (default ~/.yasdef/channel_router/router.sock)")
	fs.DurationVar(&cfg.client.Timeout, "timeout", 30*time.Second, "limit for the whole command")
	if err := fs.Parse(args); err != nil {
		return notifyConfig{}, err
	}

	if fs.NArg() != 2 {
		return notifyConfig{}, errNotifyArgs
	}
	cfg.channelID, cfg.content = fs.Arg(0), fs.Arg(1)
	if !link.ValidChannelID(cfg.channelID) {
		return notifyConfig{}, fmt.Errorf("channel id %w", errInvalidChannelID)
	}
	if cfg.content == "" {
		return notifyConfig{}, fmt.Errorf("content %w", errEmpty)
	}
	if cfg.client.Timeout <= 0 {
		return notifyConfig{}, fmt.Errorf("--timeout %s: %w", cfg.client.Timeout, errNotPositive)
	}
	var err error
	if cfg.client.Socket, err = clientSocket(*socket, socketSet(fs), getenv); err != nil {
		return notifyConfig{}, err
	}
	return cfg, nil
}

// clientSocket is --socket, or the default when the flag isn't given. An
// explicitly empty --socket is an error.
func clientSocket(socket string, set bool, getenv func(string) string) (string, error) {
	if set {
		if socket == "" {
			return "", fmt.Errorf("--socket: %w", errEmpty)
		}
		return socket, nil
	}
	path, err := defaultSocketPath(getenv)
	if err != nil {
		return "", fmt.Errorf("--socket: %w", err)
	}
	return path, nil
}

func socketSet(fs *flag.FlagSet) bool {
	set := false
	fs.Visit(func(f *flag.Flag) { set = set || f.Name == "socket" })
	return set
}

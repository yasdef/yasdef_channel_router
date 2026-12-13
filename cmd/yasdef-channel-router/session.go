package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/yasdef/yasdef_channel_router/internal/client"
	"github.com/yasdef/yasdef_channel_router/internal/link"
)

const startUsage = "yasdef-channel-router session start [flags] [-- <extra claude args>…]"

var (
	errNotDir  = errors.New("not a directory")
	errNoEqual = errors.New("must be K=V")
)

// startConfig holds the session start flags (operations.md).
type startConfig struct {
	client client.Config
	opts   client.StartOptions
}

// envFlag collects repeated --env K=V values.
type envFlag []string

func (e *envFlag) String() string { return strings.Join(*e, " ") }

func (e *envFlag) Set(v string) error {
	if k, _, ok := strings.Cut(v, "="); !ok || k == "" {
		return errNoEqual
	}
	*e = append(*e, v)
	return nil
}

func runSession(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	if len(args) > 0 && args[0] == "start" {
		return runSessionStart(args[1:], stdout, stderr, getenv)
	}
	clientLogger(stderr).Error("missing or unknown session command", slog.String("usage", startUsage))
	return exitUsage
}

func runSessionStart(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	logger := clientLogger(stderr)
	cfg, err := parseStartFlags(args, stderr, getenv)
	if errors.Is(err, flag.ErrHelp) {
		return exitOK
	}
	if err != nil {
		logger.Error("invalid session start arguments", slog.Any("error", err), slog.String("usage", startUsage))
		return exitUsage
	}
	c, err := client.New(cfg.client)
	if err != nil {
		logger.Error("invalid session start arguments", slog.Any("error", err))
		return exitUsage
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	body, err := c.Start(ctx, cfg.opts)
	return reportClient(stdout, logger, "session start", body, err)
}

func parseStartFlags(args []string, output io.Writer, getenv func(string) string) (startConfig, error) {
	var cfg startConfig
	fs := flag.NewFlagSet("session start", flag.ContinueOnError)
	fs.SetOutput(output)
	fs.Usage = func() {
		_, _ = fmt.Fprintln(output, "usage: "+startUsage)
		fs.PrintDefaults()
	}
	socket := fs.String("socket", "", "the router's link socket, as serve --socket (default ~/.yasdef/channel_router/router.sock); also passed to the shim")
	fs.DurationVar(&cfg.client.Timeout, "timeout", 2*time.Minute, "limit for the whole command")
	fs.StringVar(&cfg.opts.Cwd, "cwd", "", "the session's workspace (default the current directory)")
	fs.StringVar(&cfg.opts.ChannelID, "channel-id", "", "the channel ID (default session_<16 hex>, random)")
	fs.StringVar(&cfg.opts.Model, "model", "", "passed to claude --model")
	fs.StringVar(&cfg.opts.Name, "name", "", "passed to claude --name")
	var env envFlag
	fs.Var(&env, "env", "K=V for this session only; repeatable")
	claudeBin := fs.String("claude-bin", "claude", "Claude Code executable: a path, or a name on PATH")
	if err := fs.Parse(args); err != nil {
		return startConfig{}, err
	}
	if rest := len(args) - fs.NArg(); fs.NArg() > 0 && (rest == 0 || args[rest-1] != "--") {
		return startConfig{}, fmt.Errorf("%w; put -- before extra claude args", errUnexpectedArgs)
	}
	cfg.opts.ExtraArgs = fs.Args()
	cfg.opts.Env = env

	if cfg.client.Timeout <= 0 {
		return startConfig{}, fmt.Errorf("--timeout %s: %w", cfg.client.Timeout, errNotPositive)
	}
	if cfg.opts.ChannelID == "" {
		cfg.opts.ChannelID = randomChannelID()
	}
	if !link.ValidChannelID(cfg.opts.ChannelID) {
		return startConfig{}, fmt.Errorf("--channel-id %w", errInvalidChannelID)
	}
	var err error
	if cfg.opts.Cwd, err = workspace(cfg.opts.Cwd); err != nil {
		return startConfig{}, fmt.Errorf("--cwd: %w", err)
	}
	if cfg.opts.ClaudeBin, err = absExecutable(*claudeBin); err != nil {
		return startConfig{}, fmt.Errorf("--claude-bin: %w", err)
	}
	if cfg.client.Socket, err = clientSocket(*socket, socketSet(fs), getenv); err != nil {
		return startConfig{}, err
	}
	if socketSet(fs) {
		// The shim runs in another directory.
		if cfg.opts.RouterSocket, err = filepath.Abs(*socket); err != nil {
			return startConfig{}, fmt.Errorf("--socket: %w", err)
		}
	}
	if cfg.opts.Self, err = os.Executable(); err != nil {
		return startConfig{}, fmt.Errorf("this binary's path: %w", err)
	}
	return cfg, nil
}

// randomChannelID is the default channel ID: session_<16 hex>.
func randomChannelID() string {
	b := make([]byte, 8)
	rand.Read(b) // never fails (crypto/rand docs)
	return "session_" + hex.EncodeToString(b)
}

// workspace is dir as an absolute path to an existing directory, or the
// current directory when dir is empty.
func workspace(dir string) (string, error) {
	if dir == "" {
		return os.Getwd()
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s: %w", abs, errNotDir)
	}
	return abs, nil
}

// absExecutable resolves bin as a shell would, to an absolute path, so the
// Terminal's login shell runs the same file.
func absExecutable(bin string) (string, error) {
	path, err := exec.LookPath(bin)
	if err != nil {
		return "", err
	}
	return filepath.Abs(path)
}

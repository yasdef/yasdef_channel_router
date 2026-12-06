package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os/signal"
	"syscall"
	"time"

	"github.com/yasdef/yasdef_channel_router/internal/link"
	"github.com/yasdef/yasdef_channel_router/internal/router"
	"github.com/yasdef/yasdef_channel_router/internal/session"
)

// Limits on the session list calls (architecture.md, Limits). They aren't
// flags.
const (
	sessionInterval     = time.Second
	sessionCallTimeout  = 5 * time.Second
	sessionCallPipeWait = time.Second
)

var (
	errNotLoopback    = errors.New("must be a loopback address (127.0.0.0/8 or ::1)")
	errNotPositive    = errors.New("must be positive")
	errEmpty          = errors.New("must not be empty")
	errUnexpectedArgs = errors.New("unexpected arguments")
)

// serveConfig holds the serve flags (operations.md).
type serveConfig struct {
	listen     string
	socket     string
	claudeBin  string
	ackTimeout time.Duration
	logLevel   slog.Level
	logFormat  string
}

func runServe(args []string, stderr io.Writer, getenv func(string) string) int {
	cfg, err := parseServeFlags(args, stderr, getenv)
	if errors.Is(err, flag.ErrHelp) {
		return exitOK
	}
	if err != nil {
		startupLogger(stderr).Error("invalid serve configuration", slog.Any("error", err))
		return exitUsage
	}
	logger := newLogger(stderr, cfg.logLevel, cfg.logFormat)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := serve(ctx, cfg, logger); err != nil {
		logger.Error("router stopped", slog.Any("error", err))
		return exitError
	}
	logger.Info("router stopped")
	return exitOK
}

func parseServeFlags(args []string, output io.Writer, getenv func(string) string) (serveConfig, error) {
	var cfg serveConfig
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(output)
	fs.StringVar(&cfg.listen, "listen", "127.0.0.1:8790", "HTTP address, loopback only (127.0.0.0/8 or ::1)")
	socket := fs.String("socket", "", "link socket path (default ~/.yasdef/channel_router/router.sock)")
	fs.StringVar(&cfg.claudeBin, "claude-bin", "claude", "Claude Code executable for session lookups: a path, or a name on PATH")
	fs.DurationVar(&cfg.ackTimeout, "ack-timeout", 5*time.Second, "how long a notification may stay sent; also limits each link write")
	level := fs.String("log-level", "info", "debug, info, warn or error")
	fs.StringVar(&cfg.logFormat, "log-format", "json", "json or text")
	if err := fs.Parse(args); err != nil {
		return serveConfig{}, err
	}
	if fs.NArg() > 0 {
		return serveConfig{}, fmt.Errorf("%w: %q", errUnexpectedArgs, fs.Args())
	}

	if err := checkLoopback(cfg.listen); err != nil {
		return serveConfig{}, fmt.Errorf("--listen %q: %w", cfg.listen, err)
	}
	cfg.socket = *socket
	if cfg.socket == "" {
		path, err := defaultSocketPath(getenv)
		if err != nil {
			return serveConfig{}, fmt.Errorf("--socket: %w", err)
		}
		cfg.socket = path
	}
	if cfg.claudeBin == "" {
		return serveConfig{}, fmt.Errorf("--claude-bin: %w", errEmpty)
	}
	if cfg.ackTimeout <= 0 {
		return serveConfig{}, fmt.Errorf("--ack-timeout %s: %w", cfg.ackTimeout, errNotPositive)
	}
	var err error
	if cfg.logLevel, err = parseLogLevel(*level); err != nil {
		return serveConfig{}, fmt.Errorf("--log-level: %w", err)
	}
	if cfg.logFormat != "json" && cfg.logFormat != "text" {
		return serveConfig{}, fmt.Errorf("--log-format %q: %w", cfg.logFormat, errInvalidLogFormat)
	}
	return cfg, nil
}

// checkLoopback accepts IP literals only: a host name could resolve to a
// non-loopback address.
func checkLoopback(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if port == "" {
		return fmt.Errorf("port %w", errEmpty)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return errNotLoopback
	}
	return nil
}

// serve runs the router until ctx is cancelled (architecture.md, Router
// startup and Shutdown). It returns an error if a listener can't be bound or
// fails while serving.
func serve(ctx context.Context, cfg serveConfig, logger *slog.Logger) error {
	sessions, err := newSessionResolver(cfg.claudeBin, logger)
	if err != nil {
		return err
	}
	r, err := router.New(router.Config{
		Version:    version,
		Logger:     logger,
		AckTimeout: cfg.ackTimeout,
		Sessions:   sessions,
	})
	if err != nil {
		return err
	}
	// TCP first: the port doubles as the single-instance check.
	var lc net.ListenConfig
	apiLn, err := lc.Listen(ctx, "tcp", cfg.listen)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.listen, err)
	}
	defer func() { _ = apiLn.Close() }()
	linkLn, err := router.Listen(ctx, cfg.socket)
	if err != nil {
		return err
	}
	// Closing the listener removes the socket file. ServeLinks closes it too,
	// but asynchronously when accepting fails.
	defer func() { _ = linkLn.Close() }()
	controlSocket := link.ControlSocketPath(cfg.socket)
	controlLn, err := router.Listen(ctx, controlSocket)
	if err != nil {
		return err
	}
	defer func() { _ = controlLn.Close() }()

	logger.Info("router started",
		slog.String("listen", apiLn.Addr().String()),
		slog.String("socket", cfg.socket),
		slog.String("control_socket", controlSocket),
		slog.String("version", version),
		slog.String("commit", commit))

	apiCtx, stopAPI := context.WithCancel(ctx)
	defer stopAPI()
	// Links stay up until the API and the control socket have shut down, so
	// requests in flight can still write to them.
	linkCtx, stopLinks := context.WithCancel(context.WithoutCancel(ctx))
	defer stopLinks()

	sessionsDone := make(chan struct{})
	// Ends when apiCtx is cancelled, which also releases every subscriber, so
	// the API can shut down.
	go func() {
		defer close(sessionsDone)
		sessions.Run(apiCtx)
	}()

	apiDone := make(chan error, 1)
	controlDone := make(chan error, 1)
	linksDone := make(chan error, 1)
	// All three end when their context is cancelled. A failure in any cancels
	// apiCtx, which stops the router as a signal would.
	go func() {
		err := r.ServeAPI(apiCtx, apiLn)
		stopAPI()
		apiDone <- err
	}()
	go func() {
		err := r.ServeControl(apiCtx, controlLn)
		stopAPI()
		controlDone <- err
	}()
	go func() {
		err := r.ServeLinks(linkCtx, linkLn)
		stopAPI()
		linksDone <- err
	}()

	<-apiCtx.Done()
	if ctx.Err() != nil {
		logger.Info("router stopping")
	}
	apiErr := <-apiDone
	controlErr := <-controlDone
	<-sessionsDone
	stopLinks()
	return errors.Join(apiErr, controlErr, <-linksDone)
}

// newSessionResolver doesn't look for bin: delivery works without Claude
// Code, and each lookup reports claude_cli_not_found by itself.
func newSessionResolver(bin string, logger *slog.Logger) (*session.Resolver, error) {
	cli, err := session.NewCLI(bin, sessionCallTimeout, sessionCallPipeWait)
	if err != nil {
		return nil, fmt.Errorf("create session lister: %w", err)
	}
	r, err := session.NewResolver(cli.List, sessionInterval, logger)
	if err != nil {
		return nil, fmt.Errorf("create session resolver: %w", err)
	}
	return r, nil
}

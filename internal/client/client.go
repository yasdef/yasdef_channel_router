// Package client is the client commands' side (P-3a): each command does one
// action through the router's control socket (control-api.md, Control socket)
// and returns the last API object it observed. It imports only internal/link
// and internal/session.
package client

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/yasdef/yasdef_channel_router/internal/link"
	"github.com/yasdef/yasdef_channel_router/internal/session"
)

// defaultStatusInterval is how often Resume reads the status until the
// session is known (P-3a, resume step 5).
const defaultStatusInterval = 250 * time.Millisecond

// ErrRouterUnreachable means no connection to the control socket, so nothing
// was sent. cmd maps any error to exit 1; this one adds a hint.
var ErrRouterUnreachable = errors.New("router not reachable")

var (
	// errNotConfirmed means the request may have reached the router but its
	// outcome wasn't observed. Nothing is resent (invariant 2).
	errNotConfirmed    = errors.New("not confirmed; not resent")
	errDeliveryFailed  = errors.New("delivery failed")
	errNoSocket        = errors.New("socket path is required")
	errInvalidTimeout  = errors.New("timeout must be positive")
	errTimedOut        = errors.New("timed out")
	errConnectionEnded = errors.New("connection ended before the final frame")
	errChannelInUse    = errors.New("is already connected")
	errTerminal        = errors.New("terminal window not opened; visible sessions need macOS Terminal")
	errNotRegistered   = errors.New("not registered")
	errSessionOpen     = errors.New("is open; a second process would share its conversation")
	errLookupFailed    = errors.New("open-session lookup failed")
	errCopied          = errors.New("resumed as a copy")
	errUnverified      = errors.New("resume not verified")
)

// routerError is an error frame: the router refused the request.
type routerError struct {
	code    string
	message string
}

func (e *routerError) Error() string {
	return e.code + ": " + e.message
}

// Config configures a Client.
type Config struct {
	// Socket is the router's link socket, as serve --socket. Requests go to
	// the control socket next to it (D-15).
	Socket string
	// Timeout limits each command as a whole.
	Timeout time.Duration
	// Open runs command in a new Terminal window. Nil means osascript.
	Open func(ctx context.Context, command string) error
	// List lists Claude Code's sessions. Resume needs it.
	List func(ctx context.Context) session.Snapshot
	// StatusInterval is Resume's pause between status reads. Zero means 250 ms.
	StatusInterval time.Duration
}

// Client runs the client commands against one router.
type Client struct {
	control string
	timeout time.Duration
	open    func(ctx context.Context, command string) error
	list    func(ctx context.Context) session.Snapshot
	every   time.Duration
}

// New returns a Client.
func New(cfg Config) (*Client, error) {
	if cfg.Socket == "" {
		return nil, errNoSocket
	}
	if cfg.Timeout <= 0 {
		return nil, fmt.Errorf("%w: %s", errInvalidTimeout, cfg.Timeout)
	}
	open := cfg.Open
	if open == nil {
		open = openTerminal
	}
	every := cfg.StatusInterval
	if every == 0 {
		every = defaultStatusInterval
	}
	return &Client{
		control: link.ControlSocketPath(cfg.Socket),
		timeout: cfg.Timeout,
		open:    open,
		list:    cfg.List,
		every:   every,
	}, nil
}

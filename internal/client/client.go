// Package client is the client commands' side (P-3a): each command does one
// action through the router's control socket (control-api.md, Control socket)
// and returns the last API object it observed. It imports only internal/link
// and internal/session.
package client

import (
	"errors"
	"fmt"
	"time"

	"github.com/yasdef/yasdef_channel_router/internal/link"
)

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
}

// Client runs the client commands against one router.
type Client struct {
	control string
	timeout time.Duration
}

// New returns a Client.
func New(cfg Config) (*Client, error) {
	if cfg.Socket == "" {
		return nil, errNoSocket
	}
	if cfg.Timeout <= 0 {
		return nil, fmt.Errorf("%w: %s", errInvalidTimeout, cfg.Timeout)
	}
	return &Client{control: link.ControlSocketPath(cfg.Socket), timeout: cfg.Timeout}, nil
}

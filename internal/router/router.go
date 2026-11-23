// Package router is the `serve` side: the control API (control-api.md), the
// channel registry, the notification records, and the link listener that
// shims connect to (architecture.md). All state is in memory (D-5).
package router

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/yasdef/yasdef_channel_router/internal/session"
)

// SessionSource observes Claude Code's sessions (session.Resolver). The
// channel holds the first snapshot whose call started after the given time,
// and closes when ctx is done or the source stops.
type SessionSource interface {
	Subscribe(ctx context.Context, after time.Time) <-chan session.Snapshot
}

// Config configures a Router.
type Config struct {
	// Version is reported by GET /healthz.
	Version string
	// Logger receives the router's logs. Nil discards them.
	Logger *slog.Logger
	// AckTimeout is how long a notification may stay sent before it fails
	// with timeout. It also limits each write to a link.
	AckTimeout time.Duration
	// Sessions is required.
	Sessions SessionSource
}

var (
	errInvalidAckTimeout = errors.New("ack timeout must be positive")
	errNoSessions        = errors.New("session source is required")
)

// Router holds the state shared by the control API and the link listener.
type Router struct {
	version    string
	logger     *slog.Logger
	ackTimeout time.Duration
	sessions   SessionSource
	channels   *registry
	records    *records

	// afterRegister, if set, runs between the registry insert and the ok
	// write. Tests use it to hold a registration open.
	afterRegister func()
}

// New returns a Router.
func New(cfg Config) (*Router, error) {
	if cfg.AckTimeout <= 0 {
		return nil, fmt.Errorf("%w: %s", errInvalidAckTimeout, cfg.AckTimeout)
	}
	if cfg.Sessions == nil {
		return nil, errNoSessions
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Router{
		version:    cfg.Version,
		logger:     logger,
		ackTimeout: cfg.AckTimeout,
		sessions:   cfg.Sessions,
		channels:   newRegistry(),
		records:    newRecords(cfg.AckTimeout, logger),
	}, nil
}

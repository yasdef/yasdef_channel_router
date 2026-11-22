package session

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

var errNoList = errors.New("list function is required")

// Resolver shares one observation of the session list among all readers: at
// most one call at a time, at most one start per interval, and none while
// nobody reads.
type Resolver struct {
	list     func(context.Context) Snapshot
	interval time.Duration
	logger   *slog.Logger
	wake     chan struct{}

	// mu is never held during a call or while taking another lock.
	mu      sync.Mutex
	subs    map[*subscription]struct{}
	latest  Snapshot
	stopped bool
}

type subscription struct {
	after time.Time
	// slot holds the newest usable snapshot. Sends and close happen under
	// Resolver.mu.
	slot chan Snapshot
}

// NewResolver returns a Resolver that calls list. interval is both the spacing
// between calls and how long a result can be reused. A nil logger discards
// logs.
func NewResolver(list func(context.Context) Snapshot, interval time.Duration, logger *slog.Logger) (*Resolver, error) {
	if list == nil {
		return nil, errNoList
	}
	if interval <= 0 {
		return nil, fmt.Errorf("interval %s: %w", interval, errNotPositive)
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Resolver{
		list:     list,
		interval: interval,
		logger:   logger,
		wake:     make(chan struct{}, 1),
		subs:     make(map[*subscription]struct{}),
	}, nil
}

// Subscribe returns a channel holding the newest snapshot whose call started
// after the given time. Only a snapshot younger than the interval is reused;
// otherwise the next one is delivered, whatever its age. The channel closes
// when ctx is done or the Resolver stops.
func (r *Resolver) Subscribe(ctx context.Context, after time.Time) <-chan Snapshot {
	s := &subscription{after: after, slot: make(chan Snapshot, 1)}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped {
		close(s.slot)
		return s.slot
	}
	if r.latest.ObservedAt.After(after) && time.Since(r.latest.ObservedAt) < r.interval {
		s.slot <- r.latest
	}
	r.subs[s] = struct{}{}
	select {
	case r.wake <- struct{}{}:
	default: // a wake-up is already pending
	}
	// Runs in its own goroutine once ctx is done.
	context.AfterFunc(ctx, func() { r.unsubscribe(s) })
	return s.slot
}

// Run makes the calls until ctx is done. It is called once. Subscribers are
// released as soon as ctx is done, even while a call is still ending.
func (r *Resolver) Run(ctx context.Context) {
	cancelStop := context.AfterFunc(ctx, r.stop)
	defer cancelStop()
	defer r.stop()

	var lastStart time.Time
	var lastFailure Reason
	for {
		if !r.waitForSubscriber(ctx) || !sleepUntil(ctx, lastStart.Add(r.interval)) {
			return
		}
		if !r.hasSubscribers() {
			continue // they left during the spacing wait
		}
		s := r.list(ctx)
		if !r.publish(ctx, s) {
			return
		}
		lastStart = s.ObservedAt
		if s.Failure != "" && s.Failure != lastFailure {
			r.logFailure(ctx, s)
		}
		lastFailure = s.Failure
	}
}

func (r *Resolver) waitForSubscriber(ctx context.Context) bool {
	for !r.hasSubscribers() {
		select {
		case <-r.wake:
		case <-ctx.Done():
			return false
		}
	}
	return true
}

func sleepUntil(ctx context.Context, at time.Time) bool {
	t := time.NewTimer(time.Until(at))
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func (r *Resolver) hasSubscribers() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.subs) > 0
}

// publish reports false, publishing nothing, once the Resolver is stopping:
// a cancelled call looks like a failed one.
func (r *Resolver) publish(ctx context.Context, s Snapshot) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped || ctx.Err() != nil {
		return false
	}
	r.latest = s
	for sub := range r.subs {
		if !s.ObservedAt.After(sub.after) {
			continue
		}
		select {
		case <-sub.slot: // replace what wasn't read yet
		default:
		}
		sub.slot <- s
	}
	return true
}

func (r *Resolver) unsubscribe(s *subscription) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.subs[s]; ok {
		delete(r.subs, s)
		close(s.slot)
	}
}

func (r *Resolver) stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopped = true
	for s := range r.subs {
		close(s.slot)
	}
	clear(r.subs)
}

// logFailure never logs the CLI's output or any session detail.
func (r *Resolver) logFailure(ctx context.Context, s Snapshot) {
	attrs := []slog.Attr{slog.String("reason", string(s.Failure))}
	if s.exitStatus != nil {
		attrs = append(attrs, slog.Int("exit_status", *s.exitStatus))
	}
	r.logger.LogAttrs(ctx, slog.LevelWarn, "session lookup failed", attrs...)
}

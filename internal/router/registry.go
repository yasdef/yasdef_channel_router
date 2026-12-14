package router

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"
	"time"
)

var errChannelIDInUse = errors.New("channel id in use")

// channel is one registration of a connected shim. Registering the same ID
// again creates a new channel, so a stale cleanup can tell the two apart.
type channel struct {
	id          string
	pid         int
	ppid        int // the session's process (D-14)
	connectedAt time.Time
	link        *linkConn
	seq         uint64 // registration order; set by the registry
	// done is closed when the registry removes the channel.
	done chan struct{}

	mu    sync.Mutex
	stats channelStats
	// firstClaimed is set by the one notify with ifFirst that may send.
	firstClaimed bool
}

type channelStats struct {
	sent, written, failed int
	lastWrittenAt         time.Time
}

func (c *channel) countSent() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stats.sent++
}

// claimFirst reports whether the channel has had no notification and no
// earlier claim, and claims it, so concurrent requests send at most one.
func (c *channel) claimFirst() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stats.sent > 0 || c.firstClaimed {
		return false
	}
	c.firstClaimed = true
	return true
}

func (c *channel) countOutcome(state string, at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if state == stateWritten {
		c.stats.written++
		c.stats.lastWrittenAt = at
	} else {
		c.stats.failed++
	}
}

func (c *channel) removed() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

func (c *channel) snapshot() channelStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats
}

// registry maps channel IDs to connected channels. Its lock is never held
// during I/O.
type registry struct {
	mu       sync.RWMutex
	channels map[string]*channel
	lastSeq  uint64
	// registered is closed and replaced on each registration.
	registered chan struct{}
}

func newRegistry() *registry {
	return &registry{channels: make(map[string]*channel), registered: make(chan struct{})}
}

// register adds ch, or returns errChannelIDInUse while another connection
// holds its ID (D-8).
func (r *registry) register(ch *channel) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, taken := r.channels[ch.id]; taken {
		return errChannelIDInUse
	}
	r.lastSeq++
	ch.seq = r.lastSeq
	ch.done = make(chan struct{})
	r.channels[ch.id] = ch
	close(r.registered)
	r.registered = make(chan struct{})
	return nil
}

// waitRegistered returns the channel with this ID once it is registered.
func (r *registry) waitRegistered(ctx context.Context, id string) (*channel, error) {
	for {
		r.mu.RLock()
		ch, ok := r.channels[id]
		next := r.registered
		r.mu.RUnlock()
		if ok {
			return ch, nil
		}
		select {
		case <-next:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// remove deletes ch's ID only while it still maps to ch, so a stale cleanup
// never removes a newer registration (architecture.md, Disconnect). It is the
// one place that closes ch.done.
func (r *registry) remove(ch *channel) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.channels[ch.id] == ch {
		delete(r.channels, ch.id)
		close(ch.done)
	}
}

func (r *registry) get(id string) (*channel, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ch, ok := r.channels[id]
	return ch, ok
}

// list returns the channels oldest first.
func (r *registry) list() []*channel {
	r.mu.RLock()
	chs := make([]*channel, 0, len(r.channels))
	for _, ch := range r.channels {
		chs = append(chs, ch)
	}
	r.mu.RUnlock()
	slices.SortFunc(chs, func(a, b *channel) int { return cmp.Compare(a.seq, b.seq) })
	return chs
}

func (r *registry) len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.channels)
}

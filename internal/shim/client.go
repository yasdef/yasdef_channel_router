package shim

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"time"

	"github.com/yasdef/yasdef_channel_router/internal/link"
)

var (
	errRefused         = errors.New("router refused the channel")
	errUnexpectedFrame = errors.New("unexpected frame")
	errLinkClosed      = errors.New("link closed by router")
)

// linkClient is the shim's end of the link: it registers the channel and
// turns notify frames into channel notifications.
type linkClient struct {
	channelID  string
	pid        int
	ppid       int
	dial       func(context.Context) (net.Conn, error)
	retryDelay time.Duration
	emit       func(ctx context.Context, content string) error
	logger     *slog.Logger
}

// run keeps the channel registered under the retry rule (D-7) until ctx is
// cancelled, which returns nil. A failed retry returns an error.
func (c *linkClient) run(ctx context.Context) error {
	retried := false
	for {
		registered, err := c.session(ctx)
		select {
		case <-ctx.Done():
			return nil // the shim is stopping, not the link failing
		default:
		}
		if registered {
			retried = false // a successful attempt ends the incident
		}
		if retried {
			return fmt.Errorf("router unreachable after retry: %w", err)
		}
		c.logger.Warn("router link failed, retrying",
			slog.Duration("retry_delay", c.retryDelay), slog.Any("error", err))
		retried = true

		t := time.NewTimer(c.retryDelay)
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return nil
		}
	}
}

// session dials the router, registers, and relays notify frames until the
// link fails. registered reports whether the router answered ok.
func (c *linkClient) session(ctx context.Context) (registered bool, err error) {
	conn, err := c.dial(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	enc := link.NewEncoder(conn)
	dec := link.NewDecoder(conn)
	if err := enc.Encode(link.Hello{ChannelID: c.channelID, PID: c.pid, PPID: c.ppid}); err != nil {
		return false, err
	}
	f, err := decode(dec)
	if err != nil {
		return false, fmt.Errorf("read registration reply: %w", err)
	}
	switch f := f.(type) {
	case link.OK:
	case link.Error:
		return false, fmt.Errorf("%w: %s: %s", errRefused, f.Code, f.Message)
	default:
		return false, fmt.Errorf("%w: %T before ok", errUnexpectedFrame, f)
	}
	c.logger.Info("channel registered")

	for {
		f, err := decode(dec)
		if err != nil {
			return true, err
		}
		n, ok := f.(link.Notify)
		if !ok {
			return true, fmt.Errorf("%w: %T", errUnexpectedFrame, f)
		}
		if err := enc.Encode(c.relay(ctx, n)); err != nil {
			return true, err
		}
	}
}

// relay emits one notification and returns its ack.
func (c *linkClient) relay(ctx context.Context, n link.Notify) link.Ack {
	attrs := []slog.Attr{
		slog.String("notification_id", n.ID),
		slog.Int("content_bytes", len(n.Content)),
	}
	if err := c.emit(ctx, n.Content); err != nil {
		c.logger.LogAttrs(ctx, slog.LevelWarn, "notification failed", append(attrs, slog.Any("error", err))...)
		return link.Ack{ID: n.ID, Error: err.Error()}
	}
	c.logger.LogAttrs(ctx, slog.LevelDebug, "notification written", attrs...)
	return link.Ack{ID: n.ID}
}

// decode reads a frame and names the router closing the link.
func decode(dec *link.Decoder) (link.Frame, error) {
	f, err := dec.Decode()
	if errors.Is(err, io.EOF) {
		return nil, errLinkClosed
	}
	return f, err
}

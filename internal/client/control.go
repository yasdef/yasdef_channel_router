package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"

	"github.com/yasdef/yasdef_channel_router/internal/link"
)

// withTimeout applies the command's limit to ctx.
func (c *Client) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeoutCause(ctx, c.timeout, fmt.Errorf("%w after %s", errTimedOut, c.timeout))
}

// call sends one request on a new control connection and returns the
// result's body. onEvent gets each event's body as it arrives.
func (c *Client) call(ctx context.Context, req link.Request, onEvent func(json.RawMessage)) (json.RawMessage, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.control)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			// The dialer's copy of ctx's deadline can fire before ctx reports it.
			<-ctx.Done()
			err = context.Cause(ctx)
		}
		return nil, fmt.Errorf("%w at %s: %w", ErrRouterUnreachable, c.control, err)
	}
	defer func() { _ = conn.Close() }()
	// Closing ends a blocked read, and the router then stops the request.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	if err := link.NewEncoder(conn).Encode(req); err != nil {
		return nil, ended(ctx, err)
	}
	dec := link.NewDecoder(conn)
	for {
		f, err := dec.Decode()
		if err != nil {
			return nil, ended(ctx, err)
		}
		switch f := f.(type) {
		case link.Event:
			onEvent(f.Body)
		case link.Result:
			return f.Body, nil
		case link.Error:
			return nil, &routerError{code: f.Code, message: f.Message}
		}
	}
}

// ended says why the connection ended early: the command's limit or a
// signal, or the router.
func ended(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("%w: %w", errConnectionEnded, context.Cause(ctx))
	}
	return fmt.Errorf("%w: %w", errConnectionEnded, err)
}

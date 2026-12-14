package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/yasdef/yasdef_channel_router/internal/link"
)

// Operations of the control socket (control-api.md, Control socket).
const (
	opChannels    = "channels"
	opWaitChannel = "wait_channel"
	opStatus      = "status"
	opNotify      = "notify"
	opUnknown     = "unknown" // logged for any other op
)

// Outcomes in the request log, besides an error code.
const (
	outcomeResult     = "result"
	outcomeNoResponse = "no_response"
)

// ServeControl serves client requests on ln until ctx is cancelled or
// accepting fails. It then closes ln and every connection, and returns once
// their goroutines have ended.
func (r *Router) ServeControl(ctx context.Context, ln net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	context.AfterFunc(ctx, func() { _ = ln.Close() })

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("accept control connection: %w", err)
		}
		// Ends with its request; cancelling ctx ends the request.
		wg.Go(func() { r.serveControl(ctx, conn) })
	}
}

// serveControl runs the connection's one request, then closes it.
func (r *Router) serveControl(ctx context.Context, conn net.Conn) {
	start := time.Now()
	// Shutdown closes the connection; a client leaving only ends the waits,
	// so a reply that needs none still reaches a client that half-closed.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	dec := link.NewDecoder(conn)
	enc := link.NewEncoder(conn)

	req, err := readRequest(dec)
	if err == nil {
		watcher := make(chan struct{})
		// Ends when conn closes, at the latest below.
		go func() {
			defer close(watcher)
			if _, err := dec.Decode(); err == nil {
				r.logger.Debug("control client sent a second frame")
			}
			cancel()
		}()
		defer func() { <-watcher }()
		err = r.runControl(ctx, req, enc)
	}
	outcome := outcomeResult
	if err != nil {
		outcome = r.reportControlError(enc, err)
	}
	// Logged before closing, so a client that sees the close finds the line.
	r.logControl(ctx, req, outcome, time.Since(start))
	_ = conn.Close()
}

func readRequest(dec *link.Decoder) (link.Request, error) {
	f, err := dec.Decode()
	if err != nil {
		return link.Request{}, &apiError{code: codeInvalidRequest, message: err.Error()}
	}
	req, ok := f.(link.Request)
	if !ok {
		return link.Request{}, &apiError{code: codeInvalidRequest, message: "the first frame must be a request"}
	}
	return req, nil
}

// runControl calls the code the HTTP handlers call, so the bodies match.
func (r *Router) runControl(ctx context.Context, req link.Request, enc *link.Encoder) error {
	switch req.Op {
	case opChannels:
		return sendResult(enc, r.channelList())
	case opWaitChannel:
		if !link.ValidChannelID(req.ChannelID) {
			return invalidRequest("channelId must match ^[A-Za-z0-9_-]{1,128}$")
		}
		ch, err := r.channels.waitRegistered(ctx, req.ChannelID)
		if err != nil {
			return errNoResponse
		}
		return sendResult(enc, channelJSONOf(ch))
	case opStatus:
		if req.ChannelID == "" {
			return invalidRequest("channelId is required")
		}
		ch, err := r.channelByID(req.ChannelID)
		if err != nil {
			return err
		}
		out, err := r.channelStatus(ctx, ch)
		if err != nil {
			return err
		}
		return sendResult(enc, out)
	case opNotify:
		return r.controlNotify(ctx, req, enc)
	default:
		// The op isn't quoted: it is peer input and may be large.
		return invalidRequest("unknown op")
	}
}

// controlNotify pushes the sent record, then the settled one. A record
// always settles within the ack timeout.
func (r *Router) controlNotify(ctx context.Context, req link.Request, enc *link.Encoder) error {
	switch {
	case req.ChannelID == "":
		return invalidRequest("channelId is required")
	case req.Content == "":
		return invalidRequest("content is required")
	case len(req.Content) > maxBodyBytes:
		return &apiError{code: codeContentTooLarge, message: "content is over 64 KiB"}
	}
	ch, err := r.channelByID(req.ChannelID)
	if err != nil {
		return err
	}
	if req.IfFirst && !ch.claimFirst() {
		return sendResult(enc, nil) // body null: nothing sent
	}
	rec, err := r.sendNotification(ch, req.Content)
	if err != nil {
		return err
	}
	if err := sendEvent(enc, notificationJSONOf(r.records.snapshot(rec))); err != nil {
		return err
	}
	select {
	case <-rec.settled:
	case <-ctx.Done():
		return errNoResponse
	}
	return sendResult(enc, notificationJSONOf(r.records.snapshot(rec)))
}

func invalidRequest(message string) *apiError {
	return &apiError{code: codeInvalidRequest, message: message}
}

func sendEvent(enc *link.Encoder, v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode event body: %w", err)
	}
	return wroteOrGone(enc.Encode(link.Event{Body: body}))
}

func sendResult(enc *link.Encoder, v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode result body: %w", err)
	}
	return wroteOrGone(enc.Encode(link.Result{Body: body}))
}

// wroteOrGone treats a failed write as the client having left.
func wroteOrGone(err error) error {
	if err != nil {
		return fmt.Errorf("%w: %w", errNoResponse, err)
	}
	return nil
}

// reportControlError sends the error frame, as handle does for HTTP, and
// returns the outcome to log.
func (r *Router) reportControlError(enc *link.Encoder, err error) string {
	if errors.Is(err, errNoResponse) {
		return outcomeNoResponse
	}
	apiErr, ok := errors.AsType[*apiError](err)
	if !ok {
		r.logger.Error("control request failed", slog.Any("error", err))
		apiErr = internalError()
	}
	if err := enc.Encode(link.Error{Code: apiErr.code, Message: apiErr.message}); err != nil {
		r.logger.Debug("write control error", slog.Any("error", err))
	}
	return apiErr.code
}

// logControl logs the op and the channel ID only when they are well formed:
// both are peer input. Content is never logged (invariant 4).
func (r *Router) logControl(ctx context.Context, req link.Request, outcome string, duration time.Duration) {
	op := opUnknown
	switch req.Op {
	case opChannels, opWaitChannel, opStatus, opNotify:
		op = req.Op
	}
	attrs := []slog.Attr{slog.String("op", op)}
	if link.ValidChannelID(req.ChannelID) {
		attrs = append(attrs, slog.String("channel_id", req.ChannelID))
	}
	attrs = append(attrs, slog.String("outcome", outcome), slog.Duration("duration", duration))
	r.logger.LogAttrs(ctx, slog.LevelInfo, "control request", attrs...)
}

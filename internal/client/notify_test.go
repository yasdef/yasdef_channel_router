package client

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yasdef/yasdef_channel_router/internal/link"
)

// testTimeout is long enough that only the timeout test reaches it.
const testTimeout = 10 * time.Second

// socketPath returns a link socket path in a short temporary directory:
// macOS limits socket paths to about 104 bytes, which t.TempDir() can exceed.
func socketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "ycc-") //nolint:usetesting // see above
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "router.sock")
}

// script answers one request. dec still reads the client's end, so a script
// can wait for the client to leave.
type script func(t *testing.T, req link.Request, enc *link.Encoder, dec *link.Decoder)

// fakeRouter is a control socket that records each request and answers it
// with a script.
type fakeRouter struct {
	socket string

	mu       sync.Mutex
	requests []link.Request
}

func startFakeRouter(t *testing.T, answer script) *fakeRouter {
	t.Helper()
	f := &fakeRouter{socket: socketPath(t)}
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "unix", link.ControlSocketPath(f.socket))
	require.NoError(t, err)

	var wg sync.WaitGroup
	// Ends when the cleanup closes ln; each connection ends with its script.
	wg.Go(func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Go(func() {
				defer func() { _ = conn.Close() }()
				dec := link.NewDecoder(conn)
				frame, err := dec.Decode()
				if err != nil {
					return
				}
				req, ok := frame.(link.Request)
				if !ok {
					return
				}
				f.mu.Lock()
				f.requests = append(f.requests, req)
				f.mu.Unlock()
				answer(t, req, link.NewEncoder(conn), dec)
			})
		}
	})
	t.Cleanup(func() {
		_ = ln.Close()
		wg.Wait()
	})
	return f
}

func (f *fakeRouter) recorded() []link.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]link.Request(nil), f.requests...)
}

func newClient(t *testing.T, socket string, timeout time.Duration) *Client {
	t.Helper()
	c, err := New(Config{Socket: socket, Timeout: timeout})
	require.NoError(t, err)
	return c
}

// record is a Notification body as the router sends it.
func record(state, reason string) json.RawMessage {
	r := map[string]any{
		"notificationId": "n_7", "channelId": "ch", "state": state,
		"sentAt": "2026-12-06T10:00:00.000Z", "writtenAt": nil, "failedAt": nil, "failureReason": nil,
		"contentBytes": 4,
	}
	if reason != "" {
		r["failureReason"] = reason
	}
	b, err := json.Marshal(r)
	if err != nil {
		panic(err)
	}
	return b
}

func send(frames ...link.Frame) script {
	return func(t *testing.T, _ link.Request, enc *link.Encoder, _ *link.Decoder) {
		t.Helper()
		for _, f := range frames {
			assert.NoError(t, enc.Encode(f))
		}
	}
}

// sendThenHang sends frames, then holds the connection until the client
// leaves.
func sendThenHang(frames ...link.Frame) script {
	return func(t *testing.T, req link.Request, enc *link.Encoder, dec *link.Decoder) {
		t.Helper()
		send(frames...)(t, req, enc, dec)
		_, _ = dec.Decode() //nolint:errcheck // only waits for the client to close
	}
}

const content = "secret-content-4b1d"

// hintRequest is the request Notify sends before content.
var hintRequest = link.Request{Op: "notify", ChannelID: "ch", Content: toolsHint, IfFirst: true}

// afterHint answers the hint request with hint, and content's with answer.
func afterHint(hint, answer script) script {
	return func(t *testing.T, req link.Request, enc *link.Encoder, dec *link.Decoder) {
		t.Helper()
		if req.IfFirst {
			hint(t, req, enc, dec)
			return
		}
		answer(t, req, enc, dec)
	}
}

// notFirst answers the hint request as for a channel that had a notification.
func notFirst(answer script) script {
	return afterHint(send(link.Result{Body: json.RawMessage("null")}), answer)
}

func TestNotify(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		answer  script
		timeout time.Duration
		want    json.RawMessage
		wantErr error
		reason  string
	}{
		{
			name:   "written",
			answer: send(link.Event{Body: record("sent", "")}, link.Result{Body: record("written", "")}),
			want:   record("written", ""),
		},
		{
			name:    "failed timeout",
			answer:  send(link.Event{Body: record("sent", "")}, link.Result{Body: record("failed", "timeout")}),
			want:    record("failed", "timeout"),
			wantErr: errDeliveryFailed, reason: "timeout",
		},
		{
			name:    "failed channel lost",
			answer:  send(link.Event{Body: record("sent", "")}, link.Result{Body: record("failed", "channel_lost")}),
			want:    record("failed", "channel_lost"),
			wantErr: errDeliveryFailed, reason: "channel_lost",
		},
		{
			name:    "failed shim error",
			answer:  send(link.Event{Body: record("sent", "")}, link.Result{Body: record("failed", "shim_error")}),
			want:    record("failed", "shim_error"),
			wantErr: errDeliveryFailed, reason: "shim_error",
		},
		{
			name:    "connection ends after sent",
			answer:  send(link.Event{Body: record("sent", "")}),
			want:    record("sent", ""),
			wantErr: errNotConfirmed,
		},
		{
			name:    "timeout after sent",
			answer:  sendThenHang(link.Event{Body: record("sent", "")}),
			timeout: 50 * time.Millisecond,
			want:    record("sent", ""),
			wantErr: errNotConfirmed, reason: "timed out after 50ms",
		},
		{
			name:    "connection ends before sent",
			answer:  send(),
			wantErr: errNotConfirmed,
		},
		{
			name:   "connection ends after a settled record",
			answer: send(link.Event{Body: record("written", "")}),
			want:   record("written", ""),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := startFakeRouter(t, notFirst(tt.answer))
			timeout := tt.timeout
			if timeout == 0 {
				timeout = testTimeout
			}
			got, err := newClient(t, f.socket, timeout).Notify(t.Context(), "ch", content)

			if tt.wantErr == nil {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, tt.wantErr)
				assert.Contains(t, err.Error(), tt.reason)
				assert.NotContains(t, err.Error(), content)
			}
			if tt.want == nil {
				assert.Nil(t, got)
			} else {
				assert.JSONEq(t, string(tt.want), string(got))
			}
			assert.Equal(t, []link.Request{hintRequest, {Op: "notify", ChannelID: "ch", Content: content}}, f.recorded(),
				"content is sent once")
		})
	}
}

func TestNotifyToolsHint(t *testing.T) {
	t.Parallel()

	written := send(link.Event{Body: record("sent", "")}, link.Result{Body: record("written", "")})
	contentRequest := link.Request{Op: "notify", ChannelID: "ch", Content: content}
	tests := []struct {
		name         string
		hint         script
		want         json.RawMessage
		wantErr      error
		wantRequests []link.Request
	}{
		{
			name:         "first notification",
			hint:         written,
			want:         record("written", ""),
			wantRequests: []link.Request{hintRequest, contentRequest},
		},
		{
			name:         "hint failed",
			hint:         send(link.Event{Body: record("sent", "")}, link.Result{Body: record("failed", "timeout")}),
			wantErr:      errDeliveryFailed,
			wantRequests: []link.Request{hintRequest},
		},
		{
			name:         "hint not confirmed",
			hint:         send(link.Event{Body: record("sent", "")}),
			wantErr:      errNotConfirmed,
			wantRequests: []link.Request{hintRequest},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := startFakeRouter(t, afterHint(tt.hint, written))
			got, err := newClient(t, f.socket, testTimeout).Notify(t.Context(), "ch", content)

			if tt.wantErr == nil {
				require.NoError(t, err)
				assert.JSONEq(t, string(tt.want), string(got))
			} else {
				require.ErrorIs(t, err, tt.wantErr)
				assert.Contains(t, err.Error(), "tools hint")
				assert.Contains(t, err.Error(), "content not sent")
				assert.Nil(t, got, "stdout carries content's Notification only")
			}
			assert.Equal(t, tt.wantRequests, f.recorded())
		})
	}
}

func TestNotifyRefused(t *testing.T) {
	t.Parallel()

	f := startFakeRouter(t, send(link.Error{Code: "channel_not_found", Message: "channel ch is not connected"}))
	got, err := newClient(t, f.socket, testTimeout).Notify(t.Context(), "ch", content)

	var refused *routerError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, "channel_not_found", refused.code)
	require.NotErrorIs(t, err, errNotConfirmed, "an error frame comes before anything is sent")
	assert.NotContains(t, err.Error(), "tools hint")
	assert.Nil(t, got)
	assert.Equal(t, []link.Request{hintRequest}, f.recorded(), "refused before anything is sent")
}

func TestNotifyRouterUnreachable(t *testing.T) {
	t.Parallel()

	socket := socketPath(t)
	got, err := newClient(t, socket, testTimeout).Notify(t.Context(), "ch", content)
	require.ErrorIs(t, err, ErrRouterUnreachable)
	assert.Contains(t, err.Error(), link.ControlSocketPath(socket))
	assert.Nil(t, got)
}

func TestNotifyCancelled(t *testing.T) {
	t.Parallel()

	f := startFakeRouter(t, notFirst(sendThenHang(link.Event{Body: record("sent", "")})))
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)
	got, err := newClient(t, f.socket, testTimeout).Notify(ctx, "ch", content)
	require.ErrorIs(t, err, errNotConfirmed)
	require.ErrorIs(t, err, context.Canceled)
	assert.JSONEq(t, string(record("sent", "")), string(got))
}

func TestNew(t *testing.T) {
	t.Parallel()

	_, err := New(Config{Timeout: time.Second})
	require.ErrorIs(t, err, errNoSocket)
	_, err = New(Config{Socket: "/r.sock"})
	require.ErrorIs(t, err, errInvalidTimeout)
	c, err := New(Config{Socket: "/run/r.sock", Timeout: time.Second})
	require.NoError(t, err)
	assert.Equal(t, "/run/control.sock", c.control)
}

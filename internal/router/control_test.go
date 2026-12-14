package router

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/yasdef/yasdef_channel_router/internal/link"
)

// controlClient is a client's end of one control connection.
type controlClient struct {
	conn net.Conn
	enc  *link.Encoder
	dec  *link.Decoder
}

func dialControl(t *testing.T, path string) *controlClient {
	t.Helper()
	var d net.Dialer
	conn, err := d.DialContext(t.Context(), "unix", path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return &controlClient{conn: conn, enc: link.NewEncoder(conn), dec: link.NewDecoder(conn)}
}

func (c *controlClient) send(t *testing.T, req link.Request) {
	t.Helper()
	require.NoError(t, c.enc.Encode(req))
}

func (c *controlClient) read(t *testing.T) link.Frame {
	t.Helper()
	f, err := c.dec.Decode()
	require.NoError(t, err)
	return f
}

// rest reads frames until the router closes the connection.
func (c *controlClient) rest(t *testing.T) []link.Frame {
	t.Helper()
	var frames []link.Frame
	for {
		f, err := c.dec.Decode()
		if errors.Is(err, io.EOF) {
			return frames
		}
		require.NoError(t, err)
		frames = append(frames, f)
	}
}

// controlCall sends one request and returns every frame the router sends.
func (tr *testRouter) controlCall(t *testing.T, req link.Request) []link.Frame {
	t.Helper()
	c := dialControl(t, tr.control)
	c.send(t, req)
	return c.rest(t)
}

// resultBody returns the body of the only frame, which must be a result.
func resultBody(t *testing.T, frames []link.Frame) []byte {
	t.Helper()
	require.Len(t, frames, 1)
	res, ok := frames[0].(link.Result)
	require.True(t, ok, "%#v", frames[0])
	return res.Body
}

func TestControlSocketFile(t *testing.T) {
	t.Parallel()

	r, err := New(Config{AckTimeout: testAckTimeout, Sessions: &fakeSessions{}})
	require.NoError(t, err)
	path := link.ControlSocketPath(socketPath(t))
	ln, err := Listen(t.Context(), path)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- r.ServeControl(ctx, ln) }()

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.ModeSocket|0o600, info.Mode()&(os.ModeType|os.ModePerm))

	cancel()
	require.NoError(t, <-served)
	assert.NoFileExists(t, path)
}

func TestControlBadRequests(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		raw  string
		code string
	}{
		{"malformed frame", "{\n", codeInvalidRequest},
		{"not a request", `{"type":"hello","channelId":"a"}`, codeInvalidRequest},
		{"unknown op", `{"type":"request","op":"bogus","channelId":"a"}`, codeInvalidRequest},
		{"wait without channel", `{"type":"request","op":"wait_channel"}`, codeInvalidRequest},
		{"wait for invalid channel", `{"type":"request","op":"wait_channel","channelId":"a b"}`, codeInvalidRequest},
		{"status without channel", `{"type":"request","op":"status"}`, codeInvalidRequest},
		{"status of unknown channel", `{"type":"request","op":"status","channelId":"b"}`, codeChannelNotFound},
		{"notify without channel", `{"type":"request","op":"notify","content":"x"}`, codeInvalidRequest},
		{"notify without content", `{"type":"request","op":"notify","channelId":"a"}`, codeInvalidRequest},
		{"notify unknown channel", `{"type":"request","op":"notify","channelId":"b","content":"x"}`, codeChannelNotFound},
		{"content over 64 KiB", `{"type":"request","op":"notify","channelId":"a","content":"` + strings.Repeat("x", maxBodyBytes+1) + `"}`, codeContentTooLarge},
		{"frame over 1 MiB", `{"type":"request","op":"notify","channelId":"a","content":"` + strings.Repeat("x", link.MaxFrameSize) + `"}`, codeInvalidRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tr := startRouter(t, testAckTimeout, nil)
			shim := connectShim(t, tr.socket, "a")
			c := dialControl(t, tr.control)
			// The router may stop reading an oversized frame before it ends, so
			// the write may block and then fail; only the reply matters.
			written := make(chan error, 1)
			go func() {
				_, err := c.conn.Write([]byte(tt.raw + "\n"))
				written <- err
			}()

			frames := c.rest(t)
			require.Len(t, frames, 1)
			e, ok := frames[0].(link.Error)
			require.True(t, ok, "%#v", frames[0])
			assert.Equal(t, tt.code, e.Code)
			assert.NotEmpty(t, e.Message)

			// The shim's next frame is a later notification, so none came before.
			n := tr.notify(t, "a", "later")
			assert.Equal(t, link.Notify{ID: n.NotificationID, Content: "later"}, shim.read(t))
		})
	}
}

func TestControlChannels(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	assert.JSONEq(t, `{"channels":[]}`, string(resultBody(t, tr.controlCall(t, link.Request{Op: opChannels}))))

	connectShim(t, tr.socket, "a")
	connectShim(t, tr.socket, "b")
	_, want := tr.call(t, http.MethodGet, "/v1/channels", "")
	assert.JSONEq(t, string(want), string(resultBody(t, tr.controlCall(t, link.Request{Op: opChannels}))))
	assert.Contains(t, tr.logs.String(), `"msg":"control request","op":"channels","outcome":"result"`)
}

// TestControlHalfClose is a client such as `nc -U`, which closes its write
// side when its input ends: an answer that needs no wait still arrives.
func TestControlHalfClose(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	c := dialControl(t, tr.control)
	c.send(t, link.Request{Op: opChannels})
	unixConn, ok := c.conn.(*net.UnixConn)
	require.True(t, ok)
	require.NoError(t, unixConn.CloseWrite())
	assert.JSONEq(t, `{"channels":[]}`, string(resultBody(t, c.rest(t))))
}

func TestControlWaitChannel(t *testing.T) {
	t.Parallel()

	t.Run("registered later", func(t *testing.T) {
		t.Parallel()

		tr := startRouter(t, testAckTimeout, nil)
		c := dialControl(t, tr.control)
		c.send(t, link.Request{Op: opWaitChannel, ChannelID: "a"})
		connectShim(t, tr.socket, "a")

		ch, ok := tr.channels.get("a")
		require.True(t, ok)
		want, err := json.Marshal(channelJSONOf(ch))
		require.NoError(t, err)
		assert.JSONEq(t, string(want), string(resultBody(t, c.rest(t))))
	})
	t.Run("already registered", func(t *testing.T) {
		t.Parallel()

		tr := startRouter(t, testAckTimeout, nil)
		connectShim(t, tr.socket, "a")
		body := decode[channelJSON](t, resultBody(t, tr.controlCall(t, link.Request{Op: opWaitChannel, ChannelID: "a"})))
		assert.Equal(t, "a", body.ChannelID)
		assert.Contains(t, tr.logs.String(), `"op":"wait_channel","channel_id":"a","outcome":"result"`)
	})
}

func TestControlStatus(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	tr.source.list(named(testPPID, "S1", "implementer"))
	connectShim(t, tr.socket, "a")

	got := decode[channelStatusJSON](t, resultBody(t, tr.controlCall(t, link.Request{Op: opStatus, ChannelID: "a"})))
	want := tr.status(t, "a")
	got.SessionResolution.ObservedAt = want.SessionResolution.ObservedAt
	assert.Equal(t, want, got)
	require.NotNil(t, got.Session)
	assert.Equal(t, "S1", *got.Session.SessionID)
}

func TestControlNotify(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		ackTimeout time.Duration
		settle     func(t *testing.T, shim *fakeShim, id string)
		state      string
		reason     string
	}{
		{"written", testAckTimeout, func(t *testing.T, shim *fakeShim, id string) {
			t.Helper()
			shim.send(t, link.Ack{ID: id})
		}, stateWritten, ""},
		{"shim error", testAckTimeout, func(t *testing.T, shim *fakeShim, id string) {
			t.Helper()
			shim.send(t, link.Ack{ID: id, Error: "broken pipe"})
		}, stateFailed, reasonShimError},
		{"channel lost", testAckTimeout, func(t *testing.T, shim *fakeShim, _ string) {
			t.Helper()
			require.NoError(t, shim.conn.Close())
		}, stateFailed, reasonChannelLost},
		{"timeout", 200 * time.Millisecond, func(*testing.T, *fakeShim, string) {}, stateFailed, reasonTimeout},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			const marker = "content-marker-7f3c"
			tr := startRouter(t, tt.ackTimeout, nil)
			shim := connectShim(t, tr.socket, "a")
			c := dialControl(t, tr.control)
			c.send(t, link.Request{Op: opNotify, ChannelID: "a", Content: marker})

			notify, ok := shim.read(t).(link.Notify)
			require.True(t, ok)
			assert.Equal(t, marker, notify.Content)
			event, ok := c.read(t).(link.Event)
			require.True(t, ok)
			sent := decode[notificationJSON](t, event.Body)
			assert.Equal(t, notify.ID, sent.NotificationID)
			assert.Equal(t, stateSent, sent.State)

			tt.settle(t, shim, notify.ID)
			body := resultBody(t, c.rest(t))
			final := decode[notificationJSON](t, body)
			assert.Equal(t, tt.state, final.State)
			if tt.reason != "" {
				require.NotNil(t, final.FailureReason)
				assert.Equal(t, tt.reason, *final.FailureReason)
			}
			_, want := tr.call(t, http.MethodGet, "/v1/channels/a/notifications/"+notify.ID, "")
			assert.JSONEq(t, string(want), string(body))
			assert.Contains(t, tr.logs.String(), `"op":"notify","channel_id":"a","outcome":"result"`)
			assert.NotContains(t, tr.logs.String(), marker)
		})
	}
}

// ifFirstRequest is a notify request that may only be a channel's first.
func ifFirstRequest() link.Request {
	return link.Request{Op: opNotify, ChannelID: "a", Content: "hint", IfFirst: true}
}

// TestControlNotifyIfFirst: ifFirst sends a channel's first notification, and
// nothing after it.
func TestControlNotifyIfFirst(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	shim := connectShim(t, tr.socket, "a")
	c := dialControl(t, tr.control)
	c.send(t, ifFirstRequest())
	notify, ok := shim.read(t).(link.Notify)
	require.True(t, ok)
	assert.Equal(t, "hint", notify.Content)
	_, ok = c.read(t).(link.Event)
	require.True(t, ok)
	shim.send(t, link.Ack{ID: notify.ID})
	assert.Equal(t, stateWritten, decode[notificationJSON](t, resultBody(t, c.rest(t))).State)

	assert.JSONEq(t, "null", string(resultBody(t, tr.controlCall(t, ifFirstRequest()))))
	// The next frame on the link is the next notification: nothing was sent.
	tr.notify(t, "a", "next")
	next, ok := shim.read(t).(link.Notify)
	require.True(t, ok)
	assert.Equal(t, "next", next.Content)
}

func TestControlNotifyIfFirstAfterHTTP(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	shim := connectShim(t, tr.socket, "a")
	tr.notify(t, "a", "over http")
	_ = shim.read(t)
	assert.JSONEq(t, "null", string(resultBody(t, tr.controlCall(t, ifFirstRequest()))))
}

func TestControlNotifyIfFirstConcurrent(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	contents := ackAll(connectShim(t, tr.socket, "a"))

	const callers = 8
	bodies := make(chan []byte, callers)
	for range callers {
		c := dialControl(t, tr.control)
		go func() {
			_ = c.enc.Encode(ifFirstRequest()) //nolint:errcheck // a lost request shows as a missing body
			bodies <- lastResult(c)
		}()
	}
	sent := 0
	for range callers {
		if body := <-bodies; string(body) != "null" {
			require.NotNil(t, body)
			sent++
		}
	}
	assert.Equal(t, 1, sent)
	tr.notify(t, "a", "end")
	assert.Equal(t, "hint", <-contents)
	assert.Equal(t, "end", <-contents)
}

// ackAll acks every notification on s and passes on its content. Its
// goroutine ends when the link closes.
func ackAll(s *fakeShim) <-chan string {
	contents := make(chan string, 16)
	go func() {
		for {
			f, err := s.dec.Decode()
			if err != nil {
				return
			}
			n, ok := f.(link.Notify)
			if !ok {
				return
			}
			contents <- n.Content
			_ = s.enc.Encode(link.Ack{ID: n.ID}) //nolint:errcheck // a failed ack fails the result
		}
	}()
	return contents
}

// lastResult reads c until the router closes it and returns the result's
// body, or nil without a result.
func lastResult(c *controlClient) []byte {
	var body []byte
	for {
		f, err := c.dec.Decode()
		if err != nil {
			return body
		}
		if res, ok := f.(link.Result); ok {
			body = res.Body
		}
	}
}

// TestControlSameObjects compares the bodies with the HTTP API's for one
// state (AC-24); channels and status are compared in their own tests.
func TestControlSameObjects(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	shim := connectShim(t, tr.socket, "a")
	shim.drain()

	viaHTTP := tr.notify(t, "a", "one")
	event := tr.controlCallUntilEvent(t, link.Request{Op: opNotify, ChannelID: "a", Content: "two"})
	viaControl := decode[notificationJSON](t, event.Body)
	viaControl.NotificationID, viaControl.SentAt = viaHTTP.NotificationID, viaHTTP.SentAt
	assert.Equal(t, viaHTTP, viaControl)
}

// controlCallUntilEvent sends a request and returns its first event.
func (tr *testRouter) controlCallUntilEvent(t *testing.T, req link.Request) link.Event {
	t.Helper()
	c := dialControl(t, tr.control)
	c.send(t, req)
	event, ok := c.read(t).(link.Event)
	require.True(t, ok)
	return event
}

// TestControlClientLeaves isn't parallel: goleak sees every goroutine in the
// process.
func TestControlClientLeaves(t *testing.T) {
	ignore := goleak.IgnoreCurrent()
	// Registered first, so it runs after the router's cleanup.
	t.Cleanup(func() { goleak.VerifyNone(t, ignore) })

	tr := startRouter(t, testAckTimeout, nil)

	t.Run("waiting for a channel", func(t *testing.T) {
		c := dialControl(t, tr.control)
		c.send(t, link.Request{Op: opWaitChannel, ChannelID: "never"})
		require.NoError(t, c.conn.Close())
		require.Eventually(t, func() bool {
			return strings.Contains(tr.logs.String(), `"op":"wait_channel","channel_id":"never","outcome":"no_response"`)
		}, 5*time.Second, time.Millisecond)
	})
	t.Run("waiting for a notification", func(t *testing.T) {
		shim := connectShim(t, tr.socket, "a")
		c := dialControl(t, tr.control)
		c.send(t, link.Request{Op: opNotify, ChannelID: "a", Content: "x"})
		notify, ok := shim.read(t).(link.Notify)
		require.True(t, ok)
		_, ok = c.read(t).(link.Event)
		require.True(t, ok)
		require.NoError(t, c.conn.Close())
		require.Eventually(t, func() bool {
			return strings.Contains(tr.logs.String(), `"op":"notify","channel_id":"a","outcome":"no_response"`)
		}, 5*time.Second, time.Millisecond)

		// The notification settles as usual.
		shim.send(t, link.Ack{ID: notify.ID})
		tr.waitState(t, "a", notify.ID, stateWritten)
	})
}

func TestControlShutdownWhileWaiting(t *testing.T) {
	t.Parallel()

	logs := &syncBuffer{}
	source := &fakeSessions{}
	source.hold()
	r, err := New(Config{
		AckTimeout: testAckTimeout,
		Logger:     slog.New(slog.NewJSONHandler(logs, nil)),
		Sessions:   source,
	})
	require.NoError(t, err)
	require.NoError(t, r.channels.register(&channel{id: "a", connectedAt: time.Now()}))
	path := link.ControlSocketPath(socketPath(t))
	ln, err := Listen(t.Context(), path)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- r.ServeControl(ctx, ln) }()

	c := dialControl(t, path)
	c.send(t, link.Request{Op: opStatus, ChannelID: "a"})
	source.waitSubscribed(t, 1)
	cancel()
	assert.Empty(t, c.rest(t), "closed without a frame")
	require.NoError(t, <-served)
	assert.Contains(t, logs.String(), `"op":"status","channel_id":"a","outcome":"no_response"`)
}

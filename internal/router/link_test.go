package router

import (
	"context"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yasdef/yasdef_channel_router/internal/link"
)

func TestListenModes(t *testing.T) {
	t.Parallel()

	path := filepath.Join(filepath.Dir(socketPath(t)), "missing", "router.sock")
	ln, err := Listen(t.Context(), path)
	require.NoError(t, err)

	dir, err := os.Stat(filepath.Dir(path))
	require.NoError(t, err)
	assert.Equal(t, fs.FileMode(0o700), dir.Mode().Perm())
	sock, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, fs.ModeSocket, sock.Mode().Type())
	assert.Equal(t, fs.FileMode(0o600), sock.Mode().Perm())

	require.NoError(t, ln.Close())
	_, err = os.Stat(path)
	require.ErrorIs(t, err, fs.ErrNotExist, "closing the listener removes the socket")
}

func TestListenReplacesStaleSocket(t *testing.T) {
	t.Parallel()

	path := socketPath(t)
	stale, err := Listen(t.Context(), path)
	require.NoError(t, err)
	ul, ok := stale.(*net.UnixListener)
	require.True(t, ok)
	ul.SetUnlinkOnClose(false)
	require.NoError(t, stale.Close())

	ln, err := Listen(t.Context(), path)
	require.NoError(t, err)
	require.NoError(t, ln.Close())
}

func TestListenRefusesLiveSocket(t *testing.T) {
	t.Parallel()

	path := socketPath(t)
	first, err := Listen(t.Context(), path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = first.Close() })
	accepted := make(chan error, 2)
	go func() {
		for range 2 { // the probe, then the dial below
			conn, err := first.Accept()
			if err == nil {
				_ = conn.Close()
			}
			accepted <- err
		}
	}()

	_, err = Listen(t.Context(), path)
	require.ErrorIs(t, err, errSocketInUse)
	require.NoError(t, <-accepted)

	_, err = os.Stat(path)
	require.NoError(t, err, "the socket file is kept")
	var d net.Dialer
	conn, err := d.DialContext(t.Context(), "unix", path)
	require.NoError(t, err, "the first router still accepts")
	require.NoError(t, conn.Close())
	require.NoError(t, <-accepted)
}

func TestListenKeepsNonSocket(t *testing.T) {
	t.Parallel()

	path := socketPath(t)
	require.NoError(t, os.WriteFile(path, []byte("data"), 0o600))

	_, err := Listen(t.Context(), path)
	require.ErrorIs(t, err, errNotSocket)
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "data", string(got))
}

func TestRegistration(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	connectShim(t, tr.socket, "a")

	ch, ok := tr.channels.get("a")
	require.True(t, ok)
	assert.Equal(t, 4242, ch.pid)
	assert.Equal(t, 4200, ch.ppid)
	assert.WithinDuration(t, time.Now(), ch.connectedAt, time.Minute)
}

func TestRegistrationRejected(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		hello link.Frame
		want  link.Frame // nil: closed without a frame
	}{
		{"invalid channel id", link.Hello{ChannelID: "a b"}, link.Error{
			Code: link.CodeInvalidChannelID, Message: "channel id must match ^[A-Za-z0-9_-]{1,128}$",
		}},
		{"duplicate id", link.Hello{ChannelID: "taken"}, link.Error{
			Code: link.CodeChannelIDInUse, Message: "channel taken is held by another connection",
		}},
		{"first frame not hello", link.Ack{ID: "1"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tr := startRouter(t, testAckTimeout, nil)
			first := connectShim(t, tr.socket, "taken")

			s := dialShim(t, tr.socket)
			s.send(t, tt.hello)
			if tt.want != nil {
				assert.Equal(t, tt.want, s.read(t))
			}
			s.requireClosed(t)

			// The first registration still works.
			assert.Equal(t, 1, tr.channels.len())
			n := tr.notify(t, "taken", "hi")
			assert.Equal(t, link.Notify{ID: n.NotificationID, Content: "hi"}, first.read(t))
		})
	}
}

func TestReregisterAfterClose(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	s := connectShim(t, tr.socket, "a")
	require.NoError(t, s.conn.Close())
	tr.waitRemoved(t, "a")

	connectShim(t, tr.socket, "a")
}

func TestDisconnectFailsPending(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	s := connectShim(t, tr.socket, "a")
	n := tr.notify(t, "a", "hi")
	require.Equal(t, link.Notify{ID: n.NotificationID, Content: "hi"}, s.read(t))

	require.NoError(t, s.conn.Close())
	tr.waitRemoved(t, "a")

	got := tr.waitState(t, "a", n.NotificationID, stateFailed)
	assert.Equal(t, new(reasonChannelLost), got.FailureReason)
}

func TestUnexpectedFrameClosesLink(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	s := connectShim(t, tr.socket, "a")
	s.send(t, link.Hello{ChannelID: "a"})

	s.requireClosed(t)
	tr.waitRemoved(t, "a")
}

func TestNotifyDuringRegistration(t *testing.T) {
	t.Parallel()

	inserted, release := make(chan struct{}), make(chan struct{})
	tr := startRouter(t, testAckTimeout, func(r *Router) {
		r.afterRegister = func() {
			close(inserted)
			<-release
		}
	})
	s := dialShim(t, tr.socket)
	s.send(t, link.Hello{ChannelID: "a", PID: 1})
	<-inserted

	type result struct {
		status int
		body   []byte
		err    error
	}
	posted := make(chan result, 1)
	go func() {
		status, body, err := post(t.Context(), tr.api.Client(), tr.api.URL+"/v1/channels/a/notifications", `{"content":"hi"}`)
		posted <- result{status, body, err}
	}()
	// Once its record exists, the POST holds the channel and needs the link
	// lock, which registration holds.
	require.Eventually(t, func() bool {
		tr.records.mu.Lock()
		defer tr.records.mu.Unlock()
		return len(tr.records.order) == 1
	}, 5*time.Second, time.Millisecond)
	close(release)

	assert.Equal(t, link.OK{}, s.read(t))
	res := <-posted
	require.NoError(t, res.err)
	require.Equal(t, http.StatusAccepted, res.status)
	n := decode[notificationJSON](t, res.body)
	assert.Equal(t, link.Notify{ID: n.NotificationID, Content: "hi"}, s.read(t))
}

func TestServeLinksStopsOnCancel(t *testing.T) {
	t.Parallel()

	r, err := New(Config{AckTimeout: testAckTimeout, Logger: slog.New(slog.DiscardHandler), Sessions: &fakeSessions{}})
	require.NoError(t, err)
	path := socketPath(t)
	ln, err := Listen(t.Context(), path)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- r.ServeLinks(ctx, ln) }()
	s := connectShim(t, path, "a")

	cancel()

	require.NoError(t, <-served)
	s.requireClosed(t)
	_, err = os.Stat(path)
	require.ErrorIs(t, err, fs.ErrNotExist)
}

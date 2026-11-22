package router

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/yasdef/yasdef_channel_router/internal/link"
)

// testAckTimeout is long enough that only the timeout tests see one.
const testAckTimeout = time.Minute

// socketPath returns a socket path in a short temporary directory: macOS
// limits socket paths to about 104 bytes, which t.TempDir() can exceed (F-2).
func socketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "ycr-") //nolint:usetesting // see F-2 above
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "router.sock")
}

// syncBuffer collects log output written from several goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type testRouter struct {
	*Router
	socket string
	api    *httptest.Server
	logs   *syncBuffer
}

// startRouter runs a router with its link listener and API until the test
// ends. configure, if not nil, runs before anything is served.
func startRouter(t *testing.T, ackTimeout time.Duration, configure func(*Router)) *testRouter {
	t.Helper()
	logs := &syncBuffer{}
	r, err := New(Config{
		Version:    "test",
		Logger:     slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		AckTimeout: ackTimeout,
	})
	require.NoError(t, err)
	if configure != nil {
		configure(r)
	}

	path := socketPath(t)
	ln, err := Listen(t.Context(), path)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- r.ServeLinks(ctx, ln) }()

	api := httptest.NewServer(r.handler())
	t.Cleanup(func() {
		api.Close()
		cancel()
		require.NoError(t, <-served)
	})
	return &testRouter{Router: r, socket: path, api: api, logs: logs}
}

// call sends a request to the API and returns the status and the body.
func (tr *testRouter) call(t *testing.T, method, path, body string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, tr.api.URL+path, strings.NewReader(body))
	require.NoError(t, err)
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	return send(t, tr.api.Client(), req)
}

// post is for goroutines, where require can't stop the test.
func post(ctx context.Context, client *http.Client, url, body string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	return resp.StatusCode, b, err
}

func send(t *testing.T, client *http.Client, req *http.Request) (int, []byte) {
	t.Helper()
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	var buf bytes.Buffer
	_, err = buf.ReadFrom(resp.Body)
	require.NoError(t, err)
	require.Equal(t, "application/json; charset=utf-8", resp.Header.Get("Content-Type"))
	return resp.StatusCode, buf.Bytes()
}

func (tr *testRouter) notify(t *testing.T, channelID, content string) notificationJSON {
	t.Helper()
	body, err := json.Marshal(notifyRequest{Content: content})
	require.NoError(t, err)
	status, resp := tr.call(t, http.MethodPost, "/v1/channels/"+channelID+"/notifications", string(body))
	require.Equal(t, http.StatusAccepted, status, string(resp))
	return decode[notificationJSON](t, resp)
}

func (tr *testRouter) notification(t *testing.T, channelID, id string) notificationJSON {
	t.Helper()
	status, resp := tr.call(t, http.MethodGet, "/v1/channels/"+channelID+"/notifications/"+id, "")
	require.Equal(t, http.StatusOK, status, string(resp))
	return decode[notificationJSON](t, resp)
}

// waitState polls a notification until it reaches state.
func (tr *testRouter) waitState(t *testing.T, channelID, id, state string) notificationJSON {
	t.Helper()
	var n notificationJSON
	require.Eventually(t, func() bool {
		n = tr.notification(t, channelID, id)
		return n.State == state
	}, 5*time.Second, 5*time.Millisecond)
	return n
}

func (tr *testRouter) waitRemoved(t *testing.T, channelID string) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, ok := tr.channels.get(channelID)
		return !ok
	}, 5*time.Second, 5*time.Millisecond)
}

func decode[T any](t *testing.T, b []byte) T {
	t.Helper()
	var v T
	require.NoError(t, json.Unmarshal(b, &v), string(b))
	return v
}

// fakeShim is the shim's end of a link, driven by the test.
type fakeShim struct {
	conn net.Conn
	enc  *link.Encoder
	dec  *link.Decoder
}

func dialShim(t *testing.T, path string) *fakeShim {
	t.Helper()
	var d net.Dialer
	conn, err := d.DialContext(t.Context(), "unix", path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return &fakeShim{conn: conn, enc: link.NewEncoder(conn), dec: link.NewDecoder(conn)}
}

// connectShim registers channelID and returns once the shim has read ok.
func connectShim(t *testing.T, path, channelID string) *fakeShim {
	t.Helper()
	s := dialShim(t, path)
	s.send(t, link.Hello{ChannelID: channelID, PID: 4242, PPID: 4200})
	require.Equal(t, link.OK{}, s.read(t))
	return s
}

func (s *fakeShim) send(t *testing.T, f link.Frame) {
	t.Helper()
	require.NoError(t, s.enc.Encode(f))
}

func (s *fakeShim) read(t *testing.T) link.Frame {
	t.Helper()
	f, err := s.dec.Decode()
	require.NoError(t, err)
	return f
}

// drain reads and drops frames, so large notifications don't fill the
// socket buffer. It ends when the link closes.
func (s *fakeShim) drain() {
	go func() {
		for {
			if _, err := s.dec.Decode(); err != nil {
				return
			}
		}
	}()
}

// requireClosed checks that the router closed the link.
func (s *fakeShim) requireClosed(t *testing.T) {
	t.Helper()
	_, err := s.dec.Decode()
	require.ErrorIs(t, err, io.EOF)
}

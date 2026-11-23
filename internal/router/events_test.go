package router

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yasdef/yasdef_channel_router/internal/session"
)

// eventStream reads an open /events response.
type eventStream struct {
	resp *http.Response
	r    *bufio.Reader
}

// openEvents subscribes and checks the stream's headers.
func openEvents(ctx context.Context, t *testing.T, client *http.Client, url string) *eventStream {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	require.NoError(t, err)
	resp, err := client.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "text/event-stream", resp.Header.Get("Content-Type"))
	assert.Equal(t, "no-cache", resp.Header.Get("Cache-Control"))
	return &eventStream{resp: resp, r: bufio.NewReader(resp.Body)}
}

func (tr *testRouter) events(t *testing.T, channelID string) *eventStream {
	t.Helper()
	return openEvents(t.Context(), t, tr.api.Client(), tr.api.URL+"/v1/channels/"+channelID+"/events")
}

// next reads one event: a single data line, then a blank line.
func (s *eventStream) next(t *testing.T) observationJSON {
	t.Helper()
	data, err := s.r.ReadString('\n')
	require.NoError(t, err)
	blank, err := s.r.ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "\n", blank)
	payload, ok := strings.CutPrefix(strings.TrimSuffix(data, "\n"), "data: ")
	require.True(t, ok, data)
	assert.Equal(t, []string{"session", "sessionResolution"}, keys(t, []byte(payload)))
	return decode[observationJSON](t, []byte(payload))
}

// requireEnded checks that the stream ended without another event.
func (s *eventStream) requireEnded(t *testing.T) {
	t.Helper()
	b, err := io.ReadAll(s.r)
	require.NoError(t, err)
	assert.Empty(t, string(b))
}

func requireEventMatched(t *testing.T, got observationJSON, sessionID, status string) {
	t.Helper()
	require.NotNil(t, got.Session, "no session matched")
	assert.Equal(t, testPPID, got.Session.PID)
	assert.Equal(t, sessionID, *got.Session.SessionID)
	assert.Equal(t, status, *got.Session.Status)
	assert.Equal(t, resolvedByPID, got.SessionResolution.ResolvedBy)
}

func withStatus(sessionID, status string) session.Entry {
	e := entry(testPPID, sessionID)
	e.Status = &status
	return e
}

// TestEventsBeforeFirst: until the first event, errors are ordinary JSON.
func TestEventsBeforeFirst(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	status, body := tr.call(t, http.MethodGet, "/v1/channels/a/events", "")
	requireAPIError(t, status, body, http.StatusNotFound, codeChannelNotFound)
	assert.Empty(t, tr.source.subscriptions())

	s := connectShim(t, tr.socket, "a")
	tr.source.hold()
	done := getAsync(t.Context(), tr.api.Client(), tr.api.URL+"/v1/channels/a/events")
	tr.source.waitSubscribed(t, 1)
	require.NoError(t, s.conn.Close())
	res := <-done
	require.NoError(t, res.err)
	requireAPIError(t, res.status, res.body, http.StatusNotFound, codeChannelNotFound)
}

func TestEventsFirst(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	connectShim(t, tr.socket, "a")
	ch, ok := tr.channels.get("a")
	require.True(t, ok)
	tr.source.list(withStatus("S1", "busy"))

	first := tr.events(t, "a").next(t)
	requireEventMatched(t, first, "S1", "busy")
	assert.Regexp(t, timestampPattern, first.SessionResolution.ObservedAt)
	sub := tr.source.subscriptions()[0]
	assert.True(t, sub.after.Equal(ch.connectedAt), "only snapshots taken after registration")
	assert.Equal(t, http.StatusOK, tr.statusCode(t, "a"), "the stream doesn't block status")
}

func (tr *testRouter) statusCode(t *testing.T, channelID string) int {
	t.Helper()
	status, _ := tr.call(t, http.MethodGet, "/v1/channels/"+channelID+"/status", "")
	return status
}

// TestEventsChanges: an event for each observed change, none for a newer
// observation with the same values.
func TestEventsChanges(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	connectShim(t, tr.socket, "a")
	tr.source.list(withStatus("S1", "busy"))
	stream := tr.events(t, "a")
	requireEventMatched(t, stream.next(t), "S1", "busy")

	// The handler takes each unchanged snapshot before the change arrives, so
	// an event for one would be read before the change's.
	tr.source.publish()
	tr.source.waitTaken(t)
	tr.source.publish()
	tr.source.waitTaken(t)
	tr.source.list(withStatus("S1", "idle"))
	tr.source.publish()
	requireEventMatched(t, stream.next(t), "S1", "idle")

	tr.source.list(withStatus("S2", "idle")) // /clear
	tr.source.publish()
	requireEventMatched(t, stream.next(t), "S2", "idle")

	tr.source.fail(session.ReasonCLITimeout)
	tr.source.publish()
	tr.source.publish()
	failed := stream.next(t)
	assert.Nil(t, failed.Session)
	assert.Equal(t, resolvedByNone, failed.SessionResolution.ResolvedBy)
	require.NotNil(t, failed.SessionResolution.Error)
	assert.Equal(t, string(session.ReasonCLITimeout), *failed.SessionResolution.Error)

	tr.source.list(withStatus("S2", "idle"))
	tr.source.publish()
	requireEventMatched(t, stream.next(t), "S2", "idle")
}

func TestEventsReconnect(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	connectShim(t, tr.socket, "a")
	tr.source.list(withStatus("S1", "busy"))
	ctx, cancel := context.WithCancel(t.Context())
	first := openEvents(ctx, t, tr.api.Client(), tr.api.URL+"/v1/channels/a/events")
	requireEventMatched(t, first.next(t), "S1", "busy")
	cancel()

	tr.source.list(withStatus("S1", "idle"))
	tr.source.publish()
	tr.source.list(withStatus("S2", "busy"))
	tr.source.publish()

	again := tr.events(t, "a")
	requireEventMatched(t, again.next(t), "S2", "busy") // no replay
}

// TestEventsClientGone: a client that leaves a quiet stream cancels its
// subscription, and the request is logged.
func TestEventsClientGone(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	connectShim(t, tr.socket, "a")
	ctx, cancel := context.WithCancel(t.Context())
	stream := openEvents(ctx, t, tr.api.Client(), tr.api.URL+"/v1/channels/a/events")
	stream.next(t)
	sub := tr.source.subscriptions()[0]

	cancel()
	require.Eventually(t, func() bool { return sub.ctx.Err() != nil }, 5*time.Second, time.Millisecond)
	require.Eventually(t, func() bool {
		return strings.Contains(tr.logs.String(), `"path":"/v1/channels/a/events","status":200`)
	}, 5*time.Second, time.Millisecond)
}

func TestEventsReregister(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	tr.source.list(withStatus("S1", "busy"))
	s := connectShim(t, tr.socket, "a")
	old := tr.events(t, "a")
	old.next(t)

	require.NoError(t, s.conn.Close())
	tr.waitRemoved(t, "a")
	connectShim(t, tr.socket, "a")
	tr.source.list(withStatus("S2", "idle"))
	tr.source.publish()
	old.requireEnded(t)

	requireEventMatched(t, tr.events(t, "a").next(t), "S2", "idle")
}

// TestServeAPIWithStream: an open stream doesn't hold up shutdown, because
// stopping the source ends it.
func TestServeAPIWithStream(t *testing.T) {
	t.Parallel()

	source := &fakeSessions{}
	r, err := New(Config{AckTimeout: testAckTimeout, Logger: slog.New(slog.DiscardHandler), Sessions: source})
	require.NoError(t, err)
	require.NoError(t, r.channels.register(&channel{id: "a", connectedAt: time.Now()}))
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- r.ServeAPI(ctx, ln) }()

	stream := openEvents(t.Context(), t, http.DefaultClient, "http://"+ln.Addr().String()+"/v1/channels/a/events")
	stream.next(t)

	cancel()
	source.stop()
	stream.requireEnded(t)
	require.NoError(t, <-served)
}

func TestEventsJSONMatchesStatus(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	connectShim(t, tr.socket, "a")
	tr.source.list(session.Entry{PID: new(testPPID), Name: new("reviewer"), StartedAt: new(int64(1795339658876))})

	event := tr.events(t, "a").next(t)
	status := tr.status(t, "a")
	event.SessionResolution.ObservedAt = status.SessionResolution.ObservedAt
	want, err := json.Marshal(status.observationJSON)
	require.NoError(t, err)
	got, err := json.Marshal(event)
	require.NoError(t, err)
	assert.JSONEq(t, string(want), string(got))
}

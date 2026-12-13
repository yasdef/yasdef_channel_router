package router

import (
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

	"github.com/yasdef/yasdef_channel_router/internal/link"
	"github.com/yasdef/yasdef_channel_router/internal/session"
)

func named(pid int, sessionID, name string) session.Entry {
	e := entry(pid, sessionID)
	e.Name = &name
	return e
}

func (tr *testRouter) status(t *testing.T, channelID string) channelStatusJSON {
	t.Helper()
	status, body := tr.call(t, http.MethodGet, "/v1/channels/"+channelID+"/status", "")
	require.Equal(t, http.StatusOK, status, string(body))
	return decode[channelStatusJSON](t, body)
}

// get is for goroutines, where require can't stop the test.
func get(ctx context.Context, client *http.Client, url string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return 0, nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	return resp.StatusCode, b, err
}

type response struct {
	status int
	body   []byte
	err    error
}

// getAsync starts a GET and returns where its result will arrive.
func getAsync(ctx context.Context, client *http.Client, url string) <-chan response {
	done := make(chan response, 1)
	go func() {
		status, body, err := get(ctx, client, url)
		done <- response{status, body, err}
	}()
	return done
}

func requireMatched(t *testing.T, got channelStatusJSON, pid int, sessionID string) {
	t.Helper()
	require.NotNil(t, got.Session, "no session matched")
	assert.Equal(t, pid, got.Session.PID)
	assert.Equal(t, sessionID, *got.Session.SessionID)
	assert.Equal(t, resolvedByPID, got.SessionResolution.ResolvedBy)
	assert.Nil(t, got.SessionResolution.Error)
}

func requireUnresolved(t *testing.T, got channelStatusJSON, reason session.Reason) {
	t.Helper()
	assert.Nil(t, got.Session)
	assert.Equal(t, resolvedByNone, got.SessionResolution.ResolvedBy)
	require.NotNil(t, got.SessionResolution.Error)
	assert.Equal(t, string(reason), *got.SessionResolution.Error)
}

func TestStatusMatching(t *testing.T) {
	t.Parallel()

	// Channel a's shim runs under process 100, b's under 200.
	tests := []struct {
		name         string
		listing      []session.Entry
		wantA, wantB string // the matched session ID; empty for none
	}{
		{
			// AC-1: /clear gave A S2, then B resumed S1.
			name:    "clear then resume elsewhere",
			listing: []session.Entry{named(200, "S1", "work"), named(100, "S2", "work")},
			wantA:   "S2",
			wantB:   "S1",
		},
		{
			name:    "same name elsewhere",
			listing: []session.Entry{named(300, "S9", "a"), named(100, "S2", "a")},
			wantA:   "S2",
		},
		{
			name:    "parent not listed",
			listing: []session.Entry{{Name: new("a"), SessionID: new("S2")}, named(300, "S9", "a")},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tr := startRouter(t, testAckTimeout, nil)
			connectShimUnder(t, tr.socket, "a", 100)
			connectShimUnder(t, tr.socket, "b", 200)
			tr.source.list(tt.listing...)

			for id, want := range map[string]string{"a": tt.wantA, "b": tt.wantB} {
				got := tr.status(t, id)
				if want == "" {
					requireUnresolved(t, got, session.ReasonNoMatchingSession)
				} else {
					requireMatched(t, got, map[string]int{"a": 100, "b": 200}[id], want)
				}
			}
		})
	}
}

// TestStatusFollowsChanges: the same process, whatever /resume and /rename
// change.
func TestStatusFollowsChanges(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	connectShimUnder(t, tr.socket, "a", 100)

	tr.source.list(named(100, "S1", "first"))
	requireMatched(t, tr.status(t, "a"), 100, "S1")

	tr.source.list(named(100, "S0", "zero")) // /resume S0
	got := tr.status(t, "a")
	requireMatched(t, got, 100, "S0")
	assert.Equal(t, "zero", *got.Session.Name)

	tr.source.list(named(100, "S0", "other")) // /rename other
	got = tr.status(t, "a")
	requireMatched(t, got, 100, "S0")
	assert.Equal(t, "other", *got.Session.Name)
}

func TestStatusReregisteredMatches(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	tr.source.list(entry(100, "S1"))
	s := connectShimUnder(t, tr.socket, "a", 100)
	require.NoError(t, s.conn.Close())
	tr.waitRemoved(t, "a")

	connectShimUnder(t, tr.socket, "a", 100) // the D-7 retry sends the same ppid
	requireMatched(t, tr.status(t, "a"), 100, "S1")
}

func TestStatusJSON(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		entry session.Entry
		want  string
	}{
		{
			name: "typical",
			entry: session.Entry{
				PID: new(testPPID), SessionID: new("e4c1"), Name: new("reviewer"), Kind: new("interactive"),
				Status: new("idle"), StartedAt: new(int64(1795339658876)), Cwd: new("/w"),
			},
			want: `{"pid":4200,"sessionId":"e4c1","name":"reviewer","kind":"interactive","status":"idle",
				"state":null,"waitingFor":null,"startedAt":"2026-11-22T09:27:38.876Z"}`,
		},
		{
			name:  "omitted fields",
			entry: session.Entry{PID: new(testPPID)},
			want: `{"pid":4200,"sessionId":null,"name":null,"kind":null,"status":null,
				"state":null,"waitingFor":null,"startedAt":null}`,
		},
		{
			name:  "unknown values",
			entry: session.Entry{PID: new(testPPID), Status: new("pondering"), State: new("dreaming"), WaitingFor: new("tea")},
			want: `{"pid":4200,"sessionId":null,"name":null,"kind":null,"status":"pondering",
				"state":"dreaming","waitingFor":"tea","startedAt":null}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tr := startRouter(t, testAckTimeout, nil)
			connectShim(t, tr.socket, "a")
			tr.source.list(tt.entry)

			status, body := tr.call(t, http.MethodGet, "/v1/channels/a/status", "")
			require.Equal(t, http.StatusOK, status)
			fields := decode[map[string]json.RawMessage](t, body)
			assert.JSONEq(t, tt.want, string(fields["session"]))
			assert.Equal(t, []string{"error", "observedAt", "resolvedBy"}, keys(t, fields["sessionResolution"]))
			res := decode[sessionResolutionJSON](t, fields["sessionResolution"])
			assert.Equal(t, resolvedByPID, res.ResolvedBy)
			assert.Nil(t, res.Error)
			assert.Regexp(t, timestampPattern, res.ObservedAt)
		})
	}
}

// TestSourceNotUsed: only a connected channel's status waits for the CLI.
func TestSourceNotUsed(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	tr.source.hold()
	status, body := tr.call(t, http.MethodGet, "/v1/channels/a/status", "")
	requireAPIError(t, status, body, http.StatusNotFound, codeChannelNotFound)

	s := connectShim(t, tr.socket, "a")
	status, _ = tr.call(t, http.MethodGet, "/healthz", "")
	assert.Equal(t, http.StatusOK, status)
	_, body = tr.call(t, http.MethodGet, "/v1/channels", "")
	channels := decode[map[string][]map[string]json.RawMessage](t, body)["channels"]
	require.Len(t, channels, 1)
	assert.Len(t, channels[0], 3, "channelId, connectedAt and shimPid only")
	n := tr.notify(t, "a", "hi")
	s.read(t)
	s.send(t, link.Ack{ID: n.NotificationID})
	tr.waitState(t, "a", n.NotificationID, stateWritten)

	assert.Empty(t, tr.source.subscriptions())
}

func TestStatusFailures(t *testing.T) {
	t.Parallel()

	reasons := []session.Reason{
		session.ReasonCLINotFound,
		session.ReasonCLIFailed,
		session.ReasonCLITimeout,
		session.ReasonUnparseableOutput,
	}
	for _, reason := range reasons {
		t.Run(string(reason), func(t *testing.T) {
			t.Parallel()

			tr := startRouter(t, testAckTimeout, nil)
			connectShim(t, tr.socket, "a")
			tr.source.list(entry(testPPID, "S1"))
			requireMatched(t, tr.status(t, "a"), testPPID, "S1")

			tr.source.fail(reason)
			requireUnresolved(t, tr.status(t, "a"), reason) // the success isn't reused

			tr.source.list(entry(testPPID, "S1"))
			requireMatched(t, tr.status(t, "a"), testPPID, "S1")
		})
	}

	t.Run("empty list", func(t *testing.T) {
		t.Parallel()

		tr := startRouter(t, testAckTimeout, nil)
		connectShim(t, tr.socket, "a")
		tr.source.list()
		requireUnresolved(t, tr.status(t, "a"), session.ReasonNoMatchingSession)
	})
}

// TestNotifyWhileLookupBlocks: delivery doesn't wait for the CLI, and the
// counters are read once the lookup is done.
func TestNotifyWhileLookupBlocks(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	s := connectShim(t, tr.socket, "a")
	tr.source.hold()
	statusDone := getAsync(t.Context(), tr.api.Client(), tr.api.URL+"/v1/channels/a/status")
	tr.source.waitSubscribed(t, 1)

	n := tr.notify(t, "a", "hi")
	s.read(t)
	s.send(t, link.Ack{ID: n.NotificationID})
	tr.waitState(t, "a", n.NotificationID, stateWritten)

	tr.source.publish()
	res := <-statusDone
	require.NoError(t, res.err)
	require.Equal(t, http.StatusOK, res.status, string(res.body))
	got := decode[channelStatusJSON](t, res.body)
	assert.Equal(t, 1, got.Notifications.Sent)
	assert.Equal(t, 1, got.Notifications.Written)
}

func TestStatusSubscription(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	connectShim(t, tr.socket, "a")
	ch, ok := tr.channels.get("a")
	require.True(t, ok)

	tr.status(t, "a")
	sub := tr.source.waitSubscribed(t, 1)[0]
	assert.True(t, sub.after.Equal(ch.connectedAt), "only snapshots taken after registration")
	require.Eventually(t, func() bool { return sub.ctx.Err() != nil }, 5*time.Second, time.Millisecond,
		"cancelled once answered")

	tr.source.hold()
	ctx, cancel := context.WithCancel(t.Context())
	statusDone := getAsync(ctx, tr.api.Client(), tr.api.URL+"/v1/channels/a/status")
	sub = tr.source.waitSubscribed(t, 2)[1]
	cancel()
	require.Error(t, (<-statusDone).err)
	require.Eventually(t, func() bool { return sub.ctx.Err() != nil }, 5*time.Second, time.Millisecond,
		"cancelled when the client leaves")
	require.Eventually(t, func() bool {
		return strings.Contains(tr.logs.String(), `"path":"/v1/channels/a/status","status":0`)
	}, 5*time.Second, time.Millisecond, "logged without a response")
}

func TestStatusDisconnectWhileWaiting(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	s := connectShim(t, tr.socket, "a")
	tr.source.hold()
	statusDone := getAsync(t.Context(), tr.api.Client(), tr.api.URL+"/v1/channels/a/status")
	tr.source.waitSubscribed(t, 1)

	require.NoError(t, s.conn.Close())
	res := <-statusDone
	require.NoError(t, res.err)
	requireAPIError(t, res.status, res.body, http.StatusNotFound, codeChannelNotFound)
}

// TestStatusShutdownWhileWaiting: no lookup result is made up when the source
// stops (P-2, choice 5).
func TestStatusShutdownWhileWaiting(t *testing.T) {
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
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- r.ServeAPI(ctx, ln) }()

	// Without keep-alives, the client can't silently retry the GET on a new
	// connection.
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	statusDone := getAsync(t.Context(), client, "http://"+ln.Addr().String()+"/v1/channels/a/status")
	source.waitSubscribed(t, 1)

	cancel()
	source.stop()
	require.Error(t, (<-statusDone).err, "connection closed without a response")
	require.NoError(t, <-served)
	assert.Contains(t, logs.String(), `"path":"/v1/channels/a/status","status":0`)
}

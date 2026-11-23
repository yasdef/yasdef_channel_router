//go:build integration

package integration

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// observation is the session part of /status, and one /events event (P-2).
type observation struct {
	Session *struct {
		PID        int     `json:"pid"`
		SessionID  *string `json:"sessionId"`
		Name       *string `json:"name"`
		Kind       *string `json:"kind"`
		Status     *string `json:"status"`
		State      *string `json:"state"`
		WaitingFor *string `json:"waitingFor"`
		StartedAt  *string `json:"startedAt"`
	} `json:"session"`
	SessionResolution struct {
		ResolvedBy string  `json:"resolvedBy"`
		ObservedAt string  `json:"observedAt"`
		Error      *string `json:"error"`
	} `json:"sessionResolution"`
}

func (r *routerProc) observe(t *testing.T, id string) observation {
	t.Helper()
	status, body := r.do(t, http.MethodGet, "/v1/channels/"+id+"/status", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	var o observation
	require.NoError(t, json.Unmarshal(body, &o), string(body))
	return o
}

// waitObserved polls status until ok holds: a result can be reused for 1 s
// after a listing changes.
func (r *routerProc) waitObserved(t *testing.T, id string, ok func(observation) bool) {
	t.Helper()
	require.Eventually(t, func() bool { return ok(r.observe(t, id)) }, waitTimeout, pollInterval)
}

func hasSession(sessionID string) func(observation) bool {
	return func(o observation) bool { return o.Session != nil && *o.Session.SessionID == sessionID }
}

func hasError(reason string) func(observation) bool {
	return func(o observation) bool {
		return o.SessionResolution.Error != nil && *o.SessionResolution.Error == reason
	}
}

func requireSession(t *testing.T, o observation, pid int, sessionID string) {
	t.Helper()
	require.NotNil(t, o.Session, "no session; resolution %+v", o.SessionResolution)
	assert.Equal(t, pid, o.Session.PID)
	assert.Equal(t, sessionID, *o.Session.SessionID)
	assert.Equal(t, "pid", o.SessionResolution.ResolvedBy)
	assert.Nil(t, o.SessionResolution.Error)
}

// listing is a fake `claude agents --json` output with one session.
func listing(pid int, sessionID, status string) string {
	return fmt.Sprintf(`[{"pid":%d,"sessionId":%q,"name":"work","kind":"interactive","status":%q}]`,
		pid, sessionID, status)
}

// TestClearThenResumeElsewhere is AC-1 of P-2: /clear in A gave it S2, and B
// resumed S1. Each channel follows its own process.
func TestClearThenResumeElsewhere(t *testing.T) {
	t.Parallel()

	socket := shortSocketPath(t)
	r := startRouter(t, socket)
	a := startShimUnderParent(t, "a", socket)
	b := startShimUnderParent(t, "b", socket)
	a.handshake(t)
	b.handshake(t)
	r.waitChannel(t, "a")
	r.waitChannel(t, "b")
	pa, pb := a.cmd.Process.Pid, b.cmd.Process.Pid

	r.claude.set(t, "stdout", fmt.Sprintf(
		`[{"pid":%d,"sessionId":"S1","name":"work","status":"idle"},{"pid":%d,"sessionId":"S2","name":"work","status":"idle"}]`,
		pb, pa))

	requireSession(t, r.observe(t, "a"), pa, "S2")
	requireSession(t, r.observe(t, "b"), pb, "S1")
	parents := map[string]float64{}
	for _, rec := range r.stderr.find("channel registered") {
		id, ok := rec["channel_id"].(string)
		require.True(t, ok)
		ppid, ok := rec["shim_ppid"].(float64)
		require.True(t, ok)
		parents[id] = ppid
	}
	assert.Equal(t, map[string]float64{"a": float64(pa), "b": float64(pb)}, parents, "the shims report their parents")
}

// TestDeliveryDuringFailure is AC-18 of P-2, with AC-12 and AC-14 through
// /status: delivery never waits for the CLI.
func TestDeliveryDuringFailure(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		reason string
	}{
		{"hanging", "claude_cli_timeout"},
		{"missing", "claude_cli_not_found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			const id = "failing"
			socket := shortSocketPath(t)
			r := startRouter(t, socket)
			s := startShim(t, id, socket)
			s.handshake(t)
			r.waitChannel(t, id)
			if tt.name == "hanging" {
				r.claude.set(t, "hang", "")
			} else {
				r.claude.remove(t, "claude")
			}

			type response struct {
				status int
				body   []byte
				err    error
			}
			began := time.Now()
			observed := make(chan response, 1)
			go func() {
				status, body, err := get(t.Context(), r.client, r.base+"/v1/channels/"+id+"/status")
				observed <- response{status, body, err}
			}()

			status, body := r.do(t, http.MethodPost, "/v1/channels/"+id+"/notifications", map[string]string{"content": "hi"})
			require.Equal(t, http.StatusAccepted, status, string(body))
			assert.Equal(t, channelMethod, s.next(t).Method)

			res := <-observed
			require.NoError(t, res.err)
			require.Equal(t, http.StatusOK, res.status, string(res.body))
			var o observation
			require.NoError(t, json.Unmarshal(res.body, &o), string(res.body))
			require.NotNil(t, o.SessionResolution.Error)
			assert.Equal(t, tt.reason, *o.SessionResolution.Error)
			assert.Nil(t, o.Session)
			assert.Less(t, time.Since(began), 8*time.Second, "a 5 s timeout plus at most 1 s for the pipes")
		})
	}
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

// eventStream is an open /events response.
type eventStream struct {
	body io.ReadCloser
	r    *bufio.Reader
}

// openEvents subscribes. Streams have no client timeout; ctx bounds them.
func (r *routerProc) openEvents(ctx context.Context, t *testing.T, id string) *eventStream {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.base+"/v1/channels/"+id+"/events", http.NoBody)
	require.NoError(t, err)
	resp, err := (&http.Client{}).Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, "text/event-stream", resp.Header.Get("Content-Type"))
	return &eventStream{body: resp.Body, r: bufio.NewReader(resp.Body)}
}

func (s *eventStream) next(t *testing.T) observation {
	t.Helper()
	data, err := s.r.ReadString('\n')
	require.NoError(t, err)
	blank, err := s.r.ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "\n", blank)
	payload, ok := strings.CutPrefix(strings.TrimSuffix(data, "\n"), "data: ")
	require.True(t, ok, data)
	var o observation
	require.NoError(t, json.Unmarshal([]byte(payload), &o), payload)
	return o
}

// TestEventStream is AC-24 to AC-28 of P-2, at the CLI's real pace.
func TestEventStream(t *testing.T) {
	t.Parallel()

	const id = "events"
	socket := shortSocketPath(t)
	r := startRouter(t, socket)
	s := startShim(t, id, socket)
	s.handshake(t)
	r.waitChannel(t, id)
	parent := os.Getpid() // the test starts the shim
	r.claude.set(t, "stdout", listing(parent, "S1", "busy"))

	ctx, cancel := context.WithTimeout(t.Context(), 2*waitTimeout)
	defer cancel()
	stream := r.openEvents(ctx, t, id)
	first := stream.next(t)
	requireSession(t, first, parent, "S1")
	assert.Equal(t, "busy", *first.Session.Status)

	// Two more calls find the same values. An event for them would be read
	// before the change's.
	calls := r.claude.calls(t)
	require.Eventually(t, func() bool { return r.claude.calls(t) >= calls+2 }, waitTimeout, pollInterval)
	r.claude.set(t, "stdout", listing(parent, "S1", "idle"))
	changed := stream.next(t)
	requireSession(t, changed, parent, "S1")
	assert.Equal(t, "idle", *changed.Session.Status)

	r.claude.set(t, "stdout", "not json")
	failed := stream.next(t)
	assert.Nil(t, failed.Session)
	require.NotNil(t, failed.SessionResolution.Error)
	assert.Equal(t, "unparseable_output", *failed.SessionResolution.Error)

	r.claude.set(t, "stdout", listing(parent, "S1", "idle"))
	requireSession(t, stream.next(t), parent, "S1")

	// Away: a failure, then /clear. Status sees both, so the newest result is
	// S2, and the reconnect must not replay the failure.
	cancel()
	r.claude.set(t, "stdout", "not json")
	r.waitObserved(t, id, hasError("unparseable_output"))
	r.claude.set(t, "stdout", listing(parent, "S2", "busy"))
	r.waitObserved(t, id, hasSession("S2"))
	again := r.openEvents(t.Context(), t, id).next(t)
	requireSession(t, again, parent, "S2")
}

// TestShutdownWithStream is AC-30 of P-2: an open stream doesn't hold up
// shutdown.
func TestShutdownWithStream(t *testing.T) {
	t.Parallel()

	const id = "shutdown"
	socket := shortSocketPath(t)
	r := startRouter(t, socket)
	s := startShim(t, id, socket)
	s.handshake(t)
	r.waitChannel(t, id)
	stream := r.openEvents(t.Context(), t, id)
	stream.next(t)

	began := time.Now()
	require.NoError(t, r.cmd.Process.Signal(syscall.SIGTERM))
	rest, err := io.ReadAll(stream.r)
	require.NoError(t, err, "the stream ends cleanly")
	assert.Empty(t, string(rest), "no final event")
	assert.Equal(t, 0, r.waitExit(t))
	assert.Less(t, time.Since(began), 4*time.Second, "within the 5 s shutdown limit")
	assert.NoFileExists(t, socket)
}

// TestSessionDetailsNotLogged is AC-33 of P-2: neither a session's details
// nor the CLI's stderr reach the log, even at debug level.
func TestSessionDetailsNotLogged(t *testing.T) {
	t.Parallel()

	const id = "quiet"
	nameMarker, stderrMarker := "NAME-"+rand.Text(), "STDERR-"+rand.Text()
	socket := shortSocketPath(t)
	r := startRouter(t, socket)
	s := startShim(t, id, socket)
	s.handshake(t)
	r.waitChannel(t, id)

	r.claude.set(t, "stdout", fmt.Sprintf(`[{"pid":%d,"sessionId":"S1","name":%q}]`, os.Getpid(), nameMarker))
	o := r.observe(t, id)
	require.NotNil(t, o.Session)
	assert.Equal(t, nameMarker, *o.Session.Name, "the API returns it")

	r.claude.set(t, "stderr", stderrMarker)
	r.claude.set(t, "code", "3")
	r.waitObserved(t, id, hasError("claude_cli_failed"))

	failures := r.stderr.find("session lookup failed")
	require.Len(t, failures, 1)
	assert.Equal(t, "claude_cli_failed", failures[0]["reason"])
	assert.InDelta(t, 3, failures[0]["exit_status"], 0)
	logs := r.stderr.String()
	assert.NotContains(t, logs, nameMarker)
	assert.NotContains(t, logs, stderrMarker)
}

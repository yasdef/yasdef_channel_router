//go:build integration

package integration

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const channelMethod = "notifications/claude/channel"

// TestMainPath is scenario 1 in quality.md, with P-2's session fields
// (AC-7 to AC-9).
func TestMainPath(t *testing.T) {
	t.Parallel()

	const id = "main_path"
	socket := shortSocketPath(t)
	r := startRouter(t, socket)
	s := startShim(t, id, socket)
	s.handshake(t)
	r.waitChannel(t, id)

	// P-2: a background entry without a pid is valid and never matches. The
	// shim's parent is this test; its entry omits fields and has an unknown
	// status.
	r.claude.set(t, "stdout", fmt.Sprintf(
		`[{"kind":"background","state":"blocked","name":"main_path"},`+
			`{"pid":%d,"sessionId":"S1","name":"main_path","status":"pondering","startedAt":1795339658876}]`,
		os.Getpid()))
	o := r.observe(t, id)
	requireSession(t, o, os.Getpid(), "S1")
	assert.Equal(t, "pondering", *o.Session.Status, "passed through")
	assert.Nil(t, o.Session.Kind, "omitted")
	assert.Nil(t, o.Session.State, "omitted")
	assert.Equal(t, "2026-11-22T09:27:38.876Z", *o.Session.StartedAt)
	assert.Regexp(t, `^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z$`, o.SessionResolution.ObservedAt)

	marker := "MARKER-" + rand.Text()
	content := "Reply with the single word pong. " + marker
	status, body := r.do(t, http.MethodPost, "/v1/channels/"+id+"/notifications", map[string]string{"content": content})
	require.Equal(t, http.StatusAccepted, status, string(body))
	var accepted struct {
		NotificationID string `json:"notificationId"`
		State          string `json:"state"`
	}
	require.NoError(t, json.Unmarshal(body, &accepted))
	assert.Equal(t, "sent", accepted.State)

	require.Eventually(t, func() bool {
		status, body := r.do(t, http.MethodGet, "/v1/channels/"+id+"/notifications/"+accepted.NotificationID, nil)
		var n struct {
			State string `json:"state"`
		}
		return status == http.StatusOK && json.Unmarshal(body, &n) == nil && n.State == "written"
	}, waitTimeout, pollInterval)

	m := s.next(t)
	assert.Equal(t, channelMethod, m.Method)
	assert.Empty(t, m.ID, "a notification has no id")
	var params struct {
		Content string `json:"content"`
	}
	require.NoError(t, json.Unmarshal(m.Params, &params), m.raw)
	assert.Equal(t, content, params.Content)

	require.NoError(t, s.stdin.Close())
	assert.Equal(t, 0, s.waitExit(t))
	for m := range s.messages {
		require.NoError(t, m.err, "stdout line %q", m.raw)
		assert.NotEqual(t, channelMethod, m.Method, "more than one channel notification")
	}

	assert.Equal(t, 0, r.stop(t))
	assert.NoFileExists(t, socket, "a clean shutdown removes the socket")

	// Both ran at debug level, the most a log could carry.
	assert.NotEmpty(t, s.stderr.find("notification written"), "shim debug log")
	assert.NotEmpty(t, r.stderr.find("notification written"), "router log")
	assert.NotContains(t, r.stderr.String(), marker, "router logged notification content")
	assert.NotContains(t, s.stderr.String(), marker, "shim logged notification content")
}

// TestDisconnect is scenario 2 in quality.md.
func TestDisconnect(t *testing.T) {
	t.Parallel()

	const id = "disconnect"
	socket := shortSocketPath(t)
	r := startRouter(t, socket)
	s := startShim(t, id, socket)
	s.handshake(t)
	r.waitChannel(t, id)

	require.NoError(t, s.stdin.Close())
	assert.Equal(t, 0, s.waitExit(t))

	require.Eventually(t, func() bool {
		status, _ := r.do(t, http.MethodGet, "/v1/channels/"+id+"/status", nil)
		return status == http.StatusNotFound
	}, waitTimeout, pollInterval, "channel not removed")
	status, body := r.do(t, http.MethodPost, "/v1/channels/"+id+"/notifications", map[string]string{"content": "hi"})
	assert.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, "channel_not_found", errorCode(t, body))
}

// TestRouterStartsLate is scenario 3 in quality.md: the shim registers on
// its one retry.
func TestRouterStartsLate(t *testing.T) {
	t.Parallel()

	const id = "late_router"
	socket := shortSocketPath(t)
	s := startShim(t, id, socket)
	s.handshake(t)
	s.waitLog(t, "router link failed, retrying")

	r := startRouter(t, socket)
	r.waitChannel(t, id)
	assert.True(t, s.running())
}

// TestRouterNeverStarts is the variant of scenario 3: the retry fails too.
func TestRouterNeverStarts(t *testing.T) {
	t.Parallel()

	s := startShim(t, "no_router", shortSocketPath(t))
	s.handshake(t)
	began := time.Now()
	assert.Equal(t, 1, s.waitExit(t))
	assert.GreaterOrEqual(t, time.Since(began), 4*time.Second, "exited without waiting for the retry")
}

// TestDuplicateID is scenario 4 in quality.md.
func TestDuplicateID(t *testing.T) {
	t.Parallel()

	const id = "duplicate"
	socket := shortSocketPath(t)
	r := startRouter(t, socket)
	first := startShim(t, id, socket)
	first.handshake(t)
	r.waitChannel(t, id)

	second := startShim(t, id, socket)
	second.handshake(t)
	assert.Equal(t, 1, second.waitExit(t))
	assert.Len(t, r.stderr.find("channel rejected"), 2, "the first attempt and the retry")

	assert.True(t, first.running())
	status, body := r.do(t, http.MethodGet, "/v1/channels/"+id+"/status", nil)
	require.Equal(t, http.StatusOK, status)
	var ch channelStatus
	require.NoError(t, json.Unmarshal(body, &ch))
	assert.Equal(t, first.cmd.Process.Pid, ch.ShimPID)
}

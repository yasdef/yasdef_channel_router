package router

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yasdef/yasdef_channel_router/internal/link"
)

const timestampPattern = `^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z$`

func requireAPIError(t *testing.T, gotStatus int, body []byte, wantStatus int, wantCode string) {
	t.Helper()
	require.Equal(t, wantStatus, gotStatus, string(body))
	e := decode[errorJSON](t, body)
	assert.Equal(t, wantCode, e.Error.Code)
	assert.NotEmpty(t, e.Error.Message)
}

// keys returns the sorted top-level keys of a JSON object.
func keys(t *testing.T, body []byte) []string {
	t.Helper()
	m := decode[map[string]json.RawMessage](t, body)
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	return ks
}

func TestNewValidates(t *testing.T) {
	t.Parallel()

	_, err := New(Config{Sessions: &fakeSessions{}})
	require.ErrorIs(t, err, errInvalidAckTimeout)
	_, err = New(Config{AckTimeout: testAckTimeout})
	require.ErrorIs(t, err, errNoSessions)
}

func TestGetHealth(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	status, body := tr.call(t, http.MethodGet, "/healthz", "")
	require.Equal(t, http.StatusOK, status)
	assert.JSONEq(t, `{"status":"ok","version":"test","channels":0}`, string(body))

	connectShim(t, tr.socket, "a")
	_, body = tr.call(t, http.MethodGet, "/healthz", "")
	assert.JSONEq(t, `{"status":"ok","version":"test","channels":1}`, string(body))
}

func TestGetAllChannels(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	status, body := tr.call(t, http.MethodGet, "/v1/channels", "")
	require.Equal(t, http.StatusOK, status)
	assert.JSONEq(t, `{"channels":[]}`, string(body))

	connectShim(t, tr.socket, "b")
	connectShim(t, tr.socket, "a")
	_, body = tr.call(t, http.MethodGet, "/v1/channels", "")
	got := decode[channelsJSON](t, body).Channels
	require.Len(t, got, 2)
	assert.Equal(t, "b", got[0].ChannelID, "oldest first")
	assert.Equal(t, "a", got[1].ChannelID)
	assert.Equal(t, 4242, got[0].ShimPID)
	assert.Regexp(t, timestampPattern, got[0].ConnectedAt)
}

func TestRequestStatusByChannelID(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	status, body := tr.call(t, http.MethodGet, "/v1/channels/a/status", "")
	requireAPIError(t, status, body, http.StatusNotFound, codeChannelNotFound)

	s := connectShim(t, tr.socket, "a")
	status, body = tr.call(t, http.MethodGet, "/v1/channels/a/status", "")
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, []string{
		"channelId", "connectedAt", "notifications", "session", "sessionResolution", "shimPid",
	}, keys(t, body))
	got := decode[channelStatusJSON](t, body)
	assert.Equal(t, countersJSON{}, got.Notifications)

	written := tr.notify(t, "a", "one")
	s.read(t)
	s.send(t, link.Ack{ID: written.NotificationID})
	failed := tr.notify(t, "a", "two")
	s.read(t)
	s.send(t, link.Ack{ID: failed.NotificationID, Error: "broken"})
	tr.notify(t, "a", "three")
	tr.waitState(t, "a", failed.NotificationID, stateFailed)

	_, body = tr.call(t, http.MethodGet, "/v1/channels/a/status", "")
	got = decode[channelStatusJSON](t, body)
	assert.Equal(t, "a", got.ChannelID)
	assert.Equal(t, 4242, got.ShimPID)
	assert.Equal(t, 3, got.Notifications.Sent)
	assert.Equal(t, 1, got.Notifications.Written)
	assert.Equal(t, 1, got.Notifications.Failed)
	require.NotNil(t, got.Notifications.LastWrittenAt)
	assert.Regexp(t, timestampPattern, *got.Notifications.LastWrittenAt)
}

func TestNotifyWritten(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	s := connectShim(t, tr.socket, "a")

	status, body := tr.call(t, http.MethodPost, "/v1/channels/a/notifications", `{"content":"héllo"}`)
	require.Equal(t, http.StatusAccepted, status, string(body))
	assert.Equal(t, []string{
		"channelId", "contentBytes", "failedAt", "failureReason", "notificationId", "sentAt", "state", "writtenAt",
	}, keys(t, body))
	sent := decode[notificationJSON](t, body)
	assert.Regexp(t, `^[0-9a-f]{32}$`, sent.NotificationID)
	assert.Equal(t, "a", sent.ChannelID)
	assert.Equal(t, stateSent, sent.State)
	assert.Regexp(t, timestampPattern, sent.SentAt)
	assert.Nil(t, sent.WrittenAt)
	assert.Nil(t, sent.FailedAt)
	assert.Nil(t, sent.FailureReason)
	assert.Equal(t, len("héllo"), sent.ContentBytes)

	assert.Equal(t, link.Notify{ID: sent.NotificationID, Content: "héllo"}, s.read(t))
	s.send(t, link.Ack{ID: sent.NotificationID})

	got := tr.waitState(t, "a", sent.NotificationID, stateWritten)
	require.NotNil(t, got.WrittenAt)
	assert.Regexp(t, timestampPattern, *got.WrittenAt)
	assert.Nil(t, got.FailedAt)
	assert.Nil(t, got.FailureReason)
}

func TestNotifyFailed(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		ackTimeout time.Duration
		ack        func(t *testing.T, s *fakeShim, id string)
		want       string
	}{
		{"shim error", testAckTimeout, func(t *testing.T, s *fakeShim, id string) {
			t.Helper()
			s.send(t, link.Ack{ID: id, Error: "broken pipe"})
		}, reasonShimError},
		{"timeout", 10 * time.Millisecond, func(*testing.T, *fakeShim, string) {}, reasonTimeout},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tr := startRouter(t, tt.ackTimeout, nil)
			s := connectShim(t, tr.socket, "a")
			n := tr.notify(t, "a", "hi")
			s.read(t)
			tt.ack(t, s, n.NotificationID)

			got := tr.waitState(t, "a", n.NotificationID, stateFailed)
			assert.Equal(t, new(tt.want), got.FailureReason)
			require.NotNil(t, got.FailedAt)
			assert.Regexp(t, timestampPattern, *got.FailedAt)
			assert.Nil(t, got.WrittenAt)
		})
	}
}

func TestNotifyRequestErrors(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	connectShim(t, tr.socket, "a")

	tests := []struct {
		name        string
		channel     string
		contentType string
		body        string
		wantStatus  int
		wantCode    string
	}{
		{"malformed JSON", "a", "application/json", `{"content":`, http.StatusBadRequest, codeInvalidRequest},
		{"unknown field", "a", "application/json", `{"content":"x","meta":1}`, http.StatusBadRequest, codeInvalidRequest},
		{"missing content", "a", "application/json", `{}`, http.StatusBadRequest, codeInvalidRequest},
		{"empty content", "a", "application/json", `{"content":""}`, http.StatusBadRequest, codeInvalidRequest},
		{"null content", "a", "application/json", `{"content":null}`, http.StatusBadRequest, codeInvalidRequest},
		{"trailing data", "a", "application/json", `{"content":"x"} {}`, http.StatusBadRequest, codeInvalidRequest},
		{"not an object", "a", "application/json", `"x"`, http.StatusBadRequest, codeInvalidRequest},
		{"no content type", "a", "", `{"content":"x"}`, http.StatusUnsupportedMediaType, codeUnsupportedMediaType},
		{"form content type", "a", "application/x-www-form-urlencoded", `{"content":"x"}`, http.StatusUnsupportedMediaType, codeUnsupportedMediaType},
		{"text content type", "a", "text/plain", `{"content":"x"}`, http.StatusUnsupportedMediaType, codeUnsupportedMediaType},
		{"body over 64 KiB", "a", "application/json", `{"content":"` + strings.Repeat("x", maxBodyBytes) + `"}`, http.StatusRequestEntityTooLarge, codeContentTooLarge},
		{"unknown channel", "b", "application/json", `{"content":"x"}`, http.StatusNotFound, codeChannelNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
				tr.api.URL+"/v1/channels/"+tt.channel+"/notifications", strings.NewReader(tt.body))
			require.NoError(t, err)
			if tt.contentType != "" {
				req.Header.Set("Content-Type", tt.contentType)
			}
			status, body := send(t, tr.api.Client(), req)
			requireAPIError(t, status, body, tt.wantStatus, tt.wantCode)
		})
	}

	_, body := tr.call(t, http.MethodGet, "/v1/channels/a/status", "")
	assert.Zero(t, decode[channelStatusJSON](t, body).Notifications.Sent, "no notification was created")
}

func TestNotifyAccepts(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	connectShim(t, tr.socket, "a").drain()

	tests := []struct {
		name        string
		contentType string
		body        string
	}{
		{"charset parameter", "application/json; charset=utf-8", `{"content":"x"}`},
		{"upper-case media type", "Application/JSON", `{"content":"x"}`},
		{"body of exactly 64 KiB", "application/json", `{"content":"` + strings.Repeat("x", maxBodyBytes-len(`{"content":""}`)) + `"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
				tr.api.URL+"/v1/channels/a/notifications", strings.NewReader(tt.body))
			require.NoError(t, err)
			req.Header.Set("Content-Type", tt.contentType)
			status, body := send(t, tr.api.Client(), req)
			require.Equal(t, http.StatusAccepted, status, string(body))
		})
	}
}

func TestNotifyChannelLost(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	// A link whose shim end is closed, with no reader to clean it up.
	routerEnd, shimEnd := net.Pipe()
	require.NoError(t, shimEnd.Close())
	require.NoError(t, tr.channels.register(&channel{id: "a", link: newLinkConn(routerEnd, testAckTimeout)}))

	status, body := tr.call(t, http.MethodPost, "/v1/channels/a/notifications", `{"content":"hi"}`)
	requireAPIError(t, status, body, http.StatusBadGateway, codeChannelLost)

	tr.records.mu.Lock()
	require.Len(t, tr.records.order, 1)
	id := tr.records.order[0]
	tr.records.mu.Unlock()
	got := tr.notification(t, "a", id)
	assert.Equal(t, stateFailed, got.State)
	assert.Equal(t, new(reasonChannelLost), got.FailureReason)
}

func TestNotifyWriteTimeout(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, 20*time.Millisecond, nil)
	connectShim(t, tr.socket, "a") // never reads again
	body := `{"content":"` + strings.Repeat("x", 60<<10) + `"}`

	// Socket buffers differ per OS, so post until they are full.
	var status int
	var resp []byte
	for range 100 {
		if status, resp = tr.call(t, http.MethodPost, "/v1/channels/a/notifications", body); status != http.StatusAccepted {
			break
		}
	}
	requireAPIError(t, status, resp, http.StatusBadGateway, codeChannelLost)
	tr.waitRemoved(t, "a")

	tr.records.mu.Lock()
	id := tr.records.order[len(tr.records.order)-1]
	tr.records.mu.Unlock()
	got := tr.notification(t, "a", id)
	assert.Equal(t, stateFailed, got.State)
	assert.Equal(t, new(reasonChannelLost), got.FailureReason, "the write failed; no ack was awaited")
}

func TestGetNotificationByIDNotFound(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	connectShim(t, tr.socket, "a")
	connectShim(t, tr.socket, "b")
	n := tr.notify(t, "a", "hi")

	tests := []struct {
		name string
		path string
	}{
		{"unknown id", "/v1/channels/a/notifications/00000000000000000000000000000000"},
		{"another channel's id", "/v1/channels/b/notifications/" + n.NotificationID},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			status, body := tr.call(t, http.MethodGet, tt.path, "")
			requireAPIError(t, status, body, http.StatusNotFound, codeNotificationNotFound)
		})
	}
}

func TestNotificationOutlivesChannel(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	s := connectShim(t, tr.socket, "a")
	n := tr.notify(t, "a", "hi")
	s.read(t)
	s.send(t, link.Ack{ID: n.NotificationID})
	tr.waitState(t, "a", n.NotificationID, stateWritten)

	require.NoError(t, s.conn.Close())
	tr.waitRemoved(t, "a")

	assert.Equal(t, stateWritten, tr.notification(t, "a", n.NotificationID).State)
	status, body := tr.call(t, http.MethodPost, "/v1/channels/a/notifications", `{"content":"hi"}`)
	requireAPIError(t, status, body, http.StatusNotFound, codeChannelNotFound)
}

func TestHostGuard(t *testing.T) {
	t.Parallel()

	tr := startRouter(t, testAckTimeout, nil)
	connectShim(t, tr.socket, "a") // so a passed guard would subscribe
	t.Cleanup(func() { assert.Empty(t, tr.source.subscriptions(), "the CLI isn't used") })
	u, err := url.Parse(tr.api.URL)
	require.NoError(t, err)
	port := u.Port()

	tests := []struct {
		host string
		ok   bool
	}{
		{"127.0.0.1:" + port, true},
		{"localhost:" + port, true},
		{"LocalHost:" + port, true},
		{"[::1]:" + port, true},
		{"127.0.0.2:" + port, true},
		{"evil.example:" + port, false},
		{"localhost.evil.example:" + port, false},
		{"10.0.0.1:" + port, false},
		{"[::2]:" + port, false},
		{"127.0.0.1:1", false},
		{"127.0.0.1", false},
		{"localhost", false},
	}
	for _, tt := range tests {
		t.Run(tt.host, func(t *testing.T) {
			t.Parallel()

			paths := []string{"/healthz", "/v1/channels"}
			if !tt.ok {
				paths = append(paths, "/unknown", // the guard runs before routing
					"/v1/channels/a/status", "/v1/channels/a/events")
			}
			for _, path := range paths {
				req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, tr.api.URL+path, http.NoBody)
				require.NoError(t, err)
				req.Host = tt.host
				status, body := send(t, tr.api.Client(), req)
				if tt.ok {
					assert.NotEqual(t, http.StatusForbidden, status, path)
				} else {
					requireAPIError(t, status, body, http.StatusForbidden, codeForbiddenHost)
				}
			}
		})
	}
}

func TestHostGuardWithoutLocalAddr(t *testing.T) {
	t.Parallel()

	r, err := New(Config{AckTimeout: testAckTimeout, Sessions: &fakeSessions{}})
	require.NoError(t, err)
	w := httptest.NewRecorder()
	r.handler().ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://127.0.0.1:8790/healthz", http.NoBody))
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestRecoverPanics(t *testing.T) {
	t.Parallel()

	r, err := New(Config{AckTimeout: testAckTimeout, Sessions: &fakeSessions{}})
	require.NoError(t, err)
	h := r.recoverPanics(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }))

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", http.NoBody))
	requireAPIError(t, w.Code, w.Body.Bytes(), http.StatusInternalServerError, codeInternal)

	abort := r.recoverPanics(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	assert.PanicsWithValue(t, http.ErrAbortHandler, func() {
		abort.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", http.NoBody))
	})
}

func TestContentNeverLogged(t *testing.T) {
	t.Parallel()

	const marker = "MARKER-7f3c1a"
	tr := startRouter(t, testAckTimeout, nil)
	s := connectShim(t, tr.socket, "a")

	content := "content " + marker
	n := tr.notify(t, "a", content)
	s.read(t)
	s.send(t, link.Ack{ID: n.NotificationID})
	tr.waitState(t, "a", n.NotificationID, stateWritten)
	tr.call(t, http.MethodPost, "/v1/channels/a/notifications", `{"content":"`+marker+`","x":1}`)
	tr.call(t, http.MethodPost, "/v1/channels/a/notifications", `{"content":"`+marker)
	tr.call(t, http.MethodGet, "/healthz", "") // on the same connection, so the POSTs are logged by now

	logs := tr.logs.String()
	assert.Contains(t, logs, fmt.Sprintf(`"content_bytes":%d`, len(content)))
	assert.Contains(t, logs, `"msg":"api request"`)
	assert.NotContains(t, logs, marker)
}

func TestServeAPI(t *testing.T) {
	t.Parallel()

	r, err := New(Config{Version: "test", AckTimeout: testAckTimeout, Logger: slog.New(slog.DiscardHandler), Sessions: &fakeSessions{}})
	require.NoError(t, err)
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- r.ServeAPI(ctx, ln) }()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+ln.Addr().String()+"/healthz", http.NoBody)
	require.NoError(t, err)
	status, _ := send(t, http.DefaultClient, req)
	assert.Equal(t, http.StatusOK, status)

	cancel()
	require.NoError(t, <-served)
}

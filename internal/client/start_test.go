package client

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yasdef/yasdef_channel_router/internal/link"
	"github.com/yasdef/yasdef_channel_router/internal/session"
)

// fakeTerminal records the commands Start opens.
type fakeTerminal struct {
	err error

	mu       sync.Mutex
	commands []string
}

func (f *fakeTerminal) open(_ context.Context, command string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commands = append(f.commands, command)
	return f.err
}

func (f *fakeTerminal) opened() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.commands...)
}

// byOp answers each op with its own script.
func byOp(scripts map[string]script) script {
	return func(t *testing.T, req link.Request, enc *link.Encoder, dec *link.Decoder) {
		t.Helper()
		answer, ok := scripts[req.Op]
		if !assert.True(t, ok, "unexpected op %q", req.Op) {
			return
		}
		answer(t, req, enc, dec)
	}
}

func channels(ids ...string) json.RawMessage {
	list := channelList{Channels: []channelEntry{}}
	for _, id := range ids {
		list.Channels = append(list.Channels, channelEntry{ChannelID: id})
	}
	b, err := json.Marshal(list)
	if err != nil {
		panic(err)
	}
	return b
}

var (
	reviewerEntry  = json.RawMessage(`{"channelId":"reviewer","connectedAt":"2026-12-06T10:00:00.000Z","shimPid":42}`)
	reviewerStatus = json.RawMessage(`{"channelId":"reviewer","session":null,"sessionResolution":{"error":"claude_cli_not_found"}}`)
)

func TestStart(t *testing.T) {
	t.Parallel()

	opts := StartOptions{
		ChannelID: "reviewer",
		Cwd:       "/work/x",
		ClaudeBin: "/bin/claude",
		Self:      "/bin/ycr",
		Model:     "opus",
		Name:      "reviewer",
		ExtraArgs: []string{"--permission-mode", "auto"},
	}
	wantCommand := `cd -- '/work/x' && exec '/bin/claude'` +
		` --mcp-config '{"mcpServers":{"yasdef_channel":{"command":"/bin/ycr","args":["channel"],"env":{"YASDEF_CHANNEL_ID":"reviewer"}}}}'` +
		` --dangerously-load-development-channels server:yasdef_channel --model 'opus' --name 'reviewer' '--permission-mode' 'auto'`
	registered := map[string]script{
		"channels":     send(link.Result{Body: channels("other")}),
		"wait_channel": send(link.Result{Body: reviewerEntry}),
		"status":       send(link.Result{Body: reviewerStatus}),
	}
	listed := link.Request{Op: "channels"}
	waited := link.Request{Op: "wait_channel", ChannelID: "reviewer"}
	status := link.Request{Op: "status", ChannelID: "reviewer"}

	tests := []struct {
		name         string
		scripts      map[string]script
		openErr      error
		timeout      time.Duration
		want         json.RawMessage
		wantErr      error
		wantMessage  string
		wantRequests []link.Request
		wantOpened   bool
	}{
		{
			name:         "typical start",
			scripts:      registered,
			want:         reviewerStatus,
			wantRequests: []link.Request{listed, waited, status},
			wantOpened:   true,
		},
		{
			name:         "channel id in use",
			scripts:      map[string]script{"channels": send(link.Result{Body: channels("other", "reviewer")})},
			wantErr:      errChannelInUse,
			wantMessage:  "channel reviewer is already connected",
			wantRequests: []link.Request{listed},
		},
		{
			name:         "terminal fails",
			scripts:      registered,
			openErr:      fmt.Errorf("%w: Not authorized to send Apple events to Terminal. (-1743)", errTerminal),
			wantErr:      errTerminal,
			wantMessage:  "-1743",
			wantRequests: []link.Request{listed},
			wantOpened:   true,
		},
		{
			name: "never registers",
			scripts: map[string]script{
				"channels":     send(link.Result{Body: channels()}),
				"wait_channel": sendThenHang(),
			},
			timeout:      50 * time.Millisecond,
			wantErr:      errNotRegistered,
			wantMessage:  "Troubleshooting",
			wantRequests: []link.Request{listed, waited},
			wantOpened:   true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := startFakeRouter(t, byOp(tt.scripts))
			term := &fakeTerminal{err: tt.openErr}
			timeout := tt.timeout
			if timeout == 0 {
				timeout = testTimeout
			}
			c, err := New(Config{Socket: f.socket, Timeout: timeout, Open: term.open})
			require.NoError(t, err)

			got, err := c.Start(t.Context(), opts)

			if tt.wantErr == nil {
				require.NoError(t, err)
				assert.JSONEq(t, string(tt.want), string(got))
			} else {
				require.ErrorIs(t, err, tt.wantErr)
				assert.Contains(t, err.Error(), tt.wantMessage)
				assert.Nil(t, got)
			}
			assert.Equal(t, tt.wantRequests, f.recorded())
			if tt.wantOpened {
				assert.Equal(t, []string{wantCommand}, term.opened())
			} else {
				assert.Empty(t, term.opened())
			}
		})
	}
}

func TestStartRouterUnreachable(t *testing.T) {
	t.Parallel()

	term := &fakeTerminal{}
	c, err := New(Config{Socket: socketPath(t), Timeout: testTimeout, Open: term.open})
	require.NoError(t, err)

	got, err := c.Start(t.Context(), StartOptions{ChannelID: "reviewer"})
	require.ErrorIs(t, err, ErrRouterUnreachable)
	assert.Nil(t, got)
	assert.Empty(t, term.opened(), "nothing launched")
}

// statuses answers the n-th status request with the n-th body, and the last
// body after that. The client may leave mid-write at its deadline.
func statuses(bodies ...json.RawMessage) script {
	var n atomic.Int32
	return func(_ *testing.T, _ link.Request, enc *link.Encoder, _ *link.Decoder) {
		i := min(int(n.Add(1))-1, len(bodies)-1)
		_ = enc.Encode(link.Result{Body: bodies[i]}) //nolint:errcheck // see above
	}
}

// fakeList returns one snapshot and counts the calls.
type fakeList struct {
	snapshot session.Snapshot
	calls    atomic.Int32
}

func (f *fakeList) list(context.Context) session.Snapshot {
	f.calls.Add(1)
	return f.snapshot
}

func implementerStatus(sessionID string) json.RawMessage {
	return json.RawMessage(`{"channelId":"implementer","session":{"pid":51200,"sessionId":"` + sessionID +
		`"},"sessionResolution":{"resolvedBy":"pid","error":null}}`)
}

func TestResume(t *testing.T) {
	t.Parallel()

	const s1 = "e4c130d6-0b1a-4c55-9d0e-2f6a8b7c9d10"
	opts := StartOptions{
		ChannelID: "implementer",
		Cwd:       "/work/x",
		ClaudeBin: "/bin/claude",
		Self:      "/bin/ycr",
		Model:     "opus",
		ExtraArgs: []string{"--permission-mode", "auto"},
	}
	wantCommand := `cd -- '/work/x' && exec '/bin/claude'` +
		` --mcp-config '{"mcpServers":{"yasdef_channel":{"command":"/bin/ycr","args":["channel"],"env":{"YASDEF_CHANNEL_ID":"implementer"}}}}'` +
		` --dangerously-load-development-channels server:yasdef_channel --resume '` + s1 + `' --model 'opus' '--permission-mode' 'auto'`
	unresolved := json.RawMessage(`{"channelId":"implementer","session":null,"sessionResolution":{"resolvedBy":"none","error":"no_matching_session"}}`)
	notFound := json.RawMessage(`{"channelId":"implementer","session":null,"sessionResolution":{"resolvedBy":"none","error":"claude_cli_not_found"}}`)
	resumed := func(bodies ...json.RawMessage) map[string]script {
		return map[string]script{
			"channels":     send(link.Result{Body: channels("other")}),
			"wait_channel": send(link.Result{Body: reviewerEntry}),
			"status":       statuses(bodies...),
		}
	}
	listed := link.Request{Op: "channels"}
	waited := link.Request{Op: "wait_channel", ChannelID: "implementer"}
	status := link.Request{Op: "status", ChannelID: "implementer"}
	entries := func(es ...session.Entry) session.Snapshot { return session.Snapshot{Entries: es} }

	tests := []struct {
		name         string
		scripts      map[string]script
		listing      session.Snapshot
		timeout      time.Duration
		want         json.RawMessage
		wantErr      error
		wantMessage  string
		wantRequests []link.Request
		wantOpened   bool
	}{
		{
			name:         "typical resume",
			scripts:      resumed(unresolved, implementerStatus(s1)),
			listing:      entries(session.Entry{PID: new(7), SessionID: new("other")}),
			want:         implementerStatus(s1),
			wantRequests: []link.Request{listed, waited, status, status},
			wantOpened:   true,
		},
		{
			name:    "open interactive session",
			scripts: resumed(),
			listing: entries(session.Entry{
				PID: new(51200), SessionID: new(s1), Kind: new("interactive"), Name: new("impl"), Cwd: new("/w"),
			}),
			wantErr:      errSessionOpen,
			wantMessage:  "kind=interactive pid=51200 name=impl cwd=/w; close it with /exit",
			wantRequests: []link.Request{listed},
		},
		{
			name:         "open background session",
			scripts:      resumed(),
			listing:      entries(session.Entry{PID: new(51200), SessionID: new(s1), Kind: new("background")}),
			wantErr:      errSessionOpen,
			wantMessage:  "claude stop",
			wantRequests: []link.Request{listed},
		},
		{
			name:         "listed without a process",
			scripts:      resumed(implementerStatus(s1)),
			listing:      entries(session.Entry{SessionID: new(s1), Kind: new("background")}),
			want:         implementerStatus(s1),
			wantRequests: []link.Request{listed, waited, status},
			wantOpened:   true,
		},
		{
			name:         "its window was cleared",
			scripts:      resumed(implementerStatus(s1)),
			listing:      entries(session.Entry{PID: new(51200), SessionID: new("S2")}),
			want:         implementerStatus(s1),
			wantRequests: []link.Request{listed, waited, status},
			wantOpened:   true,
		},
		{
			name:         "lookup fails",
			scripts:      resumed(),
			listing:      session.Snapshot{Failure: session.ReasonCLITimeout},
			wantErr:      errLookupFailed,
			wantMessage:  "claude_cli_timeout",
			wantRequests: []link.Request{listed},
		},
		{
			name:         "copy",
			scripts:      resumed(implementerStatus("S9")),
			want:         implementerStatus("S9"),
			wantErr:      errCopied,
			wantMessage:  "continued in session S9, not " + s1,
			wantRequests: []link.Request{listed, waited, status},
			wantOpened:   true,
		},
		{
			name:        "unverified",
			scripts:     resumed(notFound),
			timeout:     50 * time.Millisecond,
			want:        notFound,
			wantErr:     errUnverified,
			wantMessage: "claude_cli_not_found",
			wantOpened:  true,
		},
		{
			name: "unknown session id",
			scripts: map[string]script{
				"channels":     send(link.Result{Body: channels()}),
				"wait_channel": sendThenHang(),
			},
			timeout:      50 * time.Millisecond,
			wantErr:      errNotRegistered,
			wantMessage:  "Troubleshooting",
			wantRequests: []link.Request{listed, waited},
			wantOpened:   true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := startFakeRouter(t, byOp(tt.scripts))
			term := &fakeTerminal{}
			list := &fakeList{snapshot: tt.listing}
			timeout := tt.timeout
			if timeout == 0 {
				timeout = testTimeout
			}
			c, err := New(Config{
				Socket: f.socket, Timeout: timeout, Open: term.open, List: list.list, StatusInterval: time.Millisecond,
			})
			require.NoError(t, err)

			got, err := c.Resume(t.Context(), s1, opts)

			if tt.wantErr == nil {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, tt.wantErr)
				assert.Contains(t, err.Error(), tt.wantMessage)
				require.NotErrorIs(t, err, ErrRouterUnreachable, "the router is up")
			}
			if tt.want == nil {
				assert.Nil(t, got)
			} else {
				assert.JSONEq(t, string(tt.want), string(got))
			}
			if tt.wantRequests != nil {
				assert.Equal(t, tt.wantRequests, f.recorded())
			}
			assert.Equal(t, int32(1), list.calls.Load())
			if tt.wantOpened {
				assert.Equal(t, []string{wantCommand}, term.opened())
			} else {
				assert.Empty(t, term.opened())
			}
		})
	}
}

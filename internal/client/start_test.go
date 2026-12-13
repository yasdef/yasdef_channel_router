package client

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yasdef/yasdef_channel_router/internal/link"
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
			wantMessage:  "development-channels warning",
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

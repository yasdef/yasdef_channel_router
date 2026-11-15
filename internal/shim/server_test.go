package shim

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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

func debugLogger(w io.Writer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

// rawClient speaks raw JSON-RPC to a server, as Claude Code does, so tests
// see the exact bytes on the server's stdout.
type rawClient struct {
	in          io.Writer
	out         *bufio.Scanner
	transport   *channelTransport
	initialized chan struct{}
	logs        *syncBuffer
}

// startServer serves MCP over pipes until the test ends.
func startServer(t *testing.T) *rawClient {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	c := &rawClient{
		in:          inW,
		out:         bufio.NewScanner(outR),
		transport:   &channelTransport{inner: &mcp.IOTransport{Reader: inR, Writer: outW}},
		initialized: make(chan struct{}),
		logs:        &syncBuffer{},
	}
	var once sync.Once
	server := newServer("1.2.3", debugLogger(c.logs), func() { once.Do(func() { close(c.initialized) }) })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Run(ctx, c.transport) }()
	t.Cleanup(func() {
		cancel()
		_ = inW.Close()
		_ = outR.Close()
		<-done
	})
	return c
}

func (c *rawClient) send(t *testing.T, msg string) {
	t.Helper()
	_, err := io.WriteString(c.in, msg+"\n")
	require.NoError(t, err)
}

func (c *rawClient) readLine(t *testing.T) string {
	t.Helper()
	require.True(t, c.out.Scan(), "server output ended: %v", c.out.Err())
	return c.out.Text()
}

type initializeResponse struct {
	Result *struct {
		ProtocolVersion string          `json:"protocolVersion"`
		Capabilities    json.RawMessage `json:"capabilities"`
		ServerInfo      struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
		Instructions string `json:"instructions"`
	} `json:"result"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func (c *rawClient) initialize(t *testing.T, protocolVersion string) initializeResponse {
	t.Helper()
	c.send(t, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+protocolVersion+
		`","capabilities":{},"clientInfo":{"name":"test","version":"0"}}}`)
	var resp initializeResponse
	require.NoError(t, json.Unmarshal([]byte(c.readLine(t)), &resp))
	return resp
}

// handshake completes initialize and notifications/initialized.
func (c *rawClient) handshake(t *testing.T) {
	t.Helper()
	resp := c.initialize(t, "2025-11-25")
	require.NotNil(t, resp.Result)
	c.send(t, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	select {
	case <-c.initialized:
	case <-time.After(5 * time.Second):
		require.FailNow(t, "initialized handler not called")
	}
}

func TestInitializeResult(t *testing.T) {
	t.Parallel()
	c := startServer(t)

	resp := c.initialize(t, "2025-11-25")

	require.Nil(t, resp.Error)
	require.NotNil(t, resp.Result)
	assert.Equal(t, "2025-11-25", resp.Result.ProtocolVersion)
	assert.JSONEq(t, `{"experimental":{"claude/channel":{}}}`, string(resp.Result.Capabilities))
	assert.Equal(t, "yasdef_channel", resp.Result.ServerInfo.Name)
	assert.Equal(t, "1.2.3", resp.Result.ServerInfo.Version)
	assert.Equal(t, instructions, resp.Result.Instructions)
}

func TestProtocolVersionNever20260728(t *testing.T) {
	t.Parallel()
	c := startServer(t)

	resp := c.initialize(t, "2026-07-28")

	if resp.Result != nil {
		assert.Contains(t, supportedProtocolVersions(), resp.Result.ProtocolVersion)
	} else {
		require.NotNil(t, resp.Error)
	}
}

func TestChannelNotificationBytes(t *testing.T) {
	t.Parallel()
	c := startServer(t)
	c.handshake(t)

	go func() { assert.NoError(t, c.transport.emit(t.Context(), "say \"hi\"\nnow")) }()

	//nolint:testifylint // the exact bytes Claude Code reads are the point, not JSON equality
	assert.Equal(t,
		`{"jsonrpc":"2.0","method":"notifications/claude/channel","params":{"content":"say \"hi\"\nnow"}}`,
		c.readLine(t))
}

func TestEmitBeforeConnect(t *testing.T) {
	t.Parallel()
	tr := &channelTransport{}

	require.ErrorIs(t, tr.emit(t.Context(), "x"), errNotConnected)
}

func TestSDKLogsBelowWarnDropped(t *testing.T) {
	t.Parallel()
	const marker = "marker-7f3c9a"
	c := startServer(t)
	c.handshake(t)

	c.send(t, `{"jsonrpc":"2.0","id":2,"method":"logging/setLevel","params":{"level":"`+marker+`"}}`)
	c.readLine(t)

	assert.NotContains(t, c.logs.String(), marker)
}

func TestExitCode(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		err  error
		want int
	}{
		{"clean end", nil, 0},
		{"router unreachable", fmt.Errorf("router unreachable after retry: %w", errLinkClosed), 1},
		{"invalid channel id", ErrInvalidChannelID, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, ExitCode(tt.err))
		})
	}
}

func TestRunRejectsInvalidChannelID(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"", "has space", string(make([]byte, 129))} {
		err := Run(t.Context(), Config{ChannelID: id})
		require.ErrorIs(t, err, ErrInvalidChannelID)
		assert.Equal(t, 2, ExitCode(err))
	}
}

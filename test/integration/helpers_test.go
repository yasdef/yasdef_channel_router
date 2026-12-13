//go:build integration

// Package integration runs the real binary: serve, and channel under a fake
// MCP client that speaks raw JSON-RPC over the shim's stdin and stdout
// (quality.md, Integration tests).
package integration

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// waitTimeout covers the shim's 5 s retry delay (D-7) with room to spare.
	waitTimeout  = 15 * time.Second
	pollInterval = 20 * time.Millisecond
)

var (
	// binary is the router built once by TestMain.
	binary string
	// fakeClaudePath is the fake claude script, written once by TestMain.
	fakeClaudePath string
	// launchedClaudePath is the fake claude that session start launches,
	// written once by TestMain.
	launchedClaudePath string
)

func TestMain(m *testing.M) {
	os.Exit(runTests(m))
}

func runTests(m *testing.M) int {
	dir, err := os.MkdirTemp("", "ycr-bin-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "create build directory:", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()

	binary = filepath.Join(dir, "yasdef-channel-router")
	build := exec.CommandContext(context.Background(), "go", "build", "-race", "-o", binary,
		"github.com/yasdef/yasdef_channel_router/cmd/yasdef-channel-router")
	build.Stdout, build.Stderr = os.Stderr, os.Stderr
	if err := build.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "build binary:", err)
		return 1
	}

	fakeClaudePath = filepath.Join(dir, "fake-claude")
	if err := os.WriteFile(fakeClaudePath, []byte(fakeClaudeScript), 0o700); err != nil {
		fmt.Fprintln(os.Stderr, "write fake claude:", err)
		return 1
	}
	launchedClaudePath = filepath.Join(dir, "launched-claude")
	if err := os.WriteFile(launchedClaudePath, []byte(launchedClaudeScript), 0o700); err != nil {
		fmt.Fprintln(os.Stderr, "write launched claude:", err)
		return 1
	}
	return m.Run()
}

// shortSocketPath avoids t.TempDir: macOS limits socket paths to about 104
// bytes (F-2).
func shortSocketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "ycr-") //nolint:usetesting // t.TempDir paths exceed the socket path limit (F-2)
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "r.sock")
}

// syncBuffer collects a process's stderr, which exec copies in from its own
// goroutine while the test reads it.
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

// find returns the JSON log lines whose msg is msg.
func (b *syncBuffer) find(msg string) []map[string]any {
	var found []map[string]any
	for line := range strings.Lines(b.String()) {
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) == nil && rec["msg"] == msg {
			found = append(found, rec)
		}
	}
	return found
}

// process is a running instance of the binary. It is killed when the test
// ends, if it hasn't exited by then.
type process struct {
	cmd    *exec.Cmd
	stderr *syncBuffer
	exited chan struct{}
	// Set before exited is closed.
	code    int
	waitErr error
}

func start(t *testing.T, args, env []string, configure func(*exec.Cmd), onExit func()) *process {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), binary, args...)
	// HOME points at a temporary directory, so the real ~/.yasdef is never used.
	cmd.Env = append([]string{"HOME=" + t.TempDir()}, env...)
	p := &process{cmd: cmd, stderr: &syncBuffer{}, exited: make(chan struct{})}
	cmd.Stderr = p.stderr
	if configure != nil {
		configure(cmd)
	}
	require.NoError(t, cmd.Start())
	// Ends when the process exits; t.Context kills it at the latest.
	go func() {
		p.waitErr = cmd.Wait()
		p.code = cmd.ProcessState.ExitCode()
		if onExit != nil {
			onExit()
		}
		close(p.exited)
	}()
	t.Cleanup(func() {
		select {
		case <-p.exited:
		case <-time.After(waitTimeout):
			t.Errorf("%s did not exit", args[0])
		}
	})
	return p
}

func (p *process) waitExit(t *testing.T) int {
	t.Helper()
	select {
	case <-p.exited:
		var exitErr *exec.ExitError
		if !errors.As(p.waitErr, &exitErr) {
			require.NoError(t, p.waitErr)
		}
		return p.code
	case <-time.After(waitTimeout):
		require.FailNow(t, "process did not exit", "stderr:\n%s", p.stderr.String())
		return 0
	}
}

func (p *process) running() bool {
	select {
	case <-p.exited:
		return false
	default:
		return true
	}
}

func (p *process) waitLog(t *testing.T, msg string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(waitTimeout)
	for {
		if found := p.stderr.find(msg); len(found) > 0 {
			return found[0]
		}
		if time.Now().After(deadline) {
			require.FailNow(t, "log line not found", "%q; stderr:\n%s", msg, p.stderr.String())
		}
		time.Sleep(pollInterval)
	}
}

// routerProc is `serve` on a free port.
type routerProc struct {
	*process
	base   string
	client *http.Client
	claude *fakeClaude
}

func startRouter(t *testing.T, socket string) *routerProc {
	t.Helper()
	claude := newFakeClaude(t) // never the real claude
	p := start(t, []string{
		"serve", "--listen", "127.0.0.1:0", "--socket", socket, "--log-level", "debug",
		"--claude-bin", claude.bin,
	}, nil, nil, nil)
	// The OS picks the port; the router logs it (F-3).
	listen, ok := p.waitLog(t, "router started")["listen"].(string)
	require.True(t, ok, "router started has no listen attribute")
	return &routerProc{process: p, base: "http://" + listen, client: &http.Client{Timeout: waitTimeout}, claude: claude}
}

func (r *routerProc) do(t *testing.T, method, path string, body any) (int, []byte) {
	t.Helper()
	var reader io.Reader = http.NoBody
	if body != nil {
		b, err := json.Marshal(body)
		require.NoError(t, err)
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, r.base+path, reader)
	require.NoError(t, err)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := r.client.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, out
}

type channelStatus struct {
	ChannelID string `json:"channelId"`
	ShimPID   int    `json:"shimPid"`
}

// waitChannel waits until id is listed in GET /v1/channels.
func (r *routerProc) waitChannel(t *testing.T, id string) channelStatus {
	t.Helper()
	var found channelStatus
	require.Eventually(t, func() bool {
		status, body := r.do(t, http.MethodGet, "/v1/channels", nil)
		if status != http.StatusOK {
			return false
		}
		var list struct {
			Channels []channelStatus `json:"channels"`
		}
		if json.Unmarshal(body, &list) != nil {
			return false
		}
		for _, ch := range list.Channels {
			if ch.ChannelID == id {
				found = ch
				return true
			}
		}
		return false
	}, waitTimeout, pollInterval, "channel %s never registered", id)
	return found
}

func (r *routerProc) stop(t *testing.T) int {
	t.Helper()
	require.NoError(t, r.cmd.Process.Signal(os.Interrupt))
	return r.waitExit(t)
}

func errorCode(t *testing.T, body []byte) string {
	t.Helper()
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(body, &env), string(body))
	return env.Error.Code
}

var errNotJSONRPC = errors.New("not a JSON-RPC 2.0 message")

// rpcMessage is one line from the shim's stdout. err is set if the line
// isn't JSON-RPC: nothing else may ever appear there.
type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`

	raw string
	err error
}

// shimProc is `channel` driven by the fake MCP client.
type shimProc struct {
	*process
	stdin io.WriteCloser
	// messages carries every stdout line; it is closed when stdout ends.
	messages chan rpcMessage
}

// startShim runs the shim as the test's child, so every such shim reports
// the test's PID as its parent.
func startShim(t *testing.T, id, socket string) *shimProc {
	t.Helper()
	return startShimProc(t, id, socket, false)
}

// startShimUnderParent runs the shim under its own shell, a fake Claude Code
// process: the shim's parent PID is s.cmd.Process.Pid (D-14).
func startShimUnderParent(t *testing.T, id, socket string) *shimProc {
	t.Helper()
	s := startShimProc(t, id, socket, true)
	// When t.Context kills the shell, the shim lives on and holds stdout, which
	// exec.Cmd.Wait waits for. Closing stdin makes it exit.
	t.Cleanup(func() { _ = s.stdin.Close() })
	return s
}

func startShimProc(t *testing.T, id, socket string, underShell bool) *shimProc {
	t.Helper()
	pr, pw := io.Pipe()
	s := &shimProc{messages: make(chan rpcMessage, 64)}
	s.process = start(t, []string{"channel"}, []string{
		"YASDEF_CHANNEL_ID=" + id,
		"YASDEF_ROUTER_SOCKET=" + socket,
		"YASDEF_LOG_LEVEL=debug",
	}, func(cmd *exec.Cmd) {
		if underShell {
			// "; exit" keeps sh from exec'ing the shim in its place.
			cmd.Path = "/bin/sh"
			cmd.Args = []string{"sh", "-c", `"$1" channel; exit $?`, "sh", binary}
		}
		cmd.Stdout = pw
		stdin, err := cmd.StdinPipe()
		require.NoError(t, err)
		s.stdin = stdin
	}, func() { _ = pw.Close() })

	// Ends at EOF, when the shim has exited.
	go func() {
		defer close(s.messages)
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 0, 64<<10), 2<<20)
		for sc.Scan() {
			m := rpcMessage{raw: sc.Text()}
			if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
				m.err = err
			} else if m.JSONRPC != "2.0" {
				m.err = errNotJSONRPC
			}
			s.messages <- m
		}
		if err := sc.Err(); err != nil {
			s.messages <- rpcMessage{err: err}
			// Keep draining so the shim never blocks on stdout.
			_, _ = io.Copy(io.Discard, pr) //nolint:errcheck // draining only; its error changes nothing
		}
	}()
	return s
}

func (s *shimProc) send(t *testing.T, line string) {
	t.Helper()
	_, err := io.WriteString(s.stdin, line+"\n")
	require.NoError(t, err)
}

func (s *shimProc) next(t *testing.T) rpcMessage {
	t.Helper()
	select {
	case m, ok := <-s.messages:
		require.True(t, ok, "shim stdout closed; stderr:\n%s", s.stderr)
		require.NoError(t, m.err, "stdout line %q", m.raw)
		return m
	case <-time.After(waitTimeout):
		require.FailNow(t, "no message from the shim", "stderr:\n%s", s.stderr.String())
		return rpcMessage{}
	}
}

// handshake does what Claude Code does: initialize, then initialized.
func (s *shimProc) handshake(t *testing.T) {
	t.Helper()
	s.send(t, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25",`+
		`"capabilities":{},"clientInfo":{"name":"fake-client","version":"0.0.0"}}}`)
	m := s.next(t)
	require.JSONEq(t, "1", string(m.ID), m.raw)
	var result struct {
		ProtocolVersion string `json:"protocolVersion"`
		Capabilities    struct {
			Experimental map[string]json.RawMessage `json:"experimental"`
		} `json:"capabilities"`
	}
	require.NoError(t, json.Unmarshal(m.Result, &result), m.raw)
	assert.Equal(t, "2025-11-25", result.ProtocolVersion)
	assert.Contains(t, result.Capabilities.Experimental, "claude/channel")
	s.send(t, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
}

//go:build integration

package integration

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runClient runs a client command to its end and returns its exit code,
// stdout and stderr.
func runClient(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), binary, args...)
	// HOME points at a temporary directory, so the real ~/.yasdef is never used.
	cmd.Env = []string{"HOME=" + t.TempDir()}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		require.NoError(t, err)
	}
	return cmd.ProcessState.ExitCode(), stdout.String(), stderr.String()
}

// TestNotifyCommand is scenario 11 in quality.md (P-3a: AC-16, AC-20, AC-21,
// AC-27, AC-29).
func TestNotifyCommand(t *testing.T) {
	t.Parallel()

	const id = "notify_cmd"
	socket := shortSocketPath(t)
	control := filepath.Join(filepath.Dir(socket), "control.sock")
	r := startRouter(t, socket)
	info, err := os.Stat(control)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	s := startShim(t, id, socket)
	s.handshake(t)
	r.waitChannel(t, id)

	marker := "MARKER-" + rand.Text()
	code, stdout, stderr := runClient(t, "notify", "--socket", socket, id, "Reply with pong. "+marker)
	require.Equal(t, 0, code, "stderr:\n%s", stderr)
	var n struct {
		ChannelID string `json:"channelId"`
		State     string `json:"state"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &n), stdout)
	assert.Equal(t, id, n.ChannelID)
	assert.Equal(t, "written", n.State)

	hint := s.next(t)
	assert.Equal(t, channelMethod, hint.Method)
	assert.Contains(t, string(hint.Params), "select:SendMessage", "the tools hint comes first")
	m := s.next(t)
	assert.Equal(t, channelMethod, m.Method)
	assert.Contains(t, string(m.Params), marker)

	// Not the channel's first: no hint.
	code, _, stderr = runClient(t, "notify", "--socket", socket, id, "Second. "+marker)
	require.Equal(t, 0, code, "stderr:\n%s", stderr)
	assert.Contains(t, string(s.next(t).Params), "Second. "+marker)

	// Not connected: exit 1, nothing on stdout.
	code, stdout, stderr = runClient(t, "notify", "--socket", socket, "nobody", "Hello "+marker)
	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, "channel_not_found")

	assert.Equal(t, 0, r.stop(t))
	assert.NoFileExists(t, control, "a clean shutdown removes the control socket")

	// Router stopped: exit 1, nothing on stdout.
	code, stdout, stderr = runClient(t, "notify", "--socket", socket, id, "Hello "+marker)
	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, "router not reachable")

	// The router ran at debug level, the most a log could carry.
	assert.NotEmpty(t, r.stderr.find("control request"))
	assert.NotContains(t, r.stderr.String(), marker, "router logged notification content")
	assert.NotContains(t, s.stderr.String(), marker, "shim logged notification content")
	assert.NotContains(t, stderr, marker, "notify logged notification content")
}

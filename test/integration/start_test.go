//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yasdef/yasdef_channel_router/internal/client"
)

// launchedClaudeScript records, next to the link it is run through, its
// working directory, its arguments and YCR_VALUE.
const launchedClaudeScript = `#!/bin/sh
dir=${0%/*}
pwd -P > "$dir/cwd"
printf '%s\0' "$@" > "$dir/args"
printf '%s' "$YCR_VALUE" > "$dir/env"
`

// TestStartCommandQuoting is scenario 12 in quality.md (P-3a: AC-7).
func TestStartCommandQuoting(t *testing.T) {
	t.Parallel()

	socket := shortSocketPath(t)
	startRouter(t, socket)

	rec := t.TempDir()
	claude := filepath.Join(rec, "claude")
	require.NoError(t, os.Symlink(launchedClaudePath, claude))
	const odd = `it's "odd" $HOME ` + "`id`"
	cwd := filepath.Join(t.TempDir(), odd)
	require.NoError(t, os.Mkdir(cwd, 0o700))

	// Open runs the command as Terminal's login shell would, then stops Start.
	errLaunched := errors.New("launched")
	open := func(ctx context.Context, command string) error {
		cmd := exec.CommandContext(ctx, "/bin/sh", "-c", command)
		cmd.Env = []string{}
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		return errLaunched
	}
	c, err := client.New(client.Config{Socket: socket, Timeout: waitTimeout, Open: open})
	require.NoError(t, err)
	_, err = c.Start(t.Context(), client.StartOptions{
		ChannelID:    "quoting",
		Cwd:          cwd,
		ClaudeBin:    claude,
		Self:         binary,
		RouterSocket: socket,
		Model:        odd,
		Name:         odd,
		Env:          []string{"YCR_VALUE=" + odd},
		ExtraArgs:    []string{"--append-system-prompt", odd},
	})
	require.ErrorIs(t, err, errLaunched)

	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(rec, name))
		require.NoError(t, err)
		return string(b)
	}
	physical, err := filepath.EvalSymlinks(cwd)
	require.NoError(t, err)
	assert.Equal(t, physical+"\n", read("cwd"))
	assert.Equal(t, odd, read("env"))

	args := strings.Split(strings.TrimSuffix(read("args"), "\x00"), "\x00")
	require.Len(t, args, 10, "%q", args)
	assert.Equal(t, []string{
		"--dangerously-load-development-channels", "server:yasdef_channel",
		"--model", odd, "--name", odd, "--append-system-prompt", odd,
	}, args[2:])
	require.Equal(t, "--mcp-config", args[0])
	var mcp struct {
		MCPServers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	require.NoError(t, json.Unmarshal([]byte(args[1]), &mcp), args[1])
	server := mcp.MCPServers["yasdef_channel"]
	assert.Equal(t, binary, server.Command)
	assert.Equal(t, []string{"channel"}, server.Args)
	assert.Equal(t, map[string]string{"YASDEF_CHANNEL_ID": "quoting", "YASDEF_ROUTER_SOCKET": socket}, server.Env)
}

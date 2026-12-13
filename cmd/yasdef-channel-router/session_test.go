package main

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yasdef/yasdef_channel_router/internal/client"
)

func TestParseStartFlags(t *testing.T) {
	t.Parallel()

	env := envOf(map[string]string{"HOME": "/home/test"})
	self, err := os.Executable()
	require.NoError(t, err)
	wd, err := os.Getwd()
	require.NoError(t, err)

	cfg, err := parseStartFlags([]string{"--claude-bin", "/bin/sh"}, io.Discard, env)
	require.NoError(t, err)
	assert.Equal(t, client.Config{Socket: "/home/test/.yasdef/channel_router/router.sock", Timeout: 2 * time.Minute}, cfg.client)
	assert.Regexp(t, `^session_[0-9a-f]{16}$`, cfg.opts.ChannelID)
	assert.Equal(t, client.StartOptions{
		ChannelID: cfg.opts.ChannelID,
		Cwd:       wd,
		ClaudeBin: "/bin/sh",
		Self:      self,
		ExtraArgs: []string{},
	}, cfg.opts)

	dir := t.TempDir()
	cfg, err = parseStartFlags([]string{
		"--socket", "/s/r.sock", "--timeout", "1s", "--cwd", dir, "--channel-id", "reviewer",
		"--model", "opus", "--name", "rev", "--env", "A=1", "--env", "B=x=y", "--claude-bin", "sh",
		"--", "--permission-mode", "auto",
	}, io.Discard, envOf(nil))
	require.NoError(t, err)
	sh, err := exec.LookPath("sh")
	require.NoError(t, err)
	assert.Equal(t, client.Config{Socket: "/s/r.sock", Timeout: time.Second}, cfg.client)
	assert.Equal(t, client.StartOptions{
		ChannelID:    "reviewer",
		Cwd:          dir,
		ClaudeBin:    sh,
		Self:         self,
		RouterSocket: "/s/r.sock",
		Model:        "opus",
		Name:         "rev",
		Env:          []string{"A=1", "B=x=y"},
		ExtraArgs:    []string{"--permission-mode", "auto"},
	}, cfg.opts)

	// AC-4.
	file := filepath.Join(dir, "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	invalid := []struct {
		name    string
		args    []string
		wantErr error
		// The flag parser's errors don't wrap.
		wantText string
	}{
		{name: "invalid channel id", args: []string{"--channel-id", "a b"}, wantErr: errInvalidChannelID},
		{name: "missing cwd", args: []string{"--cwd", filepath.Join(dir, "missing")}, wantErr: fs.ErrNotExist},
		{name: "cwd is a file", args: []string{"--cwd", file}, wantErr: errNotDir},
		{name: "env without =", args: []string{"--env", "A"}, wantText: errNoEqual.Error()},
		{name: "env without a key", args: []string{"--env", "=1"}, wantText: errNoEqual.Error()},
		{name: "empty socket", args: []string{"--socket", ""}, wantErr: errEmpty},
		{name: "zero timeout", args: []string{"--timeout", "0s"}, wantErr: errNotPositive},
		{name: "claude bin not found", args: []string{"--claude-bin", filepath.Join(dir, "missing")}, wantErr: fs.ErrNotExist},
		{name: "extra args without --", args: []string{"--model", "opus", "prompt"}, wantErr: errUnexpectedArgs},
	}
	for _, tt := range invalid {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			args := append([]string{"--claude-bin", "/bin/sh"}, tt.args...)
			_, err := parseStartFlags(args, io.Discard, env)
			if tt.wantText != "" {
				require.ErrorContains(t, err, tt.wantText)
				return
			}
			require.ErrorIs(t, err, tt.wantErr)
		})
	}
}

func TestRunSession(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), "router.sock")
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStderr string
	}{
		{name: "no session command", args: []string{"session"}, wantCode: exitUsage, wantStderr: "usage="},
		{name: "unknown session command", args: []string{"session", "stop"}, wantCode: exitUsage, wantStderr: "usage="},
		{name: "help", args: []string{"session", "start", "-h"}, wantCode: exitOK, wantStderr: "usage: " + startUsage},
		{name: "invalid flags", args: []string{"session", "start", "--env", "A"}, wantCode: exitUsage, wantStderr: "invalid session start arguments"},
		{name: "router not running", args: []string{"session", "start", "--socket", missing, "--claude-bin", "/bin/sh"}, wantCode: exitError, wantStderr: "router not reachable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var stdout, stderr bytes.Buffer
			code := run(tt.args, &stdout, &stderr, envOf(map[string]string{"HOME": t.TempDir()}))
			assert.Equal(t, tt.wantCode, code)
			assert.Empty(t, stdout.String())
			assert.Contains(t, stderr.String(), tt.wantStderr)
		})
	}
}

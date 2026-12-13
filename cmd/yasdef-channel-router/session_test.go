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

func TestParseResumeFlags(t *testing.T) {
	t.Parallel()

	const id = "e4c130d6-0b1a-4c55-9d0e-2f6a8b7c9d10"
	self, err := os.Executable()
	require.NoError(t, err)
	dir := t.TempDir()

	cfg, err := parseResumeFlags([]string{
		id, "--socket", "/s/r.sock", "--timeout", "1s", "--cwd", dir, "--channel-id", "implementer",
		"--model", "opus", "--env", "A=1", "--claude-bin", "/bin/sh", "--", "--permission-mode", "auto",
	}, io.Discard, envOf(nil))
	require.NoError(t, err)
	assert.Equal(t, id, cfg.sessionID)
	assert.Equal(t, client.Config{Socket: "/s/r.sock", Timeout: time.Second}, cfg.client)
	assert.Equal(t, client.StartOptions{
		ChannelID:    "implementer",
		Cwd:          dir,
		ClaudeBin:    "/bin/sh",
		Self:         self,
		RouterSocket: "/s/r.sock",
		Model:        "opus",
		Env:          []string{"A=1"},
		ExtraArgs:    []string{"--permission-mode", "auto"},
	}, cfg.opts)

	// AC-12, and start's flag checks.
	invalid := []struct {
		name    string
		args    []string
		wantErr error
		// The flag parser's errors don't wrap.
		wantText string
	}{
		{name: "a name", args: []string{"implementer"}, wantErr: errNotUUID},
		{name: "uppercase uuid", args: []string{"E4C130D6-0B1A-4C55-9D0E-2F6A8B7C9D10"}, wantErr: errNotUUID},
		{name: "missing session id", args: []string{"--model", "opus"}, wantErr: errNoSessionID},
		{name: "flags first", args: []string{"--channel-id", "implementer", id}, wantErr: errNoSessionID, wantText: "before the flags"},
		{name: "name flag", args: []string{id, "--name", "x"}, wantText: "flag provided but not defined: -name"},
		{name: "invalid channel id", args: []string{id, "--channel-id", "a b"}, wantErr: errInvalidChannelID},
	}
	for _, tt := range invalid {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			args := append(tt.args, "--claude-bin", "/bin/sh")
			_, err := parseResumeFlags(args, io.Discard, envOf(map[string]string{"HOME": "/home/test"}))
			if tt.wantText != "" {
				require.ErrorContains(t, err, tt.wantText)
			}
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			}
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
		{name: "resume help", args: []string{"session", "resume", "-h"}, wantCode: exitOK, wantStderr: "usage: " + resumeUsage},
		{name: "resume a name", args: []string{"session", "resume", "implementer"}, wantCode: exitUsage, wantStderr: "invalid session resume arguments"},
		{
			name:     "resume with router not running",
			args:     []string{"session", "resume", "e4c130d6-0b1a-4c55-9d0e-2f6a8b7c9d10", "--socket", missing, "--claude-bin", "/bin/sh"},
			wantCode: exitError, wantStderr: "router not reachable",
		},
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

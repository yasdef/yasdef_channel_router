package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestRun(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
	}{
		{name: "version", args: []string{"version"}, wantCode: exitOK, wantStdout: "yasdef-channel-router dev (commit none, go"},
		{name: "missing subcommand", wantCode: exitUsage},
		{name: "unknown subcommand", args: []string{"bogus"}, wantCode: exitUsage},
		{name: "serve help", args: []string{"serve", "-h"}, wantCode: exitOK},
		{name: "serve invalid flag", args: []string{"serve", "--listen", "0.0.0.0:8790"}, wantCode: exitUsage},
		{name: "serve empty claude bin", args: []string{"serve", "--claude-bin", ""}, wantCode: exitUsage},
		{name: "channel invalid log level", args: []string{"channel"}, wantCode: exitUsage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var stdout, stderr bytes.Buffer
			env := envOf(map[string]string{"HOME": "/home/test", "YASDEF_LOG_LEVEL": "loud"})
			code := run(tt.args, &stdout, &stderr, env)
			assert.Equal(t, tt.wantCode, code)
			if tt.wantStdout == "" {
				assert.Empty(t, stdout.String())
			} else {
				assert.Contains(t, stdout.String(), tt.wantStdout)
			}
		})
	}
}

func TestChannelConfig(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		env        map[string]string
		wantID     string
		wantSocket string
		wantDebug  bool
		wantErr    error
	}{
		{name: "defaults", env: map[string]string{"HOME": "/home/test"}, wantSocket: "/home/test/.yasdef/channel_router/router.sock"},
		{
			name: "environment",
			env: map[string]string{
				"YASDEF_CHANNEL_ID": "env_id", "YASDEF_ROUTER_SOCKET": "/env.sock", "YASDEF_LOG_LEVEL": "debug",
			},
			wantID: "env_id", wantSocket: "/env.sock", wantDebug: true,
		},
		{name: "invalid log level", env: map[string]string{"YASDEF_LOG_LEVEL": "DEBUG"}, wantErr: errInvalidLogLevel},
		{name: "no home", wantErr: errNoHome},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg, err := channelConfig(io.Discard, envOf(tt.env))
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantID, cfg.ChannelID)
			assert.Equal(t, tt.wantSocket, cfg.SocketPath)
			assert.Equal(t, tt.wantDebug, cfg.Logger.Enabled(t.Context(), slog.LevelDebug))
		})
	}
}

func TestParseServeFlags(t *testing.T) {
	t.Parallel()

	env := envOf(map[string]string{"HOME": "/home/test"})
	cfg, err := parseServeFlags(nil, io.Discard, env)
	require.NoError(t, err)
	assert.Equal(t, serveConfig{
		listen:     "127.0.0.1:8790",
		socket:     "/home/test/.yasdef/channel_router/router.sock",
		claudeBin:  "claude",
		ackTimeout: 5 * time.Second,
		logLevel:   slog.LevelInfo,
		logFormat:  "json",
	}, cfg)

	cfg, err = parseServeFlags([]string{
		"--listen", "[::1]:0", "--socket", "/s.sock", "--ack-timeout", "50ms",
		"--log-level", "debug", "--log-format", "text", "--claude-bin", "/opt/claude",
	}, io.Discard, envOf(nil))
	require.NoError(t, err)
	assert.Equal(t, serveConfig{
		listen: "[::1]:0", socket: "/s.sock", claudeBin: "/opt/claude", ackTimeout: 50 * time.Millisecond,
		logLevel: slog.LevelDebug, logFormat: "text",
	}, cfg)

	invalid := []struct {
		name    string
		args    []string
		env     map[string]string
		wantErr error
	}{
		{name: "any address", args: []string{"--listen", "0.0.0.0:8790"}, wantErr: errNotLoopback},
		{name: "lan address", args: []string{"--listen", "192.168.1.2:8790"}, wantErr: errNotLoopback},
		{name: "host name", args: []string{"--listen", "localhost:8790"}, wantErr: errNotLoopback},
		{name: "no host", args: []string{"--listen", ":8790"}, wantErr: errNotLoopback},
		{name: "no port", args: []string{"--listen", "127.0.0.1:"}, wantErr: errEmpty},
		{name: "zero ack timeout", args: []string{"--ack-timeout", "0s"}, wantErr: errNotPositive},
		{name: "empty claude bin", args: []string{"--claude-bin", ""}, wantErr: errEmpty},
		{name: "log level", args: []string{"--log-level", "trace"}, wantErr: errInvalidLogLevel},
		{name: "log format", args: []string{"--log-format", "xml"}, wantErr: errInvalidLogFormat},
		{name: "extra argument", args: []string{"extra"}, wantErr: errUnexpectedArgs},
		{name: "no home", args: []string{}, env: map[string]string{}, wantErr: errNoHome},
	}
	for _, tt := range invalid {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := env
			if tt.env != nil {
				e = envOf(tt.env)
			}
			_, err := parseServeFlags(tt.args, io.Discard, e)
			require.ErrorIs(t, err, tt.wantErr)
		})
	}

	t.Run("listen without port", func(t *testing.T) {
		t.Parallel()
		_, err := parseServeFlags([]string{"--listen", "127.0.0.1"}, io.Discard, env)
		require.Error(t, err)
	})
	t.Run("unknown flag", func(t *testing.T) {
		t.Parallel()
		_, err := parseServeFlags([]string{"--bogus"}, io.Discard, env)
		require.Error(t, err)
	})
}

// shortSocketPath avoids t.TempDir: macOS limits socket paths to ~104 bytes.
func shortSocketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "ycr-") //nolint:usetesting // t.TempDir paths exceed the socket path limit (F-2)
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "r.sock")
}

func testServeConfig(t *testing.T) serveConfig {
	t.Helper()
	return serveConfig{
		listen: "127.0.0.1:0",
		socket: shortSocketPath(t),
		// Missing on purpose: serve starts without it, and no test finds the real one.
		claudeBin:  filepath.Join(t.TempDir(), "claude"),
		ackTimeout: time.Second,
	}
}

func TestServeStopsCleanly(t *testing.T) {
	t.Parallel()

	cfg := testServeConfig(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg, slog.New(slog.DiscardHandler)) }()

	control := filepath.Join(filepath.Dir(cfg.socket), "control.sock")
	require.Eventually(t, func() bool {
		_, err := os.Stat(control)
		return err == nil
	}, 5*time.Second, 10*time.Millisecond)
	info, err := os.Stat(control)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	cancel()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		require.FailNow(t, "serve did not stop")
	}
	assert.NoFileExists(t, cfg.socket)
	assert.NoFileExists(t, control)
}

func TestServeBindFailures(t *testing.T) {
	t.Parallel()

	t.Run("port taken", func(t *testing.T) {
		t.Parallel()
		var lc net.ListenConfig
		taken, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
		require.NoError(t, err)
		t.Cleanup(func() { _ = taken.Close() })

		cfg := testServeConfig(t)
		cfg.listen = taken.Addr().String()
		require.Error(t, serve(t.Context(), cfg, slog.New(slog.DiscardHandler)))
		assert.NoFileExists(t, cfg.socket, "the socket is bound after the port")
	})
	t.Run("socket path is not a socket", func(t *testing.T) {
		t.Parallel()
		cfg := testServeConfig(t)
		require.NoError(t, os.WriteFile(cfg.socket, nil, 0o600))
		require.Error(t, serve(t.Context(), cfg, slog.New(slog.DiscardHandler)))
		assert.FileExists(t, cfg.socket)
	})
}

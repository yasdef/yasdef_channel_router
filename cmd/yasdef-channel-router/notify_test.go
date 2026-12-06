package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yasdef/yasdef_channel_router/internal/client"
)

func TestParseNotifyFlags(t *testing.T) {
	t.Parallel()

	env := envOf(map[string]string{"HOME": "/home/test"})
	cfg, err := parseNotifyFlags([]string{"ch", "-starts with a dash"}, io.Discard, env)
	require.NoError(t, err)
	assert.Equal(t, notifyConfig{
		client:    client.Config{Socket: "/home/test/.yasdef/channel_router/router.sock", Timeout: 30 * time.Second},
		channelID: "ch",
		content:   "-starts with a dash",
	}, cfg)

	cfg, err = parseNotifyFlags([]string{"--socket", "/s/r.sock", "--timeout", "1s", "--", "ch", "text"}, io.Discard, envOf(nil))
	require.NoError(t, err)
	assert.Equal(t, client.Config{Socket: "/s/r.sock", Timeout: time.Second}, cfg.client)

	invalid := []struct {
		name    string
		args    []string
		env     map[string]string
		wantErr error
	}{
		{name: "no arguments", args: nil, wantErr: errNotifyArgs},
		{name: "channel only", args: []string{"ch"}, wantErr: errNotifyArgs},
		{name: "three arguments", args: []string{"ch", "a", "b"}, wantErr: errNotifyArgs},
		{name: "flag after the arguments", args: []string{"ch", "text", "--timeout", "1s"}, wantErr: errNotifyArgs},
		{name: "invalid channel id", args: []string{"a b", "text"}, wantErr: errInvalidChannelID},
		{name: "empty content", args: []string{"ch", ""}, wantErr: errEmpty},
		{name: "zero timeout", args: []string{"--timeout", "0s", "ch", "text"}, wantErr: errNotPositive},
		{name: "empty socket", args: []string{"--socket", "", "ch", "text"}, wantErr: errEmpty},
		{name: "no home", args: []string{"ch", "text"}, env: map[string]string{}, wantErr: errNoHome},
	}
	for _, tt := range invalid {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := env
			if tt.env != nil {
				e = envOf(tt.env)
			}
			_, err := parseNotifyFlags(tt.args, io.Discard, e)
			require.ErrorIs(t, err, tt.wantErr)
		})
	}

	// The flag parser's own errors.
	for _, args := range [][]string{
		{"--timeout", "5", "ch", "text"},
		{"--timeout"},
		{"--bogus", "ch", "text"},
		{"-rm the branch", "ch"},
	} {
		_, err := parseNotifyFlags(args, io.Discard, env)
		require.Error(t, err, "%q", args)
	}
}

func TestRunNotify(t *testing.T) {
	t.Parallel()

	const content = "secret-content-91ac"
	missing := filepath.Join(t.TempDir(), "router.sock")
	// mayQuote marks the flag parser's own messages, which may repeat the
	// arguments (AC-20).
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStderr string
		mayQuote   bool
	}{
		{name: "router not running", args: []string{"notify", "--socket", missing, "ch", content}, wantCode: exitError, wantStderr: "router not reachable"},
		{name: "content first, starting with a dash", args: []string{"notify", "-" + content, "ch"}, wantCode: exitUsage, wantStderr: "invalid notify arguments", mayQuote: true},
		{name: "content first", args: []string{"notify", content + " now", "ch"}, wantCode: exitUsage, wantStderr: "channel id must match"},
		{name: "timeout without a unit", args: []string{"notify", "--timeout", "5", "ch", content}, wantCode: exitUsage, wantStderr: `invalid value "5" for flag -timeout`},
		{name: "help", args: []string{"notify", "-h"}, wantCode: exitOK, wantStderr: "usage: " + notifyUsage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var stdout, stderr bytes.Buffer
			code := run(tt.args, &stdout, &stderr, envOf(map[string]string{"HOME": t.TempDir()}))
			assert.Equal(t, tt.wantCode, code)
			assert.Empty(t, stdout.String())
			assert.Contains(t, stderr.String(), tt.wantStderr)
			if !tt.mayQuote {
				assert.NotContains(t, stderr.String(), content)
			}
		})
	}
}

func TestReportClient(t *testing.T) {
	t.Parallel()

	body := json.RawMessage(`{"state":"written"}`)
	unreachable := fmt.Errorf("%w at /s/control.sock", client.ErrRouterUnreachable)
	tests := []struct {
		name       string
		body       json.RawMessage
		err        error
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{name: "success", body: body, wantCode: exitOK, wantStdout: string(body) + "\n"},
		{name: "failure with an object", body: body, err: errors.New("notification n_7 delivery failed: timeout"), wantCode: exitError, wantStdout: string(body) + "\n", wantStderr: "delivery failed"},
		{name: "failure without an object", err: errors.New("channel_not_found: channel ch is not connected"), wantCode: exitError, wantStderr: "channel_not_found"},
		{name: "router not reachable", err: unreachable, wantCode: exitError, wantStderr: "hint="},
		{name: "any other error", err: errors.New("boom"), wantCode: exitError, wantStderr: "boom"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var stdout, stderr bytes.Buffer
			code := reportClient(&stdout, clientLogger(&stderr), "notify", tt.body, tt.err)
			assert.Equal(t, tt.wantCode, code)
			assert.Equal(t, tt.wantStdout, stdout.String())
			assert.Contains(t, stderr.String(), tt.wantStderr)
		})
	}
}

func TestNotifyHelpIsNotAnError(t *testing.T) {
	t.Parallel()

	var usage bytes.Buffer
	_, err := parseNotifyFlags([]string{"-h"}, &usage, envOf(nil))
	require.ErrorIs(t, err, flag.ErrHelp)
	assert.Contains(t, usage.String(), "usage: "+notifyUsage)
	assert.Contains(t, usage.String(), "-timeout")
}

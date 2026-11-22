//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yasdef/yasdef_channel_router/internal/session"
)

const (
	// cliTimeout leaves room for macOS's slow first exec of a new file.
	cliTimeout   = 2 * time.Second
	cliWaitDelay = 200 * time.Millisecond
)

func TestCLIList(t *testing.T) {
	t.Parallel()

	f := newFakeClaude(t)
	f.set(t, "stdout", `[{"kind":"background","state":"blocked"},{"pid":42,"status":"idle"}]`)
	c, err := session.NewCLI(f.bin, cliTimeout, cliWaitDelay)
	require.NoError(t, err)

	got := c.List(t.Context())
	require.Empty(t, got.Failure)
	e, ok := got.Find(42)
	require.True(t, ok)
	assert.Equal(t, new("idle"), e.Status)
	assert.FileExists(t, filepath.Join(f.dir, "own_group"), "claude runs in its own process group")
}

// TestCLIFailures covers AC-12 to AC-14 of P-2.
func TestCLIFailures(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		bin  func(t *testing.T) string
		want session.Reason
	}{
		{"missing file", func(t *testing.T) string {
			t.Helper()
			return filepath.Join(t.TempDir(), "claude")
		}, session.ReasonCLINotFound},
		{"not on PATH", func(*testing.T) string { return "ycr-no-such-claude" }, session.ReasonCLINotFound},
		{"not executable", func(t *testing.T) string {
			t.Helper()
			path := filepath.Join(t.TempDir(), "claude")
			require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\n"), 0o600))
			return path
		}, session.ReasonCLIFailed},
		{"non-zero exit with JSON", func(t *testing.T) string {
			t.Helper()
			f := newFakeClaude(t)
			f.set(t, "stdout", `[{"pid":42}]`)
			f.set(t, "code", "3\n")
			return f.bin
		}, session.ReasonCLIFailed},
		{"broken JSON", func(t *testing.T) string {
			t.Helper()
			f := newFakeClaude(t)
			f.set(t, "stdout", `[{"pid":`)
			return f.bin
		}, session.ReasonUnparseableOutput},
		{"hang", func(t *testing.T) string {
			t.Helper()
			f := newFakeClaude(t)
			f.set(t, "hang", "")
			return f.bin
		}, session.ReasonCLITimeout},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			c, err := session.NewCLI(tt.bin(t), cliTimeout, cliWaitDelay)
			require.NoError(t, err)
			began := time.Now()
			got := c.List(t.Context())
			assert.Equal(t, tt.want, got.Failure)
			assert.Nil(t, got.Entries)
			assert.Less(t, time.Since(began), cliTimeout+3*time.Second)
		})
	}
}

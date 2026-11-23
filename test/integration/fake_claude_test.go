//go:build integration

package integration

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// fakeClaudeScript serves the files next to the link it is run through. start
// passes no PATH, so its commands are absolute or built in.
const fakeClaudeScript = `#!/bin/sh
dir=${0%/*}
[ "$*" = "agents --json" ] || exit 64
echo call >> "$dir/calls"
[ "$(/bin/ps -o pgid= -p $$ | /usr/bin/tr -d ' ')" = "$$" ] && echo yes > "$dir/own_group"
if [ -f "$dir/hang" ]; then exec /bin/sleep 10; fi
if [ -f "$dir/stderr" ]; then /bin/cat "$dir/stderr" >&2; fi
if [ -f "$dir/stdout" ]; then /bin/cat "$dir/stdout"; else echo "[]"; fi
if [ -f "$dir/code" ]; then read -r code < "$dir/code"; exit "$code"; fi
exit 0
`

// fakeClaude stands in for the claude executable of one test.
type fakeClaude struct {
	dir string
	bin string
}

// newFakeClaude links to the script TestMain wrote: writing an executable
// while parallel tests fork can fail its exec with "text file busy".
func newFakeClaude(t *testing.T) *fakeClaude {
	t.Helper()
	dir := t.TempDir()
	f := &fakeClaude{dir: dir, bin: filepath.Join(dir, "claude")}
	require.NoError(t, os.Symlink(fakeClaudePath, f.bin))
	return f
}

// calls counts the script's runs.
func (f *fakeClaude) calls(t *testing.T) int {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.dir, "calls"))
	if errors.Is(err, fs.ErrNotExist) {
		return 0
	}
	require.NoError(t, err)
	return bytes.Count(b, []byte("\n"))
}

// remove deletes one of the files the script serves.
func (f *fakeClaude) remove(t *testing.T, name string) {
	t.Helper()
	require.NoError(t, os.Remove(filepath.Join(f.dir, name)))
}

// set replaces one of the files the script serves, atomically.
func (f *fakeClaude) set(t *testing.T, name, content string) {
	t.Helper()
	tmp := filepath.Join(f.dir, name+".tmp")
	require.NoError(t, os.WriteFile(tmp, []byte(content), 0o600))
	require.NoError(t, os.Rename(tmp, filepath.Join(f.dir, name)))
}

//go:build integration

package integration

import (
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

// set replaces one of the files the script serves, atomically.
func (f *fakeClaude) set(t *testing.T, name, content string) {
	t.Helper()
	tmp := filepath.Join(f.dir, name+".tmp")
	require.NoError(t, os.WriteFile(tmp, []byte(content), 0o600))
	require.NoError(t, os.Rename(tmp, filepath.Join(f.dir, name)))
}

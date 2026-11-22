package session

import (
	"context"
	"errors"
	"io/fs"
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewCLIValidates(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name               string
		bin                string
		timeout, waitDelay time.Duration
		want               error
	}{
		{"empty bin", "", time.Second, time.Second, errEmptyBin},
		{"no timeout", "claude", 0, time.Second, errNotPositive},
		{"no wait delay", "claude", time.Second, 0, errNotPositive},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := NewCLI(tt.bin, tt.timeout, tt.waitDelay)
			require.ErrorIs(t, err, tt.want)
		})
	}
}

func TestReasonOf(t *testing.T) {
	t.Parallel()

	killed := errors.New("signal: killed")
	tests := []struct {
		name           string
		ctxErr, runErr error
		want           Reason
	}{
		{"timeout", context.DeadlineExceeded, killed, ReasonCLITimeout},
		{"not on PATH", nil, &exec.Error{Name: "claude", Err: exec.ErrNotFound}, ReasonCLINotFound},
		{"missing file", nil, &fs.PathError{Op: "fork/exec", Path: "/no/claude", Err: fs.ErrNotExist}, ReasonCLINotFound},
		{"not executable", nil, &fs.PathError{Op: "fork/exec", Path: "/claude", Err: fs.ErrPermission}, ReasonCLIFailed},
		{"non-zero exit", nil, &exec.ExitError{}, ReasonCLIFailed},
		{"cancelled", context.Canceled, killed, ReasonCLIFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, reasonOf(tt.ctxErr, tt.runErr))
		})
	}
}

func TestSnapshotOf(t *testing.T) {
	t.Parallel()

	at := time.Now()
	list := []byte(`[{"pid":1}]`)
	tests := []struct {
		name           string
		out            []byte
		ctxErr, runErr error
		want           Snapshot
	}{
		{name: "success", out: list, want: Snapshot{ObservedAt: at, Entries: []Entry{{PID: new(1)}}}},
		{
			name: "success just before the deadline", out: list, ctxErr: context.DeadlineExceeded,
			want: Snapshot{ObservedAt: at, Entries: []Entry{{PID: new(1)}}},
		},
		{name: "broken output", out: []byte("{"), want: Snapshot{ObservedAt: at, Failure: ReasonUnparseableOutput}},
		{
			name: "failed with JSON on stdout", out: list, runErr: &exec.ExitError{},
			want: Snapshot{ObservedAt: at, Failure: ReasonCLIFailed},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, snapshotOf(at, tt.out, tt.ctxErr, tt.runErr))
		})
	}
}

// A name that isn't on PATH fails the lookup, so no process starts.
func TestListNotFound(t *testing.T) {
	t.Parallel()

	c, err := NewCLI("ycr-no-such-claude", time.Second, time.Second)
	require.NoError(t, err)
	before := time.Now()
	got := c.List(t.Context())
	assert.Equal(t, ReasonCLINotFound, got.Failure)
	assert.Nil(t, got.Entries)
	assert.False(t, got.ObservedAt.Before(before))
}

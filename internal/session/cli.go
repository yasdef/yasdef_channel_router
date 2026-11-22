package session

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"syscall"
	"time"
)

var (
	errEmptyBin    = errors.New("claude executable must not be empty")
	errNotPositive = errors.New("must be positive")
)

// CLI runs `claude agents --json`.
type CLI struct {
	bin       string
	timeout   time.Duration
	waitDelay time.Duration
}

// NewCLI returns a CLI that runs bin, a path or a name on PATH. A call takes
// at most timeout plus waitDelay.
func NewCLI(bin string, timeout, waitDelay time.Duration) (*CLI, error) {
	if bin == "" {
		return nil, errEmptyBin
	}
	if timeout <= 0 {
		return nil, fmt.Errorf("timeout %s: %w", timeout, errNotPositive)
	}
	if waitDelay <= 0 {
		return nil, fmt.Errorf("wait delay %s: %w", waitDelay, errNotPositive)
	}
	return &CLI{bin: bin, timeout: timeout, waitDelay: waitDelay}, nil
}

// List makes one call. A failure is reported in the Snapshot.
func (c *CLI) List(ctx context.Context) Snapshot {
	observedAt := time.Now()
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	var stdout bytes.Buffer
	//nolint:gosec // bin is the operator's --claude-bin, run without a shell
	cmd := exec.CommandContext(ctx, c.bin, "agents", "--json")
	// Stdin and stderr stay on the null device: stderr may carry session details.
	cmd.Stdout = &stdout
	// Without it, a child that inherited stdout could hold the call forever.
	cmd.WaitDelay = c.waitDelay
	// Ctrl-C in the router's terminal must not reach claude (P-2, choice 8).
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	err := cmd.Run()
	return snapshotOf(observedAt, stdout.Bytes(), ctx.Err(), err)
}

func snapshotOf(observedAt time.Time, out []byte, ctxErr, runErr error) Snapshot {
	s := Snapshot{ObservedAt: observedAt}
	if runErr != nil {
		s.Failure = reasonOf(ctxErr, runErr)
		// -1 means killed by a signal: there's no exit status to report.
		if exitErr, ok := errors.AsType[*exec.ExitError](runErr); ok && exitErr.ExitCode() >= 0 {
			s.exitStatus = new(exitErr.ExitCode())
		}
		return s
	}
	entries, err := parse(out)
	if err != nil {
		s.Failure = ReasonUnparseableOutput
		return s
	}
	s.Entries = entries
	return s
}

func reasonOf(ctxErr, runErr error) Reason {
	switch {
	// A killed call's own error says only "signal: killed".
	case errors.Is(ctxErr, context.DeadlineExceeded):
		return ReasonCLITimeout
	case errors.Is(runErr, exec.ErrNotFound), errors.Is(runErr, fs.ErrNotExist):
		return ReasonCLINotFound
	default:
		return ReasonCLIFailed
	}
}

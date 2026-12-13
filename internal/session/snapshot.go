// Package session observes Claude Code's sessions through `claude agents
// --json` (spec/feature_design/p-2-session-state.md). It knows nothing about
// channels or HTTP.
package session

import (
	"encoding/json"
	"fmt"
	"time"
)

// Reason says why a session can't be reported.
type Reason string

// The reasons a session can't be reported (the P-2 design).
const (
	ReasonNoMatchingSession Reason = "no_matching_session"
	ReasonCLINotFound       Reason = "claude_cli_not_found"
	ReasonCLIFailed         Reason = "claude_cli_failed"
	ReasonCLITimeout        Reason = "claude_cli_timeout"
	ReasonUnparseableOutput Reason = "unparseable_output"
)

// Entry is one listed session. A nil field is one the CLI omitted.
type Entry struct {
	// PID is omitted for a background session without a process.
	PID        *int    `json:"pid"`
	SessionID  *string `json:"sessionId"`
	Name       *string `json:"name"`
	Kind       *string `json:"kind"`
	Status     *string `json:"status"`
	State      *string `json:"state"`
	WaitingFor *string `json:"waitingFor"`
	// StartedAt is in epoch milliseconds.
	StartedAt *int64 `json:"startedAt"`
	// Cwd is not part of the API: only session resume names it.
	Cwd *string `json:"cwd"`
}

// Snapshot is the result of one listing call. Readers share it and must not
// change it.
type Snapshot struct {
	// ObservedAt is when the call started. It keeps its monotonic reading.
	ObservedAt time.Time
	// Entries is nil if the call failed.
	Entries []Entry
	// Failure is empty if the call succeeded.
	Failure Reason

	exitStatus *int
}

// Find returns the entry whose PID is pid. An entry without a PID never
// matches.
func (s Snapshot) Find(pid int) (Entry, bool) {
	for _, e := range s.Entries {
		if e.PID != nil && *e.PID == pid {
			return e, true
		}
	}
	return Entry{}, false
}

// parse fails as a whole: there is no per-entry recovery (P-2, choice 1).
func parse(out []byte) ([]Entry, error) {
	var entries []Entry
	if err := json.Unmarshal(out, &entries); err != nil {
		return nil, fmt.Errorf("parse session list: %w", err)
	}
	return entries, nil
}

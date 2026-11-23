package router

import (
	"context"
	"errors"
	"reflect"
	"time"

	"github.com/yasdef/yasdef_channel_router/internal/session"
)

// errNoResponse ends a request without a response: its client left, or the
// router is stopping (P-2, choice 5).
var errNoResponse = errors.New("request ends without a response")

const (
	resolvedByPID  = "pid"
	resolvedByNone = "none"
)

type sessionJSON struct {
	PID        int     `json:"pid"`
	SessionID  *string `json:"sessionId"`
	Name       *string `json:"name"`
	Kind       *string `json:"kind"`
	Status     *string `json:"status"`
	State      *string `json:"state"`
	WaitingFor *string `json:"waitingFor"`
	StartedAt  *string `json:"startedAt"`
}

type sessionResolutionJSON struct {
	ResolvedBy string  `json:"resolvedBy"`
	ObservedAt string  `json:"observedAt"`
	Error      *string `json:"error"`
}

// observationJSON is what /status adds to a channel's status, and one event
// of /events.
type observationJSON struct {
	Session           *sessionJSON          `json:"session"`
	SessionResolution sessionResolutionJSON `json:"sessionResolution"`
}

// sameAs ignores observedAt: a newer observation alone is no change.
func (o observationJSON) sameAs(other observationJSON) bool {
	o.SessionResolution.ObservedAt = other.SessionResolution.ObservedAt
	return reflect.DeepEqual(o, other)
}

// observationOf matches by the parent PID only (D-14). A failed call never
// falls back to an earlier success.
func observationOf(s session.Snapshot, ppid int) observationJSON {
	out := observationJSON{SessionResolution: sessionResolutionJSON{
		ResolvedBy: resolvedByNone,
		ObservedAt: formatTime(s.ObservedAt),
	}}
	reason := s.Failure
	if reason == "" {
		e, ok := s.Find(ppid)
		if ok {
			out.Session = sessionJSONOf(ppid, e)
			out.SessionResolution.ResolvedBy = resolvedByPID
			return out
		}
		reason = session.ReasonNoMatchingSession
	}
	out.SessionResolution.Error = new(string(reason))
	return out
}

func sessionJSONOf(pid int, e session.Entry) *sessionJSON {
	out := &sessionJSON{
		PID:        pid,
		SessionID:  e.SessionID,
		Name:       e.Name,
		Kind:       e.Kind,
		Status:     e.Status,
		State:      e.State,
		WaitingFor: e.WaitingFor,
	}
	if e.StartedAt != nil {
		out.StartedAt = new(formatTime(time.UnixMilli(*e.StartedAt)))
	}
	return out
}

// nextObservation waits for the next snapshot on sub. A removed channel wins
// over a snapshot that arrives at the same time.
func nextObservation(ctx context.Context, ch *channel, sub <-chan session.Snapshot) (session.Snapshot, error) {
	select {
	case s, ok := <-sub:
		if ch.removed() {
			return session.Snapshot{}, channelNotFound(ch.id)
		}
		if !ok {
			return session.Snapshot{}, errNoResponse
		}
		return s, nil
	case <-ch.done:
		return session.Snapshot{}, channelNotFound(ch.id)
	case <-ctx.Done():
		return session.Snapshot{}, errNoResponse
	}
}

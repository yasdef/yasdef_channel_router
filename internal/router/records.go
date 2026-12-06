package router

import (
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"sync"
	"time"

	"github.com/yasdef/yasdef_channel_router/internal/link"
)

// Notification states and failure reasons (control-api.md).
const (
	stateSent    = "sent"
	stateWritten = "written"
	stateFailed  = "failed"

	reasonShimError   = "shim_error"
	reasonChannelLost = "channel_lost"
	reasonTimeout     = "timeout"
)

// maxRecords is how many notification records are kept (NFR-2).
const maxRecords = 1000

type record struct {
	id           string
	ch           *channel
	contentBytes int
	state        string
	reason       string // set when failed
	sentAt       time.Time
	doneAt       time.Time // when written or failed
	timer        *time.Timer
	// settled is closed when the record leaves sent.
	settled chan struct{}
}

// records holds notifications in insertion order. They outlive their
// channel, so a caller can still read failed{channel_lost} after a
// disconnect.
type records struct {
	mu         sync.Mutex
	byID       map[string]*record
	order      []string
	limit      int
	ackTimeout time.Duration
	logger     *slog.Logger
}

func newRecords(ackTimeout time.Duration, logger *slog.Logger) *records {
	return &records{
		byID:       make(map[string]*record),
		limit:      maxRecords,
		ackTimeout: ackTimeout,
		logger:     logger,
	}
}

// create adds a record in state sent. The caller writes the frame afterwards,
// so a fast ack always finds the record, and then arms its timeout.
func (rs *records) create(ch *channel, contentBytes int) *record {
	rec := &record{
		id:           newNotificationID(),
		ch:           ch,
		contentBytes: contentBytes,
		state:        stateSent,
		sentAt:       time.Now(),
		settled:      make(chan struct{}),
	}

	rs.mu.Lock()
	rs.byID[rec.id] = rec
	rs.order = append(rs.order, rec.id)
	if len(rs.order) > rs.limit {
		delete(rs.byID, rs.order[0])
		rs.order = rs.order[1:]
	}
	rs.mu.Unlock()

	ch.countSent()
	rs.logger.Info("notification sent",
		slog.String("channel_id", ch.id),
		slog.String("notification_id", rec.id),
		slog.Int("content_bytes", contentBytes))
	return rec
}

// armTimeout starts rec's ack timeout once its frame is written, so a write
// that fails or times out always ends as channel_lost.
func (rs *records) armTimeout(rec *record) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if rec.state != stateSent {
		return // a fast ack already settled it
	}
	// Set under rs.mu, which the callback takes first, so it sees the timer.
	rec.timer = time.AfterFunc(rs.ackTimeout, func() { rs.finish(rec, stateFailed, reasonTimeout) })
}

// finish moves rec from sent to a terminal state. The first terminal state
// wins: finish reports false if rec had already left sent.
func (rs *records) finish(rec *record, state, reason string) bool {
	rs.mu.Lock()
	if rec.state != stateSent {
		rs.mu.Unlock()
		return false
	}
	rec.state, rec.reason, rec.doneAt = state, reason, time.Now()
	if rec.timer != nil {
		rec.timer.Stop()
	}
	close(rec.settled)
	rs.mu.Unlock()

	rec.ch.countOutcome(state, rec.doneAt)
	if state == stateWritten {
		rs.logger.Info("notification written",
			slog.String("channel_id", rec.ch.id),
			slog.String("notification_id", rec.id))
	} else {
		rs.logger.Info("notification failed",
			slog.String("channel_id", rec.ch.id),
			slog.String("notification_id", rec.id),
			slog.String("failure_reason", reason))
	}
	return true
}

// ack applies an ack that arrived on ch's link. A shim can only settle its
// own channel's notifications.
func (rs *records) ack(ch *channel, a link.Ack) {
	rs.mu.Lock()
	rec, ok := rs.byID[a.ID]
	rs.mu.Unlock()
	if !ok || rec.ch != ch {
		rs.logger.Debug("ack for unknown notification ignored",
			slog.String("channel_id", ch.id),
			slog.String("notification_id", a.ID))
		return
	}

	state, reason := stateWritten, ""
	if a.Error != "" {
		state, reason = stateFailed, reasonShimError
	}
	if !rs.finish(rec, state, reason) {
		rs.logger.Debug("late ack ignored",
			slog.String("channel_id", ch.id),
			slog.String("notification_id", a.ID))
	}
}

// failPending fails ch's records still in sent with channel_lost.
func (rs *records) failPending(ch *channel) {
	var pending []*record
	rs.mu.Lock()
	for _, id := range rs.order {
		if rec := rs.byID[id]; rec.ch == ch && rec.state == stateSent {
			pending = append(pending, rec)
		}
	}
	rs.mu.Unlock()

	for _, rec := range pending {
		rs.finish(rec, stateFailed, reasonChannelLost)
	}
}

// get returns a copy of the record with this ID.
func (rs *records) get(id string) (record, bool) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	rec, ok := rs.byID[id]
	if !ok {
		return record{}, false
	}
	return *rec, true
}

// snapshot returns a copy of rec.
func (rs *records) snapshot(rec *record) record {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return *rec
}

func newNotificationID() string {
	b := make([]byte, 16)
	rand.Read(b) // never returns an error; it crashes the program instead
	return hex.EncodeToString(b)
}

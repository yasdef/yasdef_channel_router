package router

import (
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yasdef/yasdef_channel_router/internal/link"
)

func newTestRecords(ackTimeout time.Duration) *records {
	return newRecords(ackTimeout, slog.New(slog.DiscardHandler))
}

func TestRecordLifecycle(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		settle     func(rs *records, ch *channel, rec *record)
		wantState  string
		wantReason string
	}{
		{
			name:      "ack",
			settle:    func(rs *records, ch *channel, rec *record) { rs.ack(ch, link.Ack{ID: rec.id}) },
			wantState: stateWritten,
		},
		{
			name:       "ack with error",
			settle:     func(rs *records, ch *channel, rec *record) { rs.ack(ch, link.Ack{ID: rec.id, Error: "broken"}) },
			wantState:  stateFailed,
			wantReason: reasonShimError,
		},
		{
			name:       "link lost",
			settle:     func(rs *records, ch *channel, _ *record) { rs.failPending(ch) },
			wantState:  stateFailed,
			wantReason: reasonChannelLost,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rs := newTestRecords(testAckTimeout)
			ch := &channel{id: "a"}
			rec := rs.create(ch, 5)
			rs.armTimeout(rec)
			assert.Regexp(t, `^[0-9a-f]{32}$`, rec.id)
			assert.Equal(t, stateSent, rs.snapshot(rec).state)

			tt.settle(rs, ch, rec)

			got, ok := rs.get(rec.id)
			require.True(t, ok)
			assert.Equal(t, tt.wantState, got.state)
			assert.Equal(t, tt.wantReason, got.reason)
			assert.False(t, got.doneAt.IsZero())
			assert.False(t, got.timer.Stop(), "the timer was stopped")

			stats := ch.snapshot()
			assert.Equal(t, 1, stats.sent)
			if tt.wantState == stateWritten {
				assert.Equal(t, channelStats{sent: 1, written: 1, lastWrittenAt: got.doneAt}, stats)
			} else {
				assert.Equal(t, channelStats{sent: 1, failed: 1}, stats)
			}
		})
	}
}

func TestRecordTimeoutAndLateAck(t *testing.T) {
	t.Parallel()

	rs := newTestRecords(time.Millisecond)
	ch := &channel{id: "a"}
	rec := rs.create(ch, 5)
	rs.armTimeout(rec)
	require.Eventually(t, func() bool { return rs.snapshot(rec).state == stateFailed }, 5*time.Second, time.Millisecond)

	rs.ack(ch, link.Ack{ID: rec.id})

	got := rs.snapshot(rec)
	assert.Equal(t, stateFailed, got.state)
	assert.Equal(t, reasonTimeout, got.reason)
	assert.Equal(t, channelStats{sent: 1, failed: 1}, ch.snapshot())
}

func TestRecordNoTimeoutBeforeArmed(t *testing.T) {
	t.Parallel()

	rs := newTestRecords(time.Millisecond)
	ch := &channel{id: "a"}
	rec := rs.create(ch, 5)
	time.Sleep(10 * time.Millisecond)
	assert.Equal(t, stateSent, rs.snapshot(rec).state, "the write may still be in progress")

	rs.ack(ch, link.Ack{ID: rec.id})
	rs.armTimeout(rec)
	got := rs.snapshot(rec)
	assert.Equal(t, stateWritten, got.state)
	assert.Nil(t, got.timer, "an ack before arming leaves nothing to arm")
}

func TestRecordAckFromAnotherChannelIgnored(t *testing.T) {
	t.Parallel()

	rs := newTestRecords(testAckTimeout)
	rec := rs.create(&channel{id: "a"}, 5)
	rs.ack(&channel{id: "b"}, link.Ack{ID: rec.id})
	rs.ack(&channel{id: "b"}, link.Ack{ID: "unknown"})

	assert.Equal(t, stateSent, rs.snapshot(rec).state)
}

func TestRecordFailPendingOnlyItsChannel(t *testing.T) {
	t.Parallel()

	rs := newTestRecords(testAckTimeout)
	a, b := &channel{id: "a"}, &channel{id: "a"} // two registrations of one ID
	recA, recB := rs.create(a, 1), rs.create(b, 1)
	rs.failPending(a)

	assert.Equal(t, stateFailed, rs.snapshot(recA).state)
	assert.Equal(t, stateSent, rs.snapshot(recB).state)
}

func TestRecordCap(t *testing.T) {
	t.Parallel()

	rs := newTestRecords(testAckTimeout)
	ch := &channel{id: "a"}
	first := rs.create(ch, 1)
	second := rs.create(ch, 1)
	for range maxRecords - 1 {
		rs.create(ch, 1)
	}

	_, ok := rs.get(first.id)
	assert.False(t, ok, "the oldest record is dropped")
	_, ok = rs.get(second.id)
	assert.True(t, ok)
	assert.Len(t, rs.byID, maxRecords)
	assert.Len(t, rs.order, maxRecords)
}

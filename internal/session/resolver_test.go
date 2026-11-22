package session

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testWait = 5 * time.Second
	// longInterval is never waited out: only the first call runs.
	longInterval = time.Hour
)

// listCall is one call of the fake list, answered by the test.
type listCall struct {
	at    time.Time
	reply chan Snapshot
}

type fakeList struct {
	calls chan *listCall
}

func (f *fakeList) list(ctx context.Context) Snapshot {
	c := &listCall{at: time.Now(), reply: make(chan Snapshot, 1)}
	f.calls <- c
	select {
	case s := <-c.reply:
		s.ObservedAt = c.at
		return s
	case <-ctx.Done():
		return Snapshot{ObservedAt: c.at, Failure: ReasonCLIFailed} // as a killed CLI does
	}
}

func (f *fakeList) next(t *testing.T) *listCall {
	t.Helper()
	select {
	case c := <-f.calls:
		return c
	case <-time.After(testWait):
		require.FailNow(t, "no call started")
		return nil
	}
}

func (f *fakeList) requireNoCall(t *testing.T, within time.Duration) {
	t.Helper()
	select {
	case <-f.calls:
		require.FailNow(t, "a call started")
	case <-time.After(within):
	}
}

func listed(pids ...int) Snapshot {
	var s Snapshot
	for _, pid := range pids {
		s.Entries = append(s.Entries, Entry{PID: new(pid)})
	}
	return s
}

func receive(t *testing.T, sub <-chan Snapshot) Snapshot {
	t.Helper()
	select {
	case s, ok := <-sub:
		require.True(t, ok, "subscription closed")
		return s
	case <-time.After(testWait):
		require.FailNow(t, "no snapshot")
		return Snapshot{}
	}
}

func requireEmpty(t *testing.T, sub <-chan Snapshot) {
	t.Helper()
	select {
	case s, ok := <-sub:
		require.FailNow(t, "subscription not empty", "open=%v snapshot=%+v", ok, s)
	default:
	}
}

func requireClosed(t *testing.T, sub <-chan Snapshot) {
	t.Helper()
	select {
	case s, ok := <-sub:
		require.False(t, ok, "got %+v instead of a close", s)
	case <-time.After(testWait):
		require.FailNow(t, "subscription not closed")
	}
}

type testResolver struct {
	*Resolver
	fake *fakeList
	logs *bytes.Buffer // read only after stopRun
	// stopRun stops Run and waits for it.
	stopRun func()
}

func startResolver(t *testing.T, interval time.Duration) *testResolver {
	t.Helper()
	fake := &fakeList{calls: make(chan *listCall, 64)}
	logs := &bytes.Buffer{}
	r, err := NewResolver(fake.list, interval, slog.New(slog.NewJSONHandler(logs, nil)))
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	// Ends when stopRun cancels ctx.
	go func() {
		defer close(done)
		r.Run(ctx)
	}()
	stopRun := func() {
		cancel()
		<-done
	}
	t.Cleanup(stopRun)
	return &testResolver{Resolver: r, fake: fake, logs: logs, stopRun: stopRun}
}

func (r *testResolver) waitUnsubscribed(t *testing.T) {
	t.Helper()
	require.Eventually(t, func() bool { return !r.hasSubscribers() }, testWait, time.Millisecond)
}

func TestNewResolverValidates(t *testing.T) {
	t.Parallel()

	_, err := NewResolver(nil, time.Second, nil)
	require.ErrorIs(t, err, errNoList)
	_, err = NewResolver((&fakeList{}).list, 0, nil)
	require.ErrorIs(t, err, errNotPositive)
}

// AC-19.
func TestResolverShares(t *testing.T) {
	t.Parallel()

	r := startResolver(t, longInterval)
	registered := time.Now().Add(-time.Second)
	subs := []<-chan Snapshot{
		r.Subscribe(t.Context(), registered),
		r.Subscribe(t.Context(), registered),
		r.Subscribe(t.Context(), registered),
	}
	call := r.fake.next(t)
	call.reply <- listed(1, 2, 3)

	for i, sub := range subs {
		got := receive(t, sub)
		assert.Equal(t, call.at, got.ObservedAt)
		e, ok := got.Find(i + 1)
		require.True(t, ok)
		assert.Equal(t, new(i+1), e.PID, "each reader finds its own match")
	}
	r.fake.requireNoCall(t, 20*time.Millisecond)
}

// AC-20, the first half.
func TestResolverReuse(t *testing.T) {
	t.Parallel()

	r := startResolver(t, longInterval)
	registered := time.Now().Add(-time.Second)
	ctx, cancel := context.WithCancel(t.Context())
	sub := r.Subscribe(ctx, registered)
	r.fake.next(t).reply <- listed(1)
	first := receive(t, sub)
	cancel()

	again := receive(t, r.Subscribe(t.Context(), registered))
	assert.Equal(t, first.ObservedAt, again.ObservedAt)
	r.fake.requireNoCall(t, 20*time.Millisecond)
}

// AC-20, the second half.
func TestResolverRefresh(t *testing.T) {
	t.Parallel()

	const interval = 30 * time.Millisecond
	r := startResolver(t, interval)
	registered := time.Now().Add(-time.Second)
	ctx, cancel := context.WithCancel(t.Context())
	sub := r.Subscribe(ctx, registered)
	r.fake.next(t).reply <- listed(1)
	first := receive(t, sub)
	cancel()
	r.waitUnsubscribed(t)
	time.Sleep(time.Until(first.ObservedAt.Add(interval + time.Millisecond)))

	sub = r.Subscribe(t.Context(), registered)
	requireEmpty(t, sub)
	r.fake.next(t).reply <- listed(1)
	assert.True(t, receive(t, sub).ObservedAt.After(first.ObservedAt))
}

func TestResolverSpacing(t *testing.T) {
	t.Parallel()

	const interval = 20 * time.Millisecond
	r := startResolver(t, interval)
	sub := r.Subscribe(t.Context(), time.Time{})
	var last time.Time
	for range 4 {
		call := r.fake.next(t)
		if !last.IsZero() {
			assert.GreaterOrEqual(t, call.at.Sub(last), interval)
		}
		last = call.at
		call.reply <- listed(1)
		receive(t, sub)
	}
}

func TestResolverSlowCall(t *testing.T) {
	t.Parallel()

	const interval = 10 * time.Millisecond
	r := startResolver(t, interval)
	registered := time.Now().Add(-time.Second)
	first := r.Subscribe(t.Context(), registered)
	call := r.fake.next(t)
	time.Sleep(3 * interval)
	joined := r.Subscribe(t.Context(), registered)
	call.reply <- listed(1)

	assert.Equal(t, call.at, receive(t, first).ObservedAt)
	assert.Equal(t, call.at, receive(t, joined).ObservedAt, "a waiter takes the result whatever its age")
}

// AC-21.
func TestResolverNewChannel(t *testing.T) {
	t.Parallel()

	t.Run("completed result", func(t *testing.T) {
		t.Parallel()

		r := startResolver(t, 100*time.Millisecond)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		old := r.Subscribe(ctx, time.Time{})
		call := r.fake.next(t)
		call.reply <- listed(1)
		receive(t, old)

		registered := time.Now()
		sub := r.Subscribe(t.Context(), registered)
		requireEmpty(t, sub)
		r.fake.next(t).reply <- listed(1, 2)
		assert.True(t, receive(t, sub).ObservedAt.After(registered))
	})
	t.Run("running call", func(t *testing.T) {
		t.Parallel()

		r := startResolver(t, time.Millisecond)
		old := r.Subscribe(t.Context(), time.Time{})
		running := r.fake.next(t)
		registered := time.Now()
		sub := r.Subscribe(t.Context(), registered)
		running.reply <- listed(1)
		receive(t, old)

		next := r.fake.next(t) // the running call is published by now
		requireEmpty(t, sub)
		next.reply <- listed(1, 2)
		assert.Equal(t, next.at, receive(t, sub).ObservedAt)
	})
}

// AC-22.
func TestResolverStopsPolling(t *testing.T) {
	t.Parallel()

	t.Run("left during the spacing wait", func(t *testing.T) {
		t.Parallel()

		const interval = 100 * time.Millisecond
		r := startResolver(t, interval)
		ctx, cancel := context.WithCancel(t.Context())
		sub := r.Subscribe(ctx, time.Time{})
		r.fake.next(t).reply <- listed(1)
		receive(t, sub)
		cancel()

		requireClosed(t, sub)
		r.fake.requireNoCall(t, 2*interval)
	})
	t.Run("left during a call", func(t *testing.T) {
		t.Parallel()

		const interval = 10 * time.Millisecond
		r := startResolver(t, interval)
		ctx, cancel := context.WithCancel(t.Context())
		sub := r.Subscribe(ctx, time.Time{})
		call := r.fake.next(t)
		cancel()
		requireClosed(t, sub)
		call.reply <- listed(1) // it may finish

		r.fake.requireNoCall(t, 5*interval)
	})
}

// AC-17.
func TestResolverFailureAfterSuccess(t *testing.T) {
	t.Parallel()

	r := startResolver(t, time.Millisecond)
	sub := r.Subscribe(t.Context(), time.Time{})

	r.fake.next(t).reply <- listed(1)
	_, ok := receive(t, sub).Find(1)
	require.True(t, ok)

	r.fake.next(t).reply <- Snapshot{Failure: ReasonCLITimeout}
	failed := receive(t, sub)
	assert.Equal(t, ReasonCLITimeout, failed.Failure)
	_, ok = failed.Find(1)
	assert.False(t, ok, "the last success isn't substituted")

	r.fake.next(t).reply <- listed(1)
	restored := receive(t, sub)
	assert.Empty(t, restored.Failure)
	_, ok = restored.Find(1)
	assert.True(t, ok)
}

// AC-31.
func TestResolverShutdown(t *testing.T) {
	t.Parallel()

	t.Run("cancelled call isn't published", func(t *testing.T) {
		t.Parallel()

		r := startResolver(t, longInterval)
		sub := r.Subscribe(t.Context(), time.Time{})
		r.fake.next(t)
		r.stopRun()

		requireClosed(t, sub)
		assert.Zero(t, r.latest)
		assert.Empty(t, r.logs.String(), "shutdown isn't a failure")
		requireClosed(t, r.Subscribe(t.Context(), time.Time{}))
	})
	t.Run("released before the call returns", func(t *testing.T) {
		t.Parallel()

		started, release := make(chan struct{}), make(chan struct{})
		r, err := NewResolver(func(context.Context) Snapshot {
			close(started)
			<-release
			return Snapshot{ObservedAt: time.Now()}
		}, longInterval, nil)
		require.NoError(t, err)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		// Ends when release is closed.
		go func() {
			defer close(done)
			r.Run(ctx)
		}()
		sub := r.Subscribe(t.Context(), time.Time{})
		<-started

		cancel()
		requireClosed(t, sub)
		close(release)
		<-done
		assert.Zero(t, r.latest)
	})
}

func TestResolverSlowSubscriber(t *testing.T) {
	t.Parallel()

	r := startResolver(t, time.Millisecond)
	sub := r.Subscribe(t.Context(), time.Time{})
	var last *listCall
	for pid := range 3 {
		last = r.fake.next(t)
		last.reply <- listed(pid)
	}
	r.fake.next(t) // the third is published by now

	assert.Equal(t, last.at, receive(t, sub).ObservedAt, "the slot holds the newest")
}

func TestResolverLogsChanges(t *testing.T) {
	t.Parallel()

	r := startResolver(t, time.Millisecond)
	r.Subscribe(t.Context(), time.Time{})
	for _, s := range []Snapshot{
		{Failure: ReasonCLIFailed, exitStatus: new(3)},
		{Failure: ReasonCLIFailed, exitStatus: new(3)},
		{Failure: ReasonCLITimeout},
		listed(1),
		{Failure: ReasonCLITimeout},
	} {
		r.fake.next(t).reply <- s
	}
	r.fake.next(t) // the last one is logged by now
	r.stopRun()

	logs := r.logs.String()
	assert.Equal(t, 3, strings.Count(logs, `"msg":"session lookup failed"`), logs)
	assert.Equal(t, 1, strings.Count(logs, `"exit_status":3`), logs)
	assert.Equal(t, 2, strings.Count(logs, `"reason":"claude_cli_timeout"`), logs)
}

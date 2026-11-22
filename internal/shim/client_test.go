package shim

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yasdef/yasdef_channel_router/internal/link"
)

var errDialRefused = errors.New("connection refused")

// routerStep plays the router's end of one dialled connection. A nil step
// makes that dial fail.
type routerStep func(r *fakeRouter)

type fakeRouter struct {
	t   *testing.T
	enc *link.Encoder
	dec *link.Decoder
}

// readHello reads the shim's first frame and checks it.
func (r *fakeRouter) readHello() {
	f, err := r.dec.Decode()
	if assert.NoError(r.t, err) {
		assert.Equal(r.t, link.Hello{ChannelID: "chan_1", PID: 4242, PPID: 4200}, f)
	}
}

func (r *fakeRouter) send(f link.Frame) {
	assert.NoError(r.t, r.enc.Encode(f))
}

func (r *fakeRouter) read() link.Frame {
	f, err := r.dec.Decode()
	assert.NoError(r.t, err)
	return f
}

// waitClosed blocks until the shim closes the link.
func (r *fakeRouter) waitClosed() {
	for {
		if _, err := r.dec.Decode(); err != nil {
			return
		}
	}
}

func refuse(r *fakeRouter) {
	r.readHello()
	r.send(link.Error{Code: link.CodeChannelIDInUse, Message: "taken"})
}

func acceptThenDrop(r *fakeRouter) {
	r.readHello()
	r.send(link.OK{})
}

func notifyFirst(r *fakeRouter) {
	r.readHello()
	r.send(link.Notify{ID: "n1", Content: "x"})
	r.waitClosed()
}

// holdUntil accepts and keeps the link until the shim closes it, after
// signalling registered.
func holdUntil(registered chan<- struct{}) routerStep {
	return func(r *fakeRouter) {
		acceptThenDrop(r)
		close(registered)
		r.waitClosed()
	}
}

// scriptedDialer runs steps in order, one per dial; dials past the script
// fail. It returns the dialler and a count of dials made.
func scriptedDialer(t *testing.T, steps ...routerStep) (dial func(context.Context) (net.Conn, error), dials func() int) {
	t.Helper()
	var mu sync.Mutex
	n := 0
	var wg sync.WaitGroup
	t.Cleanup(wg.Wait)
	dial = func(context.Context) (net.Conn, error) {
		mu.Lock()
		defer mu.Unlock()
		i := n
		n++
		if i >= len(steps) || steps[i] == nil {
			return nil, errDialRefused
		}
		shimEnd, routerEnd := net.Pipe()
		// Ends with its step; closing routerEnd unblocks the shim.
		wg.Go(func() {
			defer func() { _ = routerEnd.Close() }()
			steps[i](&fakeRouter{t: t, enc: link.NewEncoder(routerEnd), dec: link.NewDecoder(routerEnd)})
		})
		return shimEnd, nil
	}
	dials = func() int {
		mu.Lock()
		defer mu.Unlock()
		return n
	}
	return dial, dials
}

func newTestClient(dial func(context.Context) (net.Conn, error), emit func(context.Context, string) error, logs *syncBuffer) *linkClient {
	if emit == nil {
		emit = func(context.Context, string) error { return nil }
	}
	return &linkClient{
		channelID:  "chan_1",
		pid:        4242,
		ppid:       4200,
		dial:       dial,
		retryDelay: time.Millisecond,
		emit:       emit,
		logger:     debugLogger(logs),
	}
}

// runUntil runs c until registered is closed, then cancels and returns
// run's result.
func runUntil(t *testing.T, c *linkClient, registered <-chan struct{}) error {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.run(ctx) }()
	select {
	case <-registered:
	case err := <-done:
		return err
	}
	cancel()
	return <-done
}

func TestRetryRule(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		steps     func(registered chan struct{}) []routerStep
		wantErr   error // nil: run ends cleanly once the last step registers
		wantDials int
	}{
		{
			name:      "unreachable twice",
			steps:     func(chan struct{}) []routerStep { return []routerStep{nil, nil} },
			wantErr:   errDialRefused,
			wantDials: 2,
		},
		{
			name:      "unreachable, then registered on retry",
			steps:     func(reg chan struct{}) []routerStep { return []routerStep{nil, holdUntil(reg)} },
			wantDials: 2,
		},
		{
			name:      "refused twice",
			steps:     func(chan struct{}) []routerStep { return []routerStep{refuse, refuse} },
			wantErr:   errRefused,
			wantDials: 2,
		},
		{
			name:      "refused, then registered on retry",
			steps:     func(reg chan struct{}) []routerStep { return []routerStep{refuse, holdUntil(reg)} },
			wantDials: 2,
		},
		{
			name:      "notify before ok counts as a failure",
			steps:     func(chan struct{}) []routerStep { return []routerStep{notifyFirst, notifyFirst} },
			wantErr:   errUnexpectedFrame,
			wantDials: 2,
		},
		{
			name:      "link lost, retry fails",
			steps:     func(chan struct{}) []routerStep { return []routerStep{acceptThenDrop, nil} },
			wantErr:   errDialRefused,
			wantDials: 2,
		},
		{
			name: "a successful retry resets the rule",
			steps: func(reg chan struct{}) []routerStep {
				return []routerStep{nil, acceptThenDrop, acceptThenDrop, holdUntil(reg)}
			},
			wantDials: 4,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			registered := make(chan struct{})
			dial, dials := scriptedDialer(t, tt.steps(registered)...)

			err := runUntil(t, newTestClient(dial, nil, &syncBuffer{}), registered)

			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				assert.Equal(t, 1, ExitCode(err))
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tt.wantDials, dials())
		})
	}
}

func TestRelay(t *testing.T) {
	t.Parallel()
	const secret = "content-marker-41d2"
	errStdout := errors.New("stdout closed")
	var mu sync.Mutex
	var emitted []string
	emit := func(_ context.Context, content string) error {
		mu.Lock()
		defer mu.Unlock()
		emitted = append(emitted, content)
		if content == "fail" {
			return errStdout
		}
		return nil
	}
	registered := make(chan struct{})
	var acks []link.Frame
	dial, _ := scriptedDialer(t, func(r *fakeRouter) {
		acceptThenDrop(r)
		for _, n := range []link.Notify{{ID: "n1", Content: secret}, {ID: "n2", Content: "fail"}, {ID: "n3", Content: "third"}} {
			r.send(n)
			acks = append(acks, r.read())
		}
		close(registered)
		r.waitClosed()
	})
	logs := &syncBuffer{}

	err := runUntil(t, newTestClient(dial, emit, logs), registered)

	require.NoError(t, err)
	assert.Equal(t, []string{secret, "fail", "third"}, emitted)
	assert.Equal(t, []link.Frame{
		link.Ack{ID: "n1"},
		link.Ack{ID: "n2", Error: errStdout.Error()},
		link.Ack{ID: "n3"},
	}, acks)
	assert.NotContains(t, logs.String(), secret)
}

func TestCancelClosesLink(t *testing.T) {
	t.Parallel()
	registered := make(chan struct{})
	closed := make(chan struct{})
	dial, _ := scriptedDialer(t, func(r *fakeRouter) {
		acceptThenDrop(r)
		close(registered)
		r.waitClosed()
		close(closed)
	})

	require.NoError(t, runUntil(t, newTestClient(dial, nil, &syncBuffer{}), registered))

	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		require.FailNow(t, "link not closed")
	}
}

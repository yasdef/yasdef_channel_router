package link

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRoundTrip(t *testing.T) {
	t.Parallel()

	// The wire forms are the ones in channel-shim.md §2.
	tests := []struct {
		name  string
		frame Frame
		wire  string
	}{
		{"hello", Hello{ChannelID: "implementer_1", PID: 51234, PPID: 51200}, `{"type":"hello","channelId":"implementer_1","pid":51234,"ppid":51200}`},
		{"ok", OK{}, `{"type":"ok"}`},
		{"error", Error{Code: CodeChannelIDInUse, Message: "taken"}, `{"type":"error","code":"channel_id_in_use","message":"taken"}`},
		{"notify", Notify{ID: "5f3a", Content: "line 1\nline 2"}, `{"type":"notify","id":"5f3a","content":"line 1\nline 2"}`},
		{"ack", Ack{ID: "5f3a"}, `{"type":"ack","id":"5f3a"}`},
		{"ack with error", Ack{ID: "5f3a", Error: "broken pipe"}, `{"type":"ack","id":"5f3a","error":"broken pipe"}`},
		// The control socket's forms are the ones in control-api.md.
		{"request", Request{Op: "notify", ChannelID: "reviewer", Content: "Review the diff."}, `{"type":"request","op":"notify","channelId":"reviewer","content":"Review the diff."}`},
		{"request without fields", Request{Op: "channels"}, `{"type":"request","op":"channels"}`},
		{"request if first", Request{Op: "notify", ChannelID: "reviewer", Content: "hint", IfFirst: true}, `{"type":"request","op":"notify","channelId":"reviewer","content":"hint","ifFirst":true}`},
		{"event", Event{Body: []byte(`{"state":"sent"}`)}, `{"type":"event","body":{"state":"sent"}}`},
		{"result", Result{Body: []byte(`{"channels":[]}`)}, `{"type":"result","body":{"channels":[]}}`},
		{"result without body", Result{Body: []byte(`null`)}, `{"type":"result","body":null}`},
		{"control error", Error{Code: "channel_not_found", Message: "gone"}, `{"type":"error","code":"channel_not_found","message":"gone"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer
			require.NoError(t, NewEncoder(&buf).Encode(tt.frame))
			assert.Equal(t, tt.wire+"\n", buf.String())

			got, err := NewDecoder(&buf).Decode()
			require.NoError(t, err)
			assert.Equal(t, tt.frame, got)
		})
	}
}

func TestDecodeSequence(t *testing.T) {
	t.Parallel()

	frames := []Frame{Notify{ID: "1", Content: "a"}, Notify{ID: "2", Content: "b"}, Ack{ID: "1"}}
	var buf bytes.Buffer
	enc := NewEncoder(&buf)
	for _, f := range frames {
		require.NoError(t, enc.Encode(f))
	}

	dec := NewDecoder(&buf)
	for _, want := range frames {
		got, err := dec.Decode()
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
	_, err := dec.Decode()
	require.ErrorIs(t, err, io.EOF)
}

func TestDecodeErrors(t *testing.T) {
	t.Parallel()

	// A notify frame of exactly n bytes.
	notifyOfSize := func(n int) string {
		frame := `{"type":"notify","id":"1","content":""}`
		return frame[:len(frame)-2] + strings.Repeat("x", n-len(frame)) + `"}`
	}

	tests := []struct {
		name  string
		input string
		want  error
	}{
		{"oversized frame", notifyOfSize(MaxFrameSize+1) + "\n", ErrFrameTooLarge},
		{"oversized frame without newline", strings.Repeat("x", MaxFrameSize+1), ErrFrameTooLarge},
		{"invalid JSON", "{\n", ErrMalformedFrame},
		{"empty line", "\n", ErrMalformedFrame},
		{"not an object", "[]\n", ErrMalformedFrame},
		{"wrong field type", `{"type":"hello","channelId":"a","pid":"1"}` + "\n", ErrMalformedFrame},
		{"trailing data", `{"type":"ok"} {}` + "\n", ErrMalformedFrame},
		{"unknown type", `{"type":"bogus"}` + "\n", ErrUnknownType},
		{"missing type", `{"id":"1"}` + "\n", ErrUnknownType},
		{"null", "null\n", ErrUnknownType},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := NewDecoder(strings.NewReader(tt.input)).Decode()
			require.ErrorIs(t, err, tt.want)
		})
	}

	t.Run("largest frame", func(t *testing.T) {
		t.Parallel()

		got, err := NewDecoder(strings.NewReader(notifyOfSize(MaxFrameSize) + "\n")).Decode()
		require.NoError(t, err)
		assert.IsType(t, Notify{}, got)
	})
}

var errWrite = errors.New("write failed")

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errWrite }

func TestEncodeWriteError(t *testing.T) {
	t.Parallel()

	err := NewEncoder(failingWriter{}).Encode(OK{})
	require.ErrorIs(t, err, errWrite)
}

func TestControlSocketPath(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "/run/ycr/control.sock", ControlSocketPath("/run/ycr/router.sock"))
}

func TestValidChannelID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		id   string
		want bool
	}{
		{"session name", "implementer_0f6c-41a2", true},
		{"one character", "a", true},
		{"128 characters", strings.Repeat("a", 128), true},
		{"empty", "", false},
		{"129 characters", strings.Repeat("a", 129), false},
		{"space", "a b", false},
		{"dot", "a.b", false},
		{"slash", "a/b", false},
		{"trailing newline", "abc\n", false},
		{"non-ASCII letter", "café", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tt.want, ValidChannelID(tt.id))
		})
	}
}

func FuzzDecodeFrame(f *testing.F) {
	// More seeds live in testdata/fuzz/FuzzDecodeFrame.
	f.Add([]byte(`{"type":"ok"}` + "\n"))

	f.Fuzz(func(t *testing.T, data []byte) {
		dec := NewDecoder(bytes.NewReader(data))
		for {
			frame, err := dec.Decode()
			if err != nil {
				return
			}

			// Encoding compacts and escapes a body, so the second encoding,
			// not the decoded frame, must match the first.
			var first bytes.Buffer
			require.NoError(t, NewEncoder(&first).Encode(frame))
			want := first.String()
			again, err := NewDecoder(&first).Decode()
			if errors.Is(err, ErrFrameTooLarge) {
				continue // re-encoding escapes characters such as '<', so it may grow
			}
			require.NoError(t, err)
			var second bytes.Buffer
			require.NoError(t, NewEncoder(&second).Encode(again))
			require.Equal(t, want, second.String())
		}
	})
}

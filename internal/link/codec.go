package link

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// MaxFrameSize is the largest frame, excluding its newline (NFR-2).
const MaxFrameSize = 1 << 20

// Protocol errors. The receiver closes the connection on any of them
// (channel-shim.md §2).
var (
	ErrFrameTooLarge  = errors.New("frame exceeds 1 MiB")
	ErrMalformedFrame = errors.New("malformed frame")
	ErrUnknownType    = errors.New("unknown frame type")
)

// Encoder writes frames, one JSON object per line. It isn't safe for
// concurrent use; the caller serializes writes to a connection.
type Encoder struct {
	w io.Writer
}

// NewEncoder returns an Encoder that writes to w.
func NewEncoder(w io.Writer) *Encoder {
	return &Encoder{w: w}
}

// Encode writes f as one line, in a single Write.
func (e *Encoder) Encode(f Frame) error {
	b, err := json.Marshal(f)
	if err != nil {
		return fmt.Errorf("encode %s frame: %w", f.frameType(), err)
	}
	if _, err := e.w.Write(append(b, '\n')); err != nil {
		return fmt.Errorf("write %s frame: %w", f.frameType(), err)
	}
	return nil
}

// Decoder reads frames written by an Encoder.
type Decoder struct {
	s *bufio.Scanner
}

// NewDecoder returns a Decoder that reads from r.
func NewDecoder(r io.Reader) *Decoder {
	s := bufio.NewScanner(r)
	// +1 leaves room for the newline.
	s.Buffer(make([]byte, 0, 4096), MaxFrameSize+1)
	return &Decoder{s: s}
}

// Decode returns the next frame. It returns io.EOF when the stream ends
// cleanly, and ErrFrameTooLarge, ErrMalformedFrame or ErrUnknownType on a
// protocol error, after which the Decoder must not be used again.
func (d *Decoder) Decode() (Frame, error) {
	if !d.s.Scan() {
		err := d.s.Err()
		switch {
		case err == nil:
			return nil, io.EOF
		case errors.Is(err, bufio.ErrTooLong):
			return nil, ErrFrameTooLarge
		default:
			return nil, fmt.Errorf("read frame: %w", err)
		}
	}
	return parse(d.s.Bytes())
}

func parse(line []byte) (Frame, error) {
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(line, &head); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMalformedFrame, err)
	}
	switch head.Type {
	case TypeHello:
		return parseAs[Hello](line)
	case TypeOK:
		return OK{}, nil
	case TypeError:
		return parseAs[Error](line)
	case TypeNotify:
		return parseAs[Notify](line)
	case TypeAck:
		return parseAs[Ack](line)
	case TypeRequest:
		return parseAs[Request](line)
	case TypeEvent:
		return parseAs[Event](line)
	case TypeResult:
		return parseAs[Result](line)
	default:
		// The value isn't quoted: it is peer input and may be large.
		return nil, ErrUnknownType
	}
}

func parseAs[F Frame](line []byte) (Frame, error) {
	var f F
	if err := json.Unmarshal(line, &f); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMalformedFrame, err)
	}
	return f, nil
}

package router

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/yasdef/yasdef_channel_router/internal/link"
)

var (
	errNotSocket        = errors.New("not a socket")
	errSocketInUse      = errors.New("socket in use, another router is running")
	errNoHello          = errors.New("first frame is not hello")
	errInvalidChannelID = errors.New("invalid channel id")
	errUnexpectedFrame  = errors.New("unexpected frame")
)

// linkConn is the router's end of one shim's link.
type linkConn struct {
	conn net.Conn
	// mu serializes frame writes, so frames never interleave and sequential
	// notifications keep their order.
	mu  sync.Mutex
	enc *link.Encoder
	// writeTimeout keeps a shim that stopped reading from blocking writers,
	// and with them the notify handlers, forever.
	writeTimeout time.Duration
}

func newLinkConn(conn net.Conn, writeTimeout time.Duration) *linkConn {
	return &linkConn{conn: conn, enc: link.NewEncoder(conn), writeTimeout: writeTimeout}
}

// send writes one frame under the write lock.
func (l *linkConn) send(f link.Frame) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.write(f)
}

// write writes one frame. The caller holds l.mu.
func (l *linkConn) write(f link.Frame) error {
	if err := l.conn.SetWriteDeadline(time.Now().Add(l.writeTimeout)); err != nil {
		return fmt.Errorf("set write deadline: %w", err)
	}
	return l.enc.Encode(f)
}

// close closes the link. The shim then sees EOF at once, so no half-open
// link keeps its ID taken (architecture.md, Disconnect).
func (l *linkConn) close() {
	_ = l.conn.Close()
}

// Listen creates the link socket at path, with mode 0600, after creating its
// directory with mode 0700 if it's missing and removing a stale socket. A
// socket that something still listens on is errSocketInUse. Closing the
// listener removes the socket file.
func Listen(ctx context.Context, path string) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create socket directory: %w", err)
	}
	if err := removeStaleSocket(ctx, path); err != nil {
		return nil, err
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "unix", path)
	if err != nil {
		return nil, fmt.Errorf("listen on socket: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("set socket mode: %w", err)
	}
	return ln, nil
}

// probeTimeout bounds the check for a router still listening on the socket.
const probeTimeout = time.Second

// removeStaleSocket refuses to remove anything but a socket, because the
// path comes from a flag, and a socket that still answers: the HTTP bind only
// catches a second router on the same port.
func removeStaleSocket(ctx context.Context, path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("check socket path: %w", err)
	}
	if info.Mode().Type() != fs.ModeSocket {
		return fmt.Errorf("%s: %w", path, errNotSocket)
	}
	d := net.Dialer{Timeout: probeTimeout}
	conn, err := d.DialContext(ctx, "unix", path)
	if err == nil {
		_ = conn.Close()
		return fmt.Errorf("%s: %w", path, errSocketInUse)
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		return fmt.Errorf("check socket: %w", err)
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("remove stale socket: %w", err)
	}
	return nil
}

// ServeLinks accepts shim connections on ln until ctx is cancelled or
// accepting fails. It then closes ln and every link, and returns once their
// goroutines have ended.
func (r *Router) ServeLinks(ctx context.Context, ln net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	context.AfterFunc(ctx, func() { _ = ln.Close() })

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("accept link: %w", err)
		}
		// Ends when the link closes; cancelling ctx closes it.
		wg.Go(func() { r.serveLink(ctx, conn) })
	}
}

func (r *Router) serveLink(ctx context.Context, conn net.Conn) {
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	l := newLinkConn(conn, r.ackTimeout)
	dec := link.NewDecoder(conn)
	ch, err := r.register(l, dec)
	if err != nil {
		l.close()
		r.logger.Info("channel rejected", slog.Any("error", err))
		return
	}
	r.logger.Info("channel registered",
		slog.String("channel_id", ch.id),
		slog.Int("shim_pid", ch.pid),
		slog.Int("shim_ppid", ch.ppid))

	err = r.readAcks(ch, dec)

	// The single cleanup path of a registered link. Closing before failing
	// the pending records means a racing POST's write fails, so its record
	// ends as channel_lost too.
	r.channels.remove(ch)
	l.close()
	r.records.failPending(ch)
	if errors.Is(err, io.EOF) {
		r.logger.Info("channel removed", slog.String("channel_id", ch.id))
	} else {
		r.logger.Info("channel removed", slog.String("channel_id", ch.id), slog.Any("error", err))
	}
}

// register reads hello and registers the channel, or sends an error frame.
// Either way the caller closes the link on error.
func (r *Router) register(l *linkConn, dec *link.Decoder) (*channel, error) {
	f, err := dec.Decode()
	if err != nil {
		return nil, fmt.Errorf("read hello: %w", err)
	}
	hello, ok := f.(link.Hello)
	if !ok {
		return nil, fmt.Errorf("%w: %T", errNoHello, f)
	}
	if !link.ValidChannelID(hello.ChannelID) {
		// The ID isn't quoted: it is peer input and may be large.
		return nil, reject(l, link.CodeInvalidChannelID,
			"channel id must match ^[A-Za-z0-9_-]{1,128}$", errInvalidChannelID)
	}

	ch := &channel{id: hello.ChannelID, pid: hello.PID, ppid: hello.PPID, connectedAt: time.Now(), link: l}
	// ok must be the first frame on the link: a notify handler that finds ch
	// waits for this lock until ok is written (architecture.md, Registration).
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := r.channels.register(ch); err != nil {
		return nil, reject(l, link.CodeChannelIDInUse,
			"channel "+ch.id+" is held by another connection", fmt.Errorf("channel %s: %w", ch.id, err))
	}
	if r.afterRegister != nil {
		r.afterRegister()
	}
	if err := l.write(link.OK{}); err != nil {
		r.channels.remove(ch)
		return nil, fmt.Errorf("register channel %s: %w", ch.id, err)
	}
	return ch, nil
}

// reject sends an error frame and returns cause, joined with any write error.
func reject(l *linkConn, code, message string, cause error) error {
	if err := l.write(link.Error{Code: code, Message: message}); err != nil {
		return errors.Join(cause, err)
	}
	return cause
}

// readAcks applies the acks arriving on ch's link until the link fails or
// closes. Any other frame is a protocol error.
func (r *Router) readAcks(ch *channel, dec *link.Decoder) error {
	for {
		f, err := dec.Decode()
		if err != nil {
			return err
		}
		ack, ok := f.(link.Ack)
		if !ok {
			return fmt.Errorf("%w: %T", errUnexpectedFrame, f)
		}
		r.records.ack(ch, ack)
	}
}

package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"strings"
	"time"
)

// readHeaderTimeout and shutdownTimeout are from operations.md and
// architecture.md (Shutdown).
const (
	readHeaderTimeout = 5 * time.Second
	shutdownTimeout   = 5 * time.Second
)

// Error codes (control-api.md, Error codes).
const (
	codeInvalidRequest       = "invalid_request"
	codeForbiddenHost        = "forbidden_host"
	codeChannelNotFound      = "channel_not_found"
	codeNotificationNotFound = "notification_not_found"
	codeContentTooLarge      = "content_too_large"
	codeUnsupportedMediaType = "unsupported_media_type"
	codeChannelLost          = "channel_lost"
	codeInternal             = "internal"
)

// statusOf is the one table from error code to HTTP status.
func statusOf(code string) int {
	switch code {
	case codeInvalidRequest:
		return http.StatusBadRequest
	case codeForbiddenHost:
		return http.StatusForbidden
	case codeChannelNotFound, codeNotificationNotFound:
		return http.StatusNotFound
	case codeContentTooLarge:
		return http.StatusRequestEntityTooLarge
	case codeUnsupportedMediaType:
		return http.StatusUnsupportedMediaType
	case codeChannelLost:
		return http.StatusBadGateway
	default:
		return http.StatusInternalServerError
	}
}

// apiError is a failure the API reports with one of the codes above. Its
// message goes to the caller only: it may quote the request body.
type apiError struct {
	code    string
	message string
}

func (e *apiError) Error() string {
	return e.code + ": " + e.message
}

func internalError() *apiError {
	return &apiError{code: codeInternal, message: "internal error"}
}

// ServeAPI serves the control API on ln until ctx is cancelled, then shuts
// down, waiting at most 5 s for requests in flight.
func (r *Router) ServeAPI(ctx context.Context, ln net.Listener) error {
	srv := &http.Server{
		Handler:           r.handler(),
		ReadHeaderTimeout: readHeaderTimeout,
		ErrorLog:          slog.NewLogLogger(r.logger.Handler(), slog.LevelWarn),
	}
	served := make(chan error, 1)
	// Ends when Shutdown closes ln, or on its own error.
	go func() { served <- srv.Serve(ln) }()

	select {
	case err := <-served:
		return fmt.Errorf("serve api: %w", err)
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shut down api: %w", err)
	}
	return nil
}

func (r *Router) handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /healthz", r.handle(r.getHealth))
	mux.Handle("GET /v1/channels", r.handle(r.getAllChannels))
	mux.Handle("GET /v1/channels/{channelId}/status", r.handle(r.requestStatusByChannelID))
	mux.Handle("GET /v1/channels/{channelId}/events", r.handle(r.subscribeToEventsByChannelID))
	mux.Handle("POST /v1/channels/{channelId}/notifications", r.handle(r.notifyChannelByChannelID))
	mux.Handle("GET /v1/channels/{channelId}/notifications/{notificationId}", r.handle(r.getNotificationByID))
	return r.logRequests(r.recoverPanics(r.checkHost(mux)))
}

// handle turns a handler's error into the error envelope.
func (r *Router) handle(h func(http.ResponseWriter, *http.Request) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		err := h(w, req)
		if err == nil {
			return
		}
		if errors.Is(err, errNoResponse) {
			panic(http.ErrAbortHandler) // recoverPanics lets it through
		}
		apiErr, ok := errors.AsType[*apiError](err)
		if !ok {
			r.logger.Error("request failed", slog.String("path", req.URL.Path), slog.Any("error", err))
			apiErr = internalError()
		}
		r.writeError(w, apiErr)
	})
}

// checkHost blocks DNS rebinding (D-2). The port must be the one the request
// arrived on, which also holds with --listen 127.0.0.1:0.
func (r *Router) checkHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if !loopbackHost(req) {
			r.writeError(w, &apiError{code: codeForbiddenHost, message: "host must be localhost or a loopback IP with the router's port"})
			return
		}
		next.ServeHTTP(w, req)
	})
}

func loopbackHost(req *http.Request) bool {
	local, ok := req.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if !ok {
		return false
	}
	_, port, err := net.SplitHostPort(local.String())
	if err != nil {
		return false
	}
	host, reqPort, err := net.SplitHostPort(req.Host)
	if err != nil || reqPort != port {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	// An IP literal can't be rebound, and --listen may be any loopback IP.
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (r *Router) recoverPanics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		defer func() {
			v := recover()
			if v == nil {
				return
			}
			if err, ok := v.(error); ok && errors.Is(err, http.ErrAbortHandler) {
				panic(v)
			}
			r.logger.Error("handler panicked",
				slog.String("path", req.URL.Path),
				slog.Any("panic", v),
				slog.String("stack", string(debug.Stack())))
			r.writeError(w, internalError())
		}()
		next.ServeHTTP(w, req)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(status int) {
	s.status = status
	s.ResponseWriter.WriteHeader(status)
}

// Unwrap lets http.ResponseController flush an event stream.
func (s *statusRecorder) Unwrap() http.ResponseWriter {
	return s.ResponseWriter
}

func (r *Router) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		start := time.Now()
		// Status 0 means no response was sent (errNoResponse).
		rec := &statusRecorder{ResponseWriter: w}
		defer func() {
			r.logger.Info("api request",
				slog.String("method", req.Method),
				slog.String("path", req.URL.Path),
				slog.Int("status", rec.status),
				slog.Duration("duration", time.Since(start)))
		}()
		next.ServeHTTP(rec, req)
	})
}

type errorJSON struct {
	Error errorBodyJSON `json:"error"`
}

type errorBodyJSON struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (r *Router) writeError(w http.ResponseWriter, e *apiError) {
	r.writeJSON(w, statusOf(e.code), errorJSON{Error: errorBodyJSON{Code: e.code, Message: e.message}})
}

func (r *Router) writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		r.logger.Debug("write response", slog.Any("error", err))
	}
}

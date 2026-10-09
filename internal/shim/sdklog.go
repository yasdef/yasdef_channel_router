package shim

import (
	"context"
	"log/slog"
)

// sdkMinLevel is the lowest level of MCP SDK log line the shim keeps. Below
// it the SDK logs routine lifecycle lines and, at info, values taken from
// incoming messages (logging/setLevel's level), and logs must never carry
// message parameters (operations.md, Data handling).
const sdkMinLevel = slog.LevelWarn

// newSDKLogger returns the logger the MCP SDK writes to: logger's handler,
// but only from sdkMinLevel up, with component=mcp_sdk so these lines can be
// told apart from the shim's own.
func newSDKLogger(logger *slog.Logger) *slog.Logger {
	h := minLevelHandler{Handler: logger.Handler(), min: sdkMinLevel}
	return slog.New(h).With(slog.String("component", "mcp_sdk"))
}

// minLevelHandler passes records at or above min to the wrapped handler and
// drops the rest.
type minLevelHandler struct {
	slog.Handler

	min slog.Level
}

// Enabled implements slog.Handler.
func (h minLevelHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return level >= h.min && h.Handler.Enabled(ctx, level)
}

// Handle implements slog.Handler. It checks the level as well, so the floor
// holds even for a caller that skips Enabled.
func (h minLevelHandler) Handle(ctx context.Context, r slog.Record) error {
	if r.Level < h.min {
		return nil
	}
	return h.Handler.Handle(ctx, r)
}

// WithAttrs implements slog.Handler.
func (h minLevelHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return minLevelHandler{Handler: h.Handler.WithAttrs(attrs), min: h.min}
}

// WithGroup implements slog.Handler.
func (h minLevelHandler) WithGroup(name string) slog.Handler {
	return minLevelHandler{Handler: h.Handler.WithGroup(name), min: h.min}
}

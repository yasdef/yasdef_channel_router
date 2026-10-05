package shim

// spike: this whole file is the M0 spike trigger and is removed in M3.

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"
)

// SpikeConfig drives the M0 spike: one channel notification a fixed delay
// after the MCP handshake, and an optional traffic log. spike: removed in M3.
type SpikeConfig struct {
	// Delay after notifications/initialized before emitting. Zero disables
	// the trigger.
	Delay time.Duration
	// Content to emit, unless ContentFile is set.
	Content string
	// ContentFile, if set, names a file whose contents are emitted instead.
	ContentFile string
	// LogPath, if set, names the file that receives the full MCP traffic.
	LogPath string
	// AllVersions lifts the D-4 restriction so the SDK may negotiate every
	// version it knows, 2026-07-28 included (experiment E-4b).
	AllVersions bool
}

func (c SpikeConfig) enabled() bool { return c.Delay > 0 }

// SpikeConfigFromEnv reads the YASDEF_SPIKE_* variables. spike: removed in M3.
func SpikeConfigFromEnv(getenv func(string) string) (SpikeConfig, error) {
	cfg := SpikeConfig{
		Content:     getenv("YASDEF_SPIKE_CONTENT"),
		ContentFile: getenv("YASDEF_SPIKE_CONTENT_FILE"),
		LogPath:     getenv("YASDEF_SPIKE_LOG"),
		AllVersions: getenv("YASDEF_SPIKE_ALL_VERSIONS") == "1",
	}
	if s := getenv("YASDEF_SPIKE_DELAY"); s != "" {
		d, err := time.ParseDuration(s)
		if err != nil {
			return SpikeConfig{}, fmt.Errorf("parse YASDEF_SPIKE_DELAY: %w", err)
		}
		cfg.Delay = d
	}
	return cfg, nil
}

// runSpikeTrigger waits for the handshake and the delay, then emits once.
// It logs only the size of the content, never the content.
func runSpikeTrigger(ctx context.Context, cfg SpikeConfig, initialized <-chan struct{}, t *channelTransport, logger *slog.Logger) {
	select {
	case <-initialized:
	case <-ctx.Done():
		return
	}

	timer := time.NewTimer(cfg.Delay)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		return
	}

	content := cfg.Content
	if cfg.ContentFile != "" {
		data, err := os.ReadFile(cfg.ContentFile)
		if err != nil {
			logger.Error("spike: read content file", slog.Any("error", err))
			return
		}
		content = string(data)
	}

	if err := t.emit(ctx, content); err != nil {
		logger.Error("spike: emit failed", slog.Int("content_bytes", len(content)), slog.Any("error", err))
		return
	}
	logger.Info("spike: emitted channel notification", slog.Int("content_bytes", len(content)))
}

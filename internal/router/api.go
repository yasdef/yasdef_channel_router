package router

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"time"

	"github.com/yasdef/yasdef_channel_router/internal/link"
)

const (
	// maxBodyBytes limits a request body, and the content of a control
	// socket request (NFR-2).
	maxBodyBytes = 64 << 10
	// timeFormat is RFC 3339 in UTC with milliseconds (control-api.md).
	timeFormat = "2006-01-02T15:04:05.000Z07:00"
)

type healthJSON struct {
	Status   string `json:"status"`
	Version  string `json:"version"`
	Channels int    `json:"channels"`
}

func (r *Router) getHealth(w http.ResponseWriter, _ *http.Request) error {
	r.writeJSON(w, http.StatusOK, healthJSON{Status: "ok", Version: r.version, Channels: r.channels.len()})
	return nil
}

type channelJSON struct {
	ChannelID   string `json:"channelId"`
	ConnectedAt string `json:"connectedAt"`
	ShimPID     int    `json:"shimPid"`
}

func channelJSONOf(ch *channel) channelJSON {
	return channelJSON{ChannelID: ch.id, ConnectedAt: formatTime(ch.connectedAt), ShimPID: ch.pid}
}

type channelsJSON struct {
	Channels []channelJSON `json:"channels"`
}

func (r *Router) getAllChannels(w http.ResponseWriter, _ *http.Request) error {
	r.writeJSON(w, http.StatusOK, r.channelList())
	return nil
}

func (r *Router) channelList() channelsJSON {
	chs := r.channels.list()
	out := channelsJSON{Channels: make([]channelJSON, 0, len(chs))}
	for _, ch := range chs {
		out.Channels = append(out.Channels, channelJSONOf(ch))
	}
	return out
}

type countersJSON struct {
	Sent          int     `json:"sent"`
	Written       int     `json:"written"`
	Failed        int     `json:"failed"`
	LastWrittenAt *string `json:"lastWrittenAt"`
}

// channelStatusJSON alone carries the session: GET /v1/channels never waits
// for the CLI.
type channelStatusJSON struct {
	channelJSON
	Notifications countersJSON `json:"notifications"`
	observationJSON
}

func (r *Router) requestStatusByChannelID(w http.ResponseWriter, req *http.Request) error {
	ch, err := r.lookupChannel(req)
	if err != nil {
		return err
	}
	out, err := r.channelStatus(req.Context(), ch)
	if err != nil {
		return err
	}
	r.writeJSON(w, http.StatusOK, out)
	return nil
}

// channelStatus waits for a snapshot taken after the channel registered, so
// a new channel never gets an older answer (P-2).
func (r *Router) channelStatus(ctx context.Context, ch *channel) (channelStatusJSON, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s, err := nextObservation(ctx, ch, r.sessions.Subscribe(ctx, ch.connectedAt))
	if err != nil {
		return channelStatusJSON{}, err
	}
	stats := ch.snapshot() // after the wait, so the counters are current
	out := channelStatusJSON{
		channelJSON: channelJSONOf(ch),
		Notifications: countersJSON{
			Sent:    stats.sent,
			Written: stats.written,
			Failed:  stats.failed,
		},
		observationJSON: observationOf(s, ch.ppid),
	}
	if !stats.lastWrittenAt.IsZero() {
		out.Notifications.LastWrittenAt = new(formatTime(stats.lastWrittenAt))
	}
	return out, nil
}

type notifyRequest struct {
	Content string `json:"content"`
}

type notificationJSON struct {
	NotificationID string  `json:"notificationId"`
	ChannelID      string  `json:"channelId"`
	State          string  `json:"state"`
	SentAt         string  `json:"sentAt"`
	WrittenAt      *string `json:"writtenAt"`
	FailedAt       *string `json:"failedAt"`
	FailureReason  *string `json:"failureReason"`
	ContentBytes   int     `json:"contentBytes"`
}

func notificationJSONOf(rec record) notificationJSON {
	out := notificationJSON{
		NotificationID: rec.id,
		ChannelID:      rec.ch.id,
		State:          rec.state,
		SentAt:         formatTime(rec.sentAt),
		ContentBytes:   rec.contentBytes,
	}
	switch rec.state {
	case stateWritten:
		out.WrittenAt = new(formatTime(rec.doneAt))
	case stateFailed:
		out.FailedAt = new(formatTime(rec.doneAt))
		out.FailureReason = new(rec.reason)
	}
	return out
}

func (r *Router) notifyChannelByChannelID(w http.ResponseWriter, req *http.Request) error {
	content, err := readNotifyRequest(w, req)
	if err != nil {
		return err
	}
	ch, err := r.lookupChannel(req)
	if err != nil {
		return err
	}
	rec, err := r.sendNotification(ch, content)
	if err != nil {
		return err
	}
	r.writeJSON(w, http.StatusAccepted, notificationJSONOf(r.records.snapshot(rec)))
	return nil
}

// sendNotification creates the record before writing the frame, so a fast
// ack always finds it (architecture.md, Notify).
func (r *Router) sendNotification(ch *channel, content string) (*record, error) {
	rec := r.records.create(ch, len(content))
	if err := ch.link.send(link.Notify{ID: rec.id, Content: content}); err != nil {
		r.records.finish(rec, stateFailed, reasonChannelLost)
		// Its reader then sees the link closed and removes the channel.
		ch.link.close()
		r.logger.Warn("link write failed", slog.String("channel_id", ch.id), slog.Any("error", err))
		return nil, &apiError{code: codeChannelLost, message: "writing to channel " + ch.id + " failed; the channel was removed"}
	}
	r.records.armTimeout(rec)
	return rec, nil
}

func readNotifyRequest(w http.ResponseWriter, req *http.Request) (string, error) {
	if !isJSON(req.Header.Get("Content-Type")) {
		return "", &apiError{code: codeUnsupportedMediaType, message: "content type must be application/json"}
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, maxBodyBytes))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return "", &apiError{code: codeContentTooLarge, message: "request body is over 64 KiB"}
	}
	if err != nil {
		return "", &apiError{code: codeInvalidRequest, message: "read request body: " + err.Error()}
	}

	var nr notifyRequest
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&nr); err != nil {
		return "", &apiError{code: codeInvalidRequest, message: err.Error()}
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return "", &apiError{code: codeInvalidRequest, message: "request body has data after the JSON object"}
	}
	if nr.Content == "" {
		return "", &apiError{code: codeInvalidRequest, message: "content is required"}
	}
	return nr.Content, nil
}

func isJSON(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	return err == nil && mediaType == "application/json"
}

func (r *Router) getNotificationByID(w http.ResponseWriter, req *http.Request) error {
	channelID, id := req.PathValue("channelId"), req.PathValue("notificationId")
	rec, ok := r.records.get(id)
	if !ok || rec.ch.id != channelID {
		return &apiError{code: codeNotificationNotFound, message: "notification " + id + " not found for channel " + channelID}
	}
	r.writeJSON(w, http.StatusOK, notificationJSONOf(rec))
	return nil
}

func (r *Router) lookupChannel(req *http.Request) (*channel, error) {
	return r.channelByID(req.PathValue("channelId"))
}

func (r *Router) channelByID(id string) (*channel, error) {
	ch, ok := r.channels.get(id)
	if !ok {
		return nil, channelNotFound(id)
	}
	return ch, nil
}

func channelNotFound(id string) *apiError {
	return &apiError{code: codeChannelNotFound, message: "channel " + id + " is not connected"}
}

func formatTime(t time.Time) string {
	return t.UTC().Format(timeFormat)
}

package router

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
)

// subscribeToEventsByChannelID streams the channel's observation: the current
// one, then each change (P-2). It holds the channel it looked up, so a later
// registration of the same ID never appears on this stream.
func (r *Router) subscribeToEventsByChannelID(w http.ResponseWriter, req *http.Request) error {
	ch, err := r.lookupChannel(req)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()
	sub := r.sessions.Subscribe(ctx, ch.connectedAt)
	s, err := nextObservation(ctx, ch, sub)
	if err != nil {
		return err // nothing is sent yet, so it is an ordinary error
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	last := observationOf(s, ch.ppid)
	if !r.writeEvent(w, rc, last) {
		return nil
	}
	for {
		s, err := nextObservation(ctx, ch, sub)
		if err != nil {
			// The stream ends silently (P-2, choice 3): a JSON error can't
			// follow its headers.
			return nil
		}
		obs := observationOf(s, ch.ppid)
		if obs.sameAs(last) {
			continue
		}
		if !r.writeEvent(w, rc, obs) {
			return nil
		}
		last = obs
	}
}

// writeEvent reports false if the client can't be written to.
func (r *Router) writeEvent(w http.ResponseWriter, rc *http.ResponseController, o observationJSON) bool {
	b, err := json.Marshal(o)
	if err == nil {
		_, err = fmt.Fprintf(w, "data: %s\n\n", b)
	}
	if err == nil {
		err = rc.Flush()
	}
	if err != nil {
		r.logger.Debug("write event", slog.Any("error", err))
		return false
	}
	return true
}

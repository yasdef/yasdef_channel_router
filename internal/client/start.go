package client

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/yasdef/yasdef_channel_router/internal/link"
	"github.com/yasdef/yasdef_channel_router/internal/session"
)

// StartOptions describes the session Start launches. Paths are absolute.
type StartOptions struct {
	ChannelID string
	Cwd       string
	ClaudeBin string
	// Self is this binary, which the session starts as its shim.
	Self string
	// RouterSocket goes to the shim as YASDEF_ROUTER_SOCKET; empty keeps the
	// shim's default.
	RouterSocket string
	// Model and Name are passed to claude when set.
	Model string
	Name  string
	// Env holds K=V pairs for this session only.
	Env []string
	// ExtraArgs are passed to claude unchanged, last.
	ExtraArgs []string
}

// channelList holds the channel list fields Start reads.
type channelList struct {
	Channels []channelEntry `json:"channels"`
}

type channelEntry struct {
	ChannelID string `json:"channelId"`
}

// channelStatus holds the status fields Resume reads.
type channelStatus struct {
	Session *struct {
		SessionID *string `json:"sessionId"`
	} `json:"session"`
	SessionResolution struct {
		Error *string `json:"error"`
	} `json:"sessionResolution"`
}

// Start launches a visible session with a channel and waits for the channel
// to register. It returns the channel's status, unchanged. The Terminal
// window and the session stay open whatever the outcome.
func (c *Client) Start(ctx context.Context, o StartOptions) (json.RawMessage, error) {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()

	if err := c.checkFree(ctx, o.ChannelID); err != nil {
		return nil, err
	}
	if err := c.open(ctx, terminalCommand(o, "")); err != nil {
		return nil, err
	}
	if err := c.waitChannel(ctx, o.ChannelID); err != nil {
		return nil, err
	}
	return c.call(ctx, link.Request{Op: "status", ChannelID: o.ChannelID}, nil)
}

// Resume continues the conversation sessionID in a visible session with a
// channel, as Start launches one, and checks that the channel's session is
// sessionID. It returns the last status read, also with a copy or an
// unverified resume. It refuses while the conversation is open anywhere.
func (c *Client) Resume(ctx context.Context, sessionID string, o StartOptions) (json.RawMessage, error) {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()

	if err := c.checkFree(ctx, o.ChannelID); err != nil {
		return nil, err
	}
	snap := c.list(ctx)
	if snap.Failure != "" {
		// Launching anyway could put two processes on one conversation (C-3).
		return nil, fmt.Errorf("%w: %s", errLookupFailed, snap.Failure)
	}
	if e, ok := openEntry(snap, sessionID); ok {
		return nil, openError(sessionID, e)
	}
	if err := c.open(ctx, terminalCommand(o, sessionID)); err != nil {
		return nil, err
	}
	if err := c.waitChannel(ctx, o.ChannelID); err != nil {
		return nil, err
	}
	return c.verify(ctx, sessionID, o.ChannelID)
}

// checkFree checks that the router is reachable and channelID is free.
func (c *Client) checkFree(ctx context.Context, channelID string) error {
	body, err := c.call(ctx, link.Request{Op: "channels"}, nil)
	if err != nil {
		return err
	}
	var list channelList
	if err := json.Unmarshal(body, &list); err != nil {
		return fmt.Errorf("decode channel list: %w", err)
	}
	if slices.Contains(list.Channels, channelEntry{ChannelID: channelID}) {
		return fmt.Errorf("channel %s %w", channelID, errChannelInUse)
	}
	return nil
}

// waitChannel waits for channelID to register.
func (c *Client) waitChannel(ctx context.Context, channelID string) error {
	if _, err := c.call(ctx, link.Request{Op: "wait_channel", ChannelID: channelID}, nil); err != nil {
		// Not err: a deadline during the dial would read as an unreachable router.
		if ctx.Err() != nil {
			return fmt.Errorf("channel %s %w: %w; for possible reasons see Troubleshooting in spec/operations.md",
				channelID, errNotRegistered, context.Cause(ctx))
		}
		return err
	}
	return nil
}

// verify reads the status until the channel's session ID is known: right
// after registering, the session lookup may not list the process yet.
func (c *Client) verify(ctx context.Context, sessionID, channelID string) (json.RawMessage, error) {
	var last json.RawMessage
	reason := "no status read"
	for {
		body, err := c.call(ctx, link.Request{Op: "status", ChannelID: channelID}, nil)
		if err != nil {
			// As in waitChannel.
			if ctx.Err() != nil {
				return last, fmt.Errorf("%w: %s: %w", errUnverified, reason, context.Cause(ctx))
			}
			return last, err
		}
		last = body
		var st channelStatus
		if err := json.Unmarshal(body, &st); err != nil {
			return last, fmt.Errorf("decode channel status: %w", err)
		}
		if st.Session != nil && st.Session.SessionID != nil {
			if got := *st.Session.SessionID; got != sessionID {
				return last, fmt.Errorf("%w: continued in session %s, not %s", errCopied, got, sessionID)
			}
			return last, nil
		}
		if st.SessionResolution.Error != nil {
			reason = *st.SessionResolution.Error
		}
		select {
		case <-time.After(c.every):
		case <-ctx.Done():
			return last, fmt.Errorf("%w: %s: %w", errUnverified, reason, context.Cause(ctx))
		}
	}
}

// openEntry finds sessionID's entry with a process. One without a pid is a
// background session whose process ended.
func openEntry(s session.Snapshot, sessionID string) (session.Entry, bool) {
	for _, e := range s.Entries {
		if e.PID != nil && e.SessionID != nil && *e.SessionID == sessionID {
			return e, true
		}
	}
	return session.Entry{}, false
}

func openError(sessionID string, e session.Entry) error {
	hint := "close it with /exit in its window"
	if text(e.Kind) == "background" {
		hint = "stop it with claude stop and its ID from claude agents"
	}
	return fmt.Errorf("session %s %w: kind=%s pid=%d name=%s cwd=%s; %s",
		sessionID, errSessionOpen, text(e.Kind), *e.PID, text(e.Name), text(e.Cwd), hint)
}

// text is s, or empty when Claude Code omitted it.
func text(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

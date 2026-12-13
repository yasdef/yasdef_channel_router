package client

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/yasdef/yasdef_channel_router/internal/link"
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

// Start launches a visible session with a channel and waits for the channel
// to register. It returns the channel's status, unchanged. The Terminal
// window and the session stay open whatever the outcome.
func (c *Client) Start(ctx context.Context, o StartOptions) (json.RawMessage, error) {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()

	body, err := c.call(ctx, link.Request{Op: "channels"}, nil)
	if err != nil {
		return nil, err
	}
	var list channelList
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("decode channel list: %w", err)
	}
	if slices.Contains(list.Channels, channelEntry{ChannelID: o.ChannelID}) {
		return nil, fmt.Errorf("channel %s %w", o.ChannelID, errChannelInUse)
	}

	if err := c.open(ctx, terminalCommand(o)); err != nil {
		return nil, err
	}

	if _, err := c.call(ctx, link.Request{Op: "wait_channel", ChannelID: o.ChannelID}, nil); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("channel %s %w: confirm the development-channels warning in its window; "+
				"check that the shim can reach the router (--socket); extra claude args such as -p or --bg keep the channel from registering: %w",
				o.ChannelID, errNotRegistered, err)
		}
		return nil, err
	}
	return c.call(ctx, link.Request{Op: "status", ChannelID: o.ChannelID}, nil)
}

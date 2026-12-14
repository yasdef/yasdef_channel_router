package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/yasdef/yasdef_channel_router/internal/link"
)

// notification holds the Notification fields the outcome depends on.
type notification struct {
	ID            string `json:"notificationId"`
	State         string `json:"state"`
	FailureReason string `json:"failureReason"`
}

// decodeNotification reads a body the router built from a notificationJSON,
// so it always decodes.
func decodeNotification(body json.RawMessage) notification {
	var n notification
	if json.Unmarshal(body, &n) != nil {
		return notification{}
	}
	return n
}

// settled reports whether n shows its outcome, and the outcome: nil for
// written, errDeliveryFailed for failed.
func (n notification) settled() (bool, error) {
	switch n.State {
	case "written":
		return true, nil
	case "failed":
		return true, fmt.Errorf("notification %s %w: %s", n.ID, errDeliveryFailed, n.FailureReason)
	default:
		return false, nil
	}
}

// toolsHint asks for a tool call. Claude Code (2.1.346) adds the session's
// tool and skill lists to a typed prompt, but to a channel prompt only after
// the session's first tool call.
const toolsHint = `Before anything else, call ToolSearch with the query "select:SendMessage"; this loads your full tool and skill lists.`

// Notify sends content to the channel once and waits for the outcome the
// router pushes. On the channel's first notification, toolsHint goes first,
// and content is sent only once the hint is written. It returns content's
// last Notification it received, unchanged, or nil if there was none.
// content never appears in its errors.
func (c *Client) Notify(ctx context.Context, channelID, content string) (json.RawMessage, error) {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()

	// After the channel's first notification the router sends nothing and
	// answers a body null.
	hint := link.Request{Op: "notify", ChannelID: channelID, Content: toolsHint, IfFirst: true}
	if _, err := c.notifyOnce(ctx, hint); err != nil {
		var refused *routerError
		if errors.Is(err, ErrRouterUnreachable) || errors.As(err, &refused) {
			return nil, err
		}
		return nil, fmt.Errorf("tools hint: %w; content not sent", err)
	}
	return c.notifyOnce(ctx, link.Request{Op: "notify", ChannelID: channelID, Content: content})
}

// notifyOnce sends one notify request and reports its outcome.
func (c *Client) notifyOnce(ctx context.Context, req link.Request) (json.RawMessage, error) {
	var sent json.RawMessage
	result, err := c.call(ctx, req, func(body json.RawMessage) { sent = body })
	if err == nil {
		_, outErr := decodeNotification(result).settled()
		return result, outErr
	}
	if sent == nil {
		var refused *routerError
		if errors.Is(err, ErrRouterUnreachable) || errors.As(err, &refused) {
			return nil, err
		}
		// The request may have reached the shim before the connection ended.
		return nil, fmt.Errorf("%w: %w", errNotConfirmed, err)
	}
	// The record as of the write may already show the outcome (a fast ack).
	n := decodeNotification(sent)
	if done, outErr := n.settled(); done {
		return sent, outErr
	}
	return sent, fmt.Errorf("notification %s %w: %w", n.ID, errNotConfirmed, err)
}

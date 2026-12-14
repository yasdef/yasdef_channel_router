// Package link implements the shim ↔ router protocol (channel-shim.md §2)
// and the frames of the router's control socket (control-api.md):
// newline-delimited JSON frames over a Unix socket, distinguished by a
// "type" field.
package link

import (
	"encoding/json"
	"path/filepath"
	"regexp"
)

// Values of a frame's "type" field.
const (
	TypeHello  = "hello"
	TypeOK     = "ok"
	TypeError  = "error"
	TypeNotify = "notify"
	TypeAck    = "ack"

	// Control socket frames (control-api.md, Control socket). Error is shared.
	TypeRequest = "request"
	TypeEvent   = "event"
	TypeResult  = "result"
)

// Codes carried by an Error frame.
const (
	CodeChannelIDInUse   = "channel_id_in_use"
	CodeInvalidChannelID = "invalid_channel_id"
)

// Frame is one of Hello, OK, Error, Notify or Ack on the link, or Request,
// Event, Result or Error on the control socket.
type Frame interface {
	frameType() string
}

// Hello is the shim's first frame on a connection.
type Hello struct {
	ChannelID string `json:"channelId"`
	PID       int    `json:"pid"`
	// PPID is the process that started the shim: Claude Code (D-14).
	PPID int `json:"ppid"`
}

// OK tells the shim its channel is registered.
type OK struct{}

// Error tells the shim its registration was refused. The router closes the
// connection after sending it.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Notify carries one notification to the shim.
type Notify struct {
	ID      string `json:"id"`
	Content string `json:"content"`
}

// Ack reports the outcome of a Notify. A non-empty Error means the shim
// failed to write the MCP notification.
type Ack struct {
	ID    string `json:"id"`
	Error string `json:"error,omitempty"`
}

// Request is a client's only frame on a control connection.
type Request struct {
	Op        string `json:"op"`
	ChannelID string `json:"channelId,omitempty"`
	Content   string `json:"content,omitempty"`
	// IfFirst makes notify send only if the channel has had no notification.
	IfFirst bool `json:"ifFirst,omitempty"`
}

// Event carries an intermediate API object of a control request.
type Event struct {
	Body json.RawMessage `json:"body"`
}

// Result carries the final API object of a control request. The router
// closes the connection after sending it.
type Result struct {
	Body json.RawMessage `json:"body"`
}

func (Hello) frameType() string   { return TypeHello }
func (OK) frameType() string      { return TypeOK }
func (Error) frameType() string   { return TypeError }
func (Notify) frameType() string  { return TypeNotify }
func (Ack) frameType() string     { return TypeAck }
func (Request) frameType() string { return TypeRequest }
func (Event) frameType() string   { return TypeEvent }
func (Result) frameType() string  { return TypeResult }

// MarshalJSON adds the "type" field.
func (f Hello) MarshalJSON() ([]byte, error) {
	type plain Hello // has no MarshalJSON, so this doesn't recurse
	return json.Marshal(struct {
		Type string `json:"type"`
		plain
	}{TypeHello, plain(f)})
}

// MarshalJSON adds the "type" field.
func (OK) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Type string `json:"type"`
	}{TypeOK})
}

// MarshalJSON adds the "type" field.
func (f Error) MarshalJSON() ([]byte, error) {
	type plain Error
	return json.Marshal(struct {
		Type string `json:"type"`
		plain
	}{TypeError, plain(f)})
}

// MarshalJSON adds the "type" field.
func (f Notify) MarshalJSON() ([]byte, error) {
	type plain Notify
	return json.Marshal(struct {
		Type string `json:"type"`
		plain
	}{TypeNotify, plain(f)})
}

// MarshalJSON adds the "type" field.
func (f Ack) MarshalJSON() ([]byte, error) {
	type plain Ack
	return json.Marshal(struct {
		Type string `json:"type"`
		plain
	}{TypeAck, plain(f)})
}

// MarshalJSON adds the "type" field.
func (f Request) MarshalJSON() ([]byte, error) {
	type plain Request
	return json.Marshal(struct {
		Type string `json:"type"`
		plain
	}{TypeRequest, plain(f)})
}

// MarshalJSON adds the "type" field.
func (f Event) MarshalJSON() ([]byte, error) {
	type plain Event
	return json.Marshal(struct {
		Type string `json:"type"`
		plain
	}{TypeEvent, plain(f)})
}

// MarshalJSON adds the "type" field.
func (f Result) MarshalJSON() ([]byte, error) {
	type plain Result
	return json.Marshal(struct {
		Type string `json:"type"`
		plain
	}{TypeResult, plain(f)})
}

// ControlSocketPath is the control socket next to the link socket, so one
// --socket flag picks the router (D-15).
func ControlSocketPath(linkSocket string) string {
	return filepath.Join(filepath.Dir(linkSocket), "control.sock")
}

var channelIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// ValidChannelID reports whether id is a valid channel ID. The router and the
// shim both check it, so the rule lives here.
func ValidChannelID(id string) bool {
	return channelIDPattern.MatchString(id)
}

package client

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestQuote(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in, want string
	}{
		{in: "", want: `''`},
		{in: "plain", want: `'plain'`},
		{in: "a b", want: `'a b'`},
		{in: `it's`, want: `'it'\''s'`},
		{in: `"$HOME" $(id) ` + "`id`", want: `'"$HOME" $(id) ` + "`id`'"},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, quote(tt.in))
		})
	}
}

func TestTerminalCommandEnvAndSocket(t *testing.T) {
	t.Parallel()

	got := terminalCommand(StartOptions{
		ChannelID:    "ch",
		Cwd:          "/w",
		ClaudeBin:    "/bin/claude",
		Self:         "/bin/ycr",
		RouterSocket: "/s/r.sock",
		Env:          []string{"A=1", "B=it's"},
	}, "")
	assert.Equal(t, `cd -- '/w' && exec /usr/bin/env 'A=1' 'B=it'\''s' '/bin/claude'`+
		` --mcp-config '{"mcpServers":{"yasdef_channel":{"command":"/bin/ycr","args":["channel"],"env":{"YASDEF_CHANNEL_ID":"ch","YASDEF_ROUTER_SOCKET":"/s/r.sock"}}}}'`+
		` --dangerously-load-development-channels server:yasdef_channel`, got)
}

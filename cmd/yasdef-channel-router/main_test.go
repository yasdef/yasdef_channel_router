package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelConfig(t *testing.T) {
	t.Parallel()
	defaultSocket, err := defaultSocketPath()
	require.NoError(t, err)

	tests := []struct {
		name       string
		env        map[string]string
		wantID     string
		wantSocket string
	}{
		{name: "default socket", wantSocket: defaultSocket},
		{
			name:   "environment",
			env:    map[string]string{"YASDEF_CHANNEL_ID": "env_id", "YASDEF_ROUTER_SOCKET": "/env.sock"},
			wantID: "env_id", wantSocket: "/env.sock",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg, err := channelConfig(func(k string) string { return tt.env[k] })
			require.NoError(t, err)
			assert.Equal(t, tt.wantID, cfg.ChannelID)
			assert.Equal(t, tt.wantSocket, cfg.SocketPath)
		})
	}
}

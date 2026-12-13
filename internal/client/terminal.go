package client

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
)

// terminalScript opens a Terminal window that runs argv's first item in the
// operator's login shell.
const terminalScript = `on run argv
    tell application "Terminal"
        activate
        do script (item 1 of argv)
    end tell
end run`

// serverName is the MCP server key that --dangerously-load-development-channels
// names (channel-shim.md §1.1).
const serverName = "yasdef_channel"

// openTerminal is Config.Open's default.
func openTerminal(ctx context.Context, command string) error {
	out, err := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", terminalScript, command).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %w: %s", errTerminal, err, strings.TrimSpace(string(out)))
	}
	return nil
}

type mcpConfig struct {
	MCPServers map[string]mcpServer `json:"mcpServers"`
}

type mcpServer struct {
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
}

// terminalCommand is the shell command that launches the session (P-3a,
// start step 4), resuming the conversation resume when it is set. Every
// value is quoted, as the login shell reads it.
func terminalCommand(o StartOptions, resume string) string {
	env := map[string]string{"YASDEF_CHANNEL_ID": o.ChannelID}
	if o.RouterSocket != "" {
		env["YASDEF_ROUTER_SOCKET"] = o.RouterSocket
	}
	//nolint:errcheck,errchkjson // strings only: it can't fail
	cfg, _ := json.Marshal(mcpConfig{MCPServers: map[string]mcpServer{
		serverName: {Command: o.Self, Args: []string{"channel"}, Env: env},
	}})

	words := []string{"cd", "--", quote(o.Cwd), "&&", "exec"}
	if len(o.Env) > 0 {
		words = append(words, "/usr/bin/env")
		for _, kv := range o.Env {
			words = append(words, quote(kv))
		}
	}
	words = append(words, quote(o.ClaudeBin),
		"--mcp-config", quote(string(cfg)),
		"--dangerously-load-development-channels", "server:"+serverName)
	if resume != "" {
		words = append(words, "--resume", quote(resume))
	}
	if o.Model != "" {
		words = append(words, "--model", quote(o.Model))
	}
	if o.Name != "" {
		words = append(words, "--name", quote(o.Name))
	}
	for _, a := range o.ExtraArgs {
		words = append(words, quote(a))
	}
	return strings.Join(words, " ")
}

// quote single-quotes s for sh, bash and zsh.
func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

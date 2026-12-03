package drover

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// PermitTool is the MCP tool Claude asks before a step his settings don't
// already allow: ox's permit tool, on the "ox" server ox serve runs.
const PermitTool = "mcp__ox__permit"

// permitTimeoutMS is how long Claude waits on a card: a day. A card nobody
// answers keeps the turn waiting, and Stop ends it sooner.
const permitTimeoutMS = 24 * 60 * 60 * 1000

// settings are added on top of his own: bypass mode can't be turned on
// mid-chat, whatever a settings file says.
const settings = `{"permissions":{"disableBypassPermissionsMode":"disable"}}`

// Args are the flags a chat's claude runs with: streaming JSON both ways
// with text as it's written, the permit tool answering every permission
// prompt, his own settings (no --setting-sources, so user, project and local
// all load), and the chat's session: made fresh with --session-id, then
// --resume once Claude has it. A chat that continues a desktop thread
// starts as a fork of the thread's session, with the thread's model and
// effort.
// The permission mode is "manual", Claude's default, so nothing runs
// unasked beyond his allow rules. AskUserQuestion is off: Drover asks in
// the chat's own words, which he answers in the input box.
func Args(m Meta, mcpConfig string) []string {
	args := []string{"-p",
		"--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--include-partial-messages",
		"--permission-mode", "manual",
		"--permission-prompt-tool", PermitTool,
		"--mcp-config", mcpConfig,
		"--settings", settings,
		"--disallowedTools", "AskUserQuestion"}
	if m.Model != "" {
		args = append(args, "--model", m.Model)
	}
	if m.Effort != "" {
		args = append(args, "--effort", m.Effort)
	}
	switch {
	case m.Started && m.Session != m.Fork:
		return append(args, "--resume", m.Session)
	case m.Fork != "":
		// A desktop thread's session is only ever forked: the copy is the
		// chat's, and the thread's own transcript stays the app's.
		return append(args, "--resume", m.Fork, "--fork-session")
	}
	return append(args, "--session-id", m.Session)
}

// checkFork refuses to resume a desktop thread's own session without
// forking it: ox never writes a thread's transcript.
func checkFork(m Meta, args []string) error {
	if m.Fork == "" {
		return nil
	}
	resumes := false
	for i, a := range args {
		if a == "--resume" && i+1 < len(args) && args[i+1] == m.Fork {
			resumes = true
		}
	}
	if resumes && !slices.Contains(args, "--fork-session") {
		return fmt.Errorf("refusing to resume desktop session %s without --fork-session", m.Fork)
	}
	return nil
}

// unsafeArgs are flags a chat's claude must never get: each one lets a
// step run without his say.
var unsafeArgs = []string{"--dangerously-skip-permissions", "--allow-dangerously-skip-permissions", "bypassPermissions", "--permission-prompts", "dontAsk", "auto"}

// checkArgs refuses an argument list that skips permissions or doesn't send
// every prompt to the permit tool.
func checkArgs(args []string) error {
	for _, a := range args {
		for _, bad := range unsafeArgs {
			if a == bad || strings.HasPrefix(a, bad+"=") {
				return fmt.Errorf("refusing to start claude with %s", bad)
			}
		}
	}
	for i, a := range args {
		if a == "--permission-prompt-tool" && i+1 < len(args) && args[i+1] == PermitTool {
			return nil
		}
	}
	return fmt.Errorf("refusing to start claude without --permission-prompt-tool %s", PermitTool)
}

// mcpConfig is the --mcp-config that points Claude at ox's permit tool.
// The token tells ox which chat is asking; it's new for every process.
func mcpConfig(url, token string) ([]byte, error) {
	return json.MarshalIndent(map[string]any{
		"mcpServers": map[string]any{
			"ox": map[string]any{
				"type":    "http",
				"url":     url,
				"timeout": permitTimeoutMS,
				"headers": map[string]string{"Authorization": "Bearer " + token},
			},
		},
	}, "", "  ")
}

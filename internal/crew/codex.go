package crew

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

type codexAgent struct{ Options }

func (a codexAgent) Name() string { return "codex" }

// codexArgs are the flags every codex turn runs with: JSON events, his
// user config left out (his MCP servers and profiles are for his own
// sessions; the sign-in still comes from CODEX_HOME), nothing asks (a
// command the sandbox refuses fails back to the model), and a sandbox
// where the worktree and the run's cache are writable.
//
// On a repo with no profile that's the workspace-write sandbox with the
// network off. With a profile it's a permission profile of ox's own on
// the same workspace: the profile's no-read files can't be read, and when
// it has hosts Codex's network proxy (features.network_proxy) reaches
// those hosts and no others. His shell snapshot stays off: it replays his
// shell's exports (sdkman's JAVA_HOME) over the run's own env, and Java
// would miss the proxy shim.
func codexArgs(cache string, p *Profile) []string {
	args := []string{"--json", "--ignore-user-config", "-c", `approval_policy="never"`}
	if p == nil {
		return append(args,
			"-c", `sandbox_mode="workspace-write"`,
			"-c", "sandbox_workspace_write.network_access=false",
			"-c", fmt.Sprintf("sandbox_workspace_write.writable_roots=[%q]", cache))
	}
	fs := []string{fmt.Sprintf("%q=%q", cache, "write")}
	for _, f := range p.NoRead {
		fs = append(fs, fmt.Sprintf("%q=%q", f, "none"))
	}
	args = append(args,
		"-c", "features.shell_snapshot=false",
		"-c", `default_permissions="ox"`,
		"-c", `permissions.ox.extends=":workspace"`,
		"-c", "permissions.ox.filesystem={"+strings.Join(fs, ",")+"}")
	if len(p.Hosts) > 0 {
		var domains []string
		for _, h := range p.Hosts {
			domains = append(domains, fmt.Sprintf("%q=%q", h, "allow"))
		}
		args = append(args, "-c", "features.network_proxy=true",
			"-c", "permissions.ox.network={enabled=true,domains={"+strings.Join(domains, ",")+"}}")
	}
	return args
}

// Start runs `codex exec` in the worktree on his own Codex sign-in, never
// an API key: every OPENAI_* and CODEX_API_KEY variable is left out. A turn
// that carries a session on (his answer, a message, a fix) runs `codex
// exec resume <session>`. The prompt goes on stdin.
func (a codexAgent) Start(ctx context.Context, s Spec) (*Run, error) {
	cache := filepath.Join(s.Dir, "cache")
	if err := os.MkdirAll(cache, 0o755); err != nil {
		return nil, err
	}
	cache = realPath(cache)
	args := []string{"exec"}
	if sessionID.MatchString(s.Resume) {
		args = append(args, "resume")
	}
	args = append(args, codexArgs(cache, s.Brief.Profile)...)
	if a.Model != "" {
		args = append(args, "-m", a.Model)
	}
	if sessionID.MatchString(s.Resume) {
		args = append(args, s.Resume)
	} else {
		args = append(args, "-C", s.Workdir)
	}
	args = append(args, "-")
	return start(ctx, command{
		name:  a.Name(),
		bin:   a.bin("codex"),
		args:  args,
		env:   append(append(withoutOpenAIKeys(childEnv(os.Environ(), a.Secrets, nil)), goEnv(cache)...), toolEnv(cache, len(s.Brief.hosts(nil)) > 0)...),
		stdin: s.prompt(),
		parse: &codexParser{tracker: newTracker(s)},
	}, s)
}

// withoutOpenAIKeys drops every variable that would run codex on a key
// instead of his sign-in.
func withoutOpenAIKeys(env []string) []string {
	var out []string
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "OPENAI_") || name == "CODEX_API_KEY" || name == "AZURE_OPENAI_API_KEY" {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// CodexLogin is `codex login status`, run on the same environment a run
// gets: what codex says it's signed in with.
func CodexLogin() (string, error) {
	cmd := exec.Command("codex", "login", "status")
	cmd.Env = withoutOpenAIKeys(withoutClaude(os.Environ()))
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		if text == "" {
			text = err.Error()
		}
		return text, fmt.Errorf("codex login status: %s", firstLine(text))
	}
	return text, nil
}

// codexParser reads `codex exec --json` (codex-cli 0.174): one event per
// line.
//
//	thread.started                     → start, with the session
//	item.started command_execution     → run, or tests for a test command
//	item.completed command_execution   → tests verdict, or blocked when refused
//	item.completed file_change         → edit, one per file
//	item.completed agent_message       → note
//	item.completed mcp_tool_call, web_search → note
//	turn.completed                     → done
//	turn.failed                        → error
//
// reasoning items make no event: the run shows what it did, not how it
// thought.
type codexParser struct{ tracker }

type codexLine struct {
	Type     string `json:"type"`
	ThreadID string `json:"thread_id"`
	Message  string `json:"message"`
	Error    *struct {
		Message string `json:"message"`
	} `json:"error"`
	Usage *struct {
		Output int `json:"output_tokens"`
	} `json:"usage"`
	Item *struct {
		ID       string `json:"id"`
		Type     string `json:"type"`
		Text     string `json:"text"`
		Command  string `json:"command"`
		Output   string `json:"aggregated_output"`
		ExitCode *int   `json:"exit_code"`
		Status   string `json:"status"`
		Changes  []struct {
			Path string `json:"path"`
			Kind string `json:"kind"`
		} `json:"changes"`
		Server  string `json:"server"`
		Tool    string `json:"tool"`
		Query   string `json:"query"`
		Message string `json:"message"`
	} `json:"item"`
}

func (p *codexParser) line(raw []byte) []Event {
	var l codexLine
	if json.Unmarshal(raw, &l) != nil {
		return nil
	}
	var evs []Event
	switch l.Type {
	case "thread.started":
		p.out.session = l.ThreadID
		evs = append(evs, p.event(raw, KindStart, "codex"))
	case "item.started":
		if it := l.Item; it != nil && it.Type == "command_execution" {
			evs = append(evs, p.use(raw, it.ID, "bash", map[string]any{"command": unwrapShell(it.Command)})...)
		}
	case "item.completed":
		it := l.Item
		if it == nil {
			return nil
		}
		switch it.Type {
		case "command_execution":
			if _, seen := p.calls[it.ID]; !seen {
				evs = append(evs, p.use(raw, it.ID, "bash", map[string]any{"command": unwrapShell(it.Command)})...)
			}
			failed := it.Status == "failed" || it.Status == "declined" || (it.ExitCode != nil && *it.ExitCode != 0)
			evs = append(evs, p.result(raw, it.ID, it.Output, failed)...)
		case "file_change":
			for i, c := range it.Changes {
				id := fmt.Sprintf("%s/%d", it.ID, i)
				evs = append(evs, p.use(raw, id, "edit", map[string]any{"file_path": c.Path})...)
				delete(p.calls, id)
			}
		case "agent_message":
			evs = append(evs, p.say(raw, it.Text)...)
		case "mcp_tool_call":
			evs = append(evs, p.event(raw, KindNote, strings.TrimSpace(it.Server+" "+it.Tool)))
		case "web_search":
			evs = append(evs, p.event(raw, KindRead, it.Query))
		case "error":
			evs = append(evs, p.event(raw, KindNote, firstLine(it.Message)))
		}
	case "turn.completed":
		done := "finished"
		if l.Usage != nil {
			done = fmt.Sprintf("finished · %d tokens out", l.Usage.Output)
		}
		evs = append(evs, p.end(raw, false, "", done)...)
	case "turn.failed":
		msg := "codex turn failed"
		if l.Error != nil && l.Error.Message != "" {
			msg = l.Error.Message
		}
		evs = append(evs, p.end(raw, true, msg, "")...)
	case "error":
		if l.Message != "" {
			evs = append(evs, p.event(raw, KindNote, firstLine(l.Message)))
		}
	}
	return evs
}

// shellWrap is how codex shows a command: run by a login shell.
var shellWrap = regexp.MustCompile(`^(?:/bin/|/usr/bin/)?(?:ba|z)?sh -l?c (?:'(.*)'|"(.*)")$`)

// unwrapShell is the command inside codex's shell wrapper.
func unwrapShell(cmd string) string {
	m := shellWrap.FindStringSubmatch(strings.TrimSpace(cmd))
	if m == nil {
		return cmd
	}
	if m[1] != "" {
		return m[1]
	}
	return m[2]
}

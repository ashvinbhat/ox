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
	"time"

	"github.com/ashvinbhat/ox/internal/usage"
)

type claudeAgent struct{ Options }

func (a claudeAgent) Name() string { return "claude" }

// goHosts are the only hosts a crew Claude may reach: Go's module proxy and
// its checksum database.
var goHosts = []string{"proxy.golang.org", "sum.golang.org"}

// claudeSettings turn Claude Code's sandbox on for the run: every command
// runs sandboxed with no prompt (one with a shell variable too), none may
// step outside it, and edits in the worktree are accepted. Anything else
// would prompt, and with --permission-prompts none a prompt is a refusal.
// Outside the worktree only the run's cache is writable, and only goHosts
// are reachable. Weaker network isolation lets Go's TLS reach macOS's
// trustd; without it Go can't verify proxy.golang.org.
func claudeSettings(cache string) map[string]any {
	return map[string]any{
		"sandbox": map[string]any{
			"enabled":                      true,
			"autoAllowBashIfSandboxed":     true,
			"allowUnsandboxedCommands":     false,
			"enableWeakerNetworkIsolation": true,
			"filesystem":                   map[string]any{"allowWrite": []string{cache}},
			"network":                      map[string]any{"allowedDomains": goHosts},
		},
		"permissions": map[string]any{"defaultMode": "acceptEdits", "allow": []string{"Bash"}},
	}
}

// goEnv points Go at the run's own caches under cache. Modules already in
// the shared module cache come from it read-only (GOPROXY=file://), the
// rest from proxy.golang.org. The shared build and module caches are never
// written: a later unsandboxed build would trust what a run planted there.
func goEnv(cache string) []string {
	proxy := "https://proxy.golang.org"
	if out, err := exec.Command("go", "env", "GOMODCACHE").Output(); err == nil {
		if shared := strings.TrimSpace(string(out)); filepath.IsAbs(shared) {
			proxy = "file://" + filepath.Join(shared, "cache", "download") + "," + proxy
		}
	}
	return []string{
		"GOCACHE=" + filepath.Join(cache, "go-build"),
		"GOMODCACHE=" + filepath.Join(cache, "mod"),
		"GOPATH=" + filepath.Join(cache, "gopath"),
		"GOPROXY=" + proxy,
		"GOTOOLCHAIN=local",
		"GOFLAGS=-modcacherw",
	}
}

// sessionID is an agent session's id as Claude and Codex write it: a UUID.
var sessionID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// claudeTools are the only tools a crew Claude gets: the shell and files. By
// default `claude -p` also has SendMessage and ListAgents (which reach his
// other Claude sessions), RemoteTrigger, CronCreate, PushNotification,
// Workflow and WebSearch (a search the sandbox doesn't cover).
const claudeTools = "Bash,Read,Edit,Write,NotebookEdit"

// Start runs `claude -p` in the worktree on the CLI's own login. User
// settings and MCP servers stay out (his hooks are for his desktop threads);
// the repo's project settings and the run's settings file apply. Go builds
// use <run>/cache.
func (a claudeAgent) Start(ctx context.Context, s Spec) (*Run, error) {
	cache := filepath.Join(s.Dir, "cache")
	if err := os.MkdirAll(cache, 0o755); err != nil {
		return nil, err
	}
	cache = realPath(cache)
	settings := filepath.Join(s.Dir, "claude-settings.json")
	data, _ := json.MarshalIndent(claudeSettings(cache), "", "  ")
	if err := os.WriteFile(settings, data, 0o644); err != nil {
		return nil, err
	}
	args := []string{"-p", "--output-format", "stream-json", "--verbose",
		"--permission-mode", "acceptEdits", "--permission-prompts", "none",
		"--setting-sources", "project,local", "--strict-mcp-config",
		"--tools", claudeTools, "--settings", settings}
	if a.Model != "" {
		args = append(args, "--model", a.Model)
	}
	if sessionID.MatchString(s.Resume) {
		args = append(args, "--resume", s.Resume)
	}
	return start(ctx, command{
		name:  a.Name(),
		bin:   a.bin("claude"),
		args:  args,
		env:   append(childEnv(os.Environ(), a.Secrets, a.Keys), goEnv(cache)...),
		stdin: s.prompt(),
		parse: &claudeParser{tracker: newTracker(s.Workdir), usage: s.Usage, meter: s.meter()},
	}, s)
}

// claudeParser reads `claude -p --output-format stream-json --verbose`:
//
//	system/init                     → start
//	assistant text                  → note
//	assistant tool_use              → read, run, tests, edit or note by tool
//	system/permission_denied        → blocked, with what required approval
//	user tool_result (test command) → tests, with the tail kept for the report
//	user tool_result (refused)      → blocked, unless permission_denied said so
//	result                          → done, or error when is_error, with the turn's cost
//	rate_limit_event                → no event: the plan's windows go to usage
//
// permission_denied comes before its call's result. A network refusal
// (tool SandboxNetworkAccess) names no call of the agent's.
type claudeParser struct {
	tracker
	usage usage.Store
	meter *usage.Meter
}

type claudeLine struct {
	Type       string          `json:"type"`
	Subtype    string          `json:"subtype"`
	Session    string          `json:"session_id"`
	Model      string          `json:"model"`
	ToolName   string          `json:"tool_name"`
	ToolUseID  string          `json:"tool_use_id"`
	IsError    bool            `json:"is_error"`
	Result     string          `json:"result"`
	NumTurns   int             `json:"num_turns"`
	DurationMS float64         `json:"duration_ms"`
	RateLimit  json.RawMessage `json:"rate_limit_info"`
	// Message is an object with the content blocks on assistant and user
	// lines, and the refusal text on a permission_denied line.
	Message json.RawMessage `json:"message"`
}

type claudeBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     map[string]any  `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

func (p *claudeParser) line(raw []byte) []Event {
	var l claudeLine
	if json.Unmarshal(raw, &l) != nil {
		return nil
	}
	var msg struct {
		Content json.RawMessage `json:"content"`
	}
	var blocks []claudeBlock
	if json.Unmarshal(l.Message, &msg) == nil {
		_ = json.Unmarshal(msg.Content, &blocks)
	}
	var evs []Event
	switch l.Type {
	case "system":
		switch l.Subtype {
		case "init":
			p.out.session = l.Session
			evs = append(evs, p.event(raw, KindStart, strings.TrimSpace("claude "+l.Model)))
		case "permission_denied":
			tool := l.ToolName
			if tool == "SandboxNetworkAccess" {
				tool = "network"
			}
			var text string
			_ = json.Unmarshal(l.Message, &text)
			evs = append(evs, p.refused(raw, l.ToolUseID, tool, text)...)
		}
	case "assistant":
		for _, b := range blocks {
			switch b.Type {
			case "text":
				evs = append(evs, p.say(raw, b.Text)...)
			case "tool_use":
				evs = append(evs, p.use(raw, b.ID, b.Name, b.Input)...)
			}
		}
	case "user":
		for _, b := range blocks {
			if b.Type == "tool_result" {
				evs = append(evs, p.result(raw, b.ToolUseID, claudeText(b.Content), b.IsError)...)
			}
		}
	case "result":
		if l.Session != "" {
			p.out.session = l.Session
		}
		if strings.TrimSpace(l.Result) != "" {
			p.out.final = strings.TrimSpace(l.Result)
		}
		errText := l.Result
		if errText == "" {
			errText = l.Subtype
		}
		done := fmt.Sprintf("finished · %d turns · %s", l.NumTurns, seconds(l.DurationMS))
		end := p.end(raw, l.IsError || l.Subtype != "success", errText, done)
		if cost, ok := p.meter.Result(raw, time.Now()); ok {
			end[len(end)-1].Cost = cost
		}
		evs = append(evs, end...)
	case "rate_limit_event":
		now := time.Now()
		_ = p.usage.Seen(usage.ClaudeWindows(l.RateLimit, now), now)
	}
	return evs
}

// claudeText is a tool_result's content: a string, or text blocks.
func claudeText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &parts)
	var b strings.Builder
	for _, p := range parts {
		b.WriteString(p.Text)
	}
	return b.String()
}

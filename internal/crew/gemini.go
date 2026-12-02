package crew

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

type geminiAgent struct{ Options }

func (a geminiAgent) Name() string { return "gemini" }

// Start runs `gemini -p` in the worktree inside Gemini CLI's own sandbox
// (seatbelt on macOS), where it may run tools without asking. Policy keeps
// it to the orgs whose code may go to Gemini; Execute checks that first.
func (a geminiAgent) Start(ctx context.Context, s Spec) (*Run, error) {
	args := []string{"-p", s.Brief.Prompt(), "-o", "stream-json", "--sandbox", "--approval-mode", "yolo"}
	if a.Model != "" {
		args = append(args, "-m", a.Model)
	}
	return start(ctx, command{
		name:  a.Name(),
		bin:   a.bin("gemini"),
		args:  args,
		env:   childEnv(os.Environ(), a.Secrets, a.Keys),
		parse: &geminiParser{tracker: newTracker(s.Workdir)},
	}, s)
}

// geminiParser reads `gemini -o stream-json` (Gemini CLI 0.35):
//
//	init                      → start
//	message (assistant)       → note, its delta chunks joined first
//	tool_use                  → read, run, tests, edit or note by tool
//	tool_result (test)        → tests
//	tool_result (refused)     → blocked: policy_violation, permission_denied, path_not_in_workspace
//	error                     → error, or note for a warning
//	result                    → done, or error when status is error
type geminiParser struct {
	tracker
	text    strings.Builder
	textRaw []byte
}

type geminiLine struct {
	Type     string         `json:"type"`
	Session  string         `json:"session_id"`
	Model    string         `json:"model"`
	Role     string         `json:"role"`
	Content  string         `json:"content"`
	Delta    bool           `json:"delta"`
	ToolName string         `json:"tool_name"`
	ToolID   string         `json:"tool_id"`
	Params   map[string]any `json:"parameters"`
	Status   string         `json:"status"`
	Output   string         `json:"output"`
	Severity string         `json:"severity"`
	Message  string         `json:"message"`
	Error    *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
	Stats struct {
		DurationMS float64 `json:"duration_ms"`
		ToolCalls  int     `json:"tool_calls"`
	} `json:"stats"`
}

var geminiRefusals = map[string]bool{"policy_violation": true, "permission_denied": true, "path_not_in_workspace": true}

func (p *geminiParser) line(raw []byte) []Event {
	var l geminiLine
	if json.Unmarshal(raw, &l) != nil {
		return nil
	}
	if l.Type == "message" {
		if l.Role == "assistant" {
			if !l.Delta {
				p.text.Reset()
			}
			p.text.WriteString(l.Content)
			p.textRaw = append(p.textRaw[:0], raw...)
		}
		return nil
	}
	evs := p.flush()
	switch l.Type {
	case "init":
		p.out.session = l.Session
		evs = append(evs, p.event(raw, KindStart, strings.TrimSpace("gemini "+l.Model)))
	case "tool_use":
		evs = append(evs, p.use(raw, l.ToolID, l.ToolName, l.Params)...)
	case "tool_result":
		output := l.Output
		if l.Error != nil {
			output = strings.TrimSpace(l.Error.Message + "\n" + output)
			if geminiRefusals[l.Error.Type] {
				c := p.calls[l.ToolID]
				delete(p.calls, l.ToolID)
				return append(evs, p.event(raw, KindBlocked, strings.TrimSpace(c.text+" · "+firstLine(l.Error.Message))))
			}
		}
		evs = append(evs, p.result(raw, l.ToolID, output, l.Status == "error")...)
	case "error":
		kind := KindError
		if l.Severity == "warning" {
			kind = KindNote
		}
		evs = append(evs, p.event(raw, kind, firstLine(l.Message)))
	case "result":
		errText := l.Status
		if l.Error != nil {
			errText = l.Error.Message
		}
		done := fmt.Sprintf("finished · %d tool calls · %s", l.Stats.ToolCalls, seconds(l.Stats.DurationMS))
		evs = append(evs, p.end(raw, l.Status != "success", errText, done)...)
	}
	return evs
}

// flush turns the assistant text gathered so far into one note.
func (p *geminiParser) flush() []Event {
	text := p.text.String()
	p.text.Reset()
	if strings.TrimSpace(text) == "" {
		return nil
	}
	return p.say(p.textRaw, text)
}

func (p *geminiParser) outcome() outcome {
	p.flush()
	return p.out
}

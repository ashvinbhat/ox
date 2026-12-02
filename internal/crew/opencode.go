package crew

import (
	"context"
	"encoding/json"
	"os"
	"strings"
)

type opencodeAgent struct{ Options }

func (a opencodeAgent) Name() string { return "opencode" }

// opencodePermission keeps opencode inside the worktree: a tool that reaches
// another directory is refused. In `opencode run` any permission that would
// ask is refused too.
const opencodePermission = `{"external_directory":"deny"}`

// Start runs `opencode run` in the worktree. opencode has no OS sandbox of
// its own; the permission rules above are all that holds it in.
func (a opencodeAgent) Start(ctx context.Context, s Spec) (*Run, error) {
	args := []string{"run", "--format", "json"}
	if a.Model != "" {
		args = append(args, "-m", a.Model)
	}
	args = append(args, s.Brief.Prompt())
	env := append(childEnv(os.Environ(), a.Secrets, a.Keys), "OPENCODE_PERMISSION="+opencodePermission)
	return start(ctx, command{
		name:  a.Name(),
		bin:   a.bin("opencode"),
		args:  args,
		env:   env,
		parse: &opencodeParser{tracker: newTracker(s.Workdir)},
	}, s)
}

// opencodeParser reads `opencode run --format json` (opencode 1.18): one
// {type, timestamp, sessionID, part} object per line.
//
//	step_start (first)       → start
//	text                     → note
//	tool_use (completed)     → read, run, tests, edit or note by tool, plus tests for a test command
//	tool_use (error, refused)→ blocked
//	error                    → error
//
// It has no closing line: the run is done when the process exits cleanly.
type opencodeParser struct {
	tracker
	started bool
}

type opencodeLine struct {
	Type    string `json:"type"`
	Session string `json:"sessionID"`
	Part    struct {
		Text   string `json:"text"`
		Tool   string `json:"tool"`
		CallID string `json:"callID"`
		State  struct {
			Status string         `json:"status"`
			Input  map[string]any `json:"input"`
			Output string         `json:"output"`
			Error  string         `json:"error"`
		} `json:"state"`
	} `json:"part"`
	Error *struct {
		Name string `json:"name"`
		Data struct {
			Message string `json:"message"`
		} `json:"data"`
	} `json:"error"`
}

func (p *opencodeParser) line(raw []byte) []Event {
	var l opencodeLine
	if json.Unmarshal(raw, &l) != nil {
		return nil
	}
	var evs []Event
	if !p.started && l.Session != "" {
		p.started = true
		p.out.session = l.Session
		evs = append(evs, p.event(raw, KindStart, "opencode"))
	}
	switch l.Type {
	case "text":
		evs = append(evs, p.say(raw, l.Part.Text)...)
	case "tool_use":
		st := l.Part.State
		evs = append(evs, p.use(raw, l.Part.CallID, l.Part.Tool, st.Input)...)
		output := st.Output
		if st.Status == "error" {
			output = strings.TrimSpace(st.Error + "\n" + output)
		}
		evs = append(evs, p.result(raw, l.Part.CallID, output, st.Status == "error")...)
	case "error":
		msg := "opencode error"
		if l.Error != nil {
			msg = l.Error.Name
			if l.Error.Data.Message != "" {
				msg = l.Error.Data.Message
			}
		}
		p.out.ended, p.out.failed, p.out.errText = true, true, msg
		evs = append(evs, p.event(raw, KindError, firstLine(msg)))
	}
	return evs
}

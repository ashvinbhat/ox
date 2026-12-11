package crew

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// toolKinds maps each CLI's tool names, lower-cased, to an event kind.
// Tools not listed are notes; skipTools make no event at all.
var toolKinds = map[string]Kind{
	// Claude Code
	"read": KindRead, "glob": KindRead, "grep": KindRead, "ls": KindRead,
	"webfetch": KindRead, "websearch": KindRead, "notebookread": KindRead,
	"bash": KindRun,
	"edit": KindEdit, "write": KindEdit, "multiedit": KindEdit, "notebookedit": KindEdit,
	// Gemini CLI
	"read_file": KindRead, "read_many_files": KindRead, "list_directory": KindRead,
	"grep_search": KindRead, "web_fetch": KindRead, "google_web_search": KindRead,
	"run_shell_command": KindRun,
	"replace":           KindEdit, "write_file": KindEdit,
	// opencode
	"list": KindRead, "codesearch": KindRead,
	"patch": KindEdit, "apply_patch": KindEdit,
}

var skipTools = map[string]bool{"todowrite": true, "todoread": true, "write_todos": true}

// inputKeys are the tool input fields worth showing, first match wins,
// across the three CLIs' spellings.
var inputKeys = []string{"command", "file_path", "filePath", "absolute_path", "notebook_path",
	"pattern", "dir_path", "path", "url", "query", "description"}

// testCommand matches a shell command that runs tests.
var testCommand = regexp.MustCompile(`\b(go test|gotestsum|pytest|jest|vitest|cargo test|rspec|phpunit|tox)\b|\b(npm|pnpm|yarn|bun)( run)? test\b|\b(mvn|mvnw|gradle|gradlew)\b.*\b(test|verify)\b|\bmake (test|check)\b`)

// blockedText matches a refusal: a permission rule, the sandbox, or policy.
var blockedText = regexp.MustCompile(`(?i)permission|denied|not permitted|haven't granted|rejected|sandbox`)

// failedText matches a shell result that reports a non-zero exit or failing
// tests. FAIL is matched in capitals only: "# fail 0" is a pass.
var failedText = regexp.MustCompile(`(?i:exit code:? *[1-9])|(?m:^\s*FAIL\b)|--- FAIL|BUILD FAILURE|\b[1-9]\d* (failed|failing)\b`)

// tracker is what every parser shares: each tool call it has seen, the
// test tail, and the outcome so far.
type tracker struct {
	workdir string
	out     outcome
	calls   map[string]call
	pass    string   // the profile's pass line; "" means the exit code decides
	his     []string // the profile's commands ox never runs
}

type call struct {
	kind    Kind
	text    string
	refused bool // its refusal already showed as blocked
}

func newTracker(s Spec) tracker {
	t := tracker{workdir: s.Workdir, calls: map[string]call{}}
	if p := s.Brief.Profile; p != nil {
		t.pass, t.his = p.Pass, p.His
	}
	return t
}

func (t *tracker) event(raw []byte, kind Kind, text string) Event {
	return Event{Time: time.Now(), Kind: kind, Text: text, Raw: json.RawMessage(append([]byte(nil), raw...))}
}

// use is a tool call. A command that runs tests is a tests event.
func (t *tracker) use(raw []byte, id, tool string, input map[string]any) []Event {
	name := strings.ToLower(tool)
	if skipTools[name] {
		return nil
	}
	text := t.rel(pick(input))
	kind, ok := toolKinds[name]
	switch {
	case !ok:
		kind, text = KindNote, strings.TrimSpace(tool+" "+text)
	case kind == KindRun && testCommand.MatchString(text):
		kind = KindTests
	}
	if kind == KindRun || kind == KindTests {
		if h := t.hisIn(text); h != "" {
			t.out.ranHis = append(t.out.ranHis, h)
		}
	}
	t.calls[id] = call{kind: kind, text: text}
	return []Event{t.event(raw, kind, text)}
}

// result is a tool call's outcome. Only test results and refusals make events.
func (t *tracker) result(raw []byte, id, output string, isErr bool) []Event {
	c := t.calls[id]
	delete(t.calls, id)
	if c.refused {
		return nil // it never ran
	}
	var evs []Event
	if c.kind == KindTests {
		t.out.testTail = tail(output, 40)
		verdict := "passed"
		switch {
		case t.pass != "":
			// the pass line decides, whatever the exit code
			t.out.passLine = strings.Contains(output, t.pass)
			if !t.out.passLine {
				verdict = "failed"
			}
		case isErr || failedText.MatchString(output):
			verdict = "failed"
		}
		evs = append(evs, t.event(raw, KindTests, strings.TrimSpace(verdict+": "+lastLine(output))))
	}
	if why := denied(output, isErr); why != "" {
		evs = append(evs, t.event(raw, KindBlocked, strings.TrimSpace(c.text+" · "+t.rel(why))))
	}
	return evs
}

// refused is a refusal the CLI reports on a line of its own (Claude's
// permission_denied): blocked, naming the call when there is one, so its
// result doesn't show it again.
func (t *tracker) refused(raw []byte, id, tool, message string) []Event {
	what := tool
	if c, ok := t.calls[id]; ok {
		if c.text != "" {
			what = c.text
		}
		c.refused = true
		t.calls[id] = c
	}
	return []Event{t.event(raw, KindBlocked, strings.TrimSpace(what+" · "+t.rel(approvalReason(message))))}
}

// notPermitted is the line a sandbox leaves when it refuses a file write
// (EPERM), often in a result that otherwise succeeded.
var notPermitted = regexp.MustCompile(`(?m)^.*\boperation not permitted\b.*$`)

// denied is why a call was refused, read from its result, or "".
func denied(output string, isErr bool) string {
	if isErr && blockedText.MatchString(output) {
		return approvalReason(output)
	}
	if line := notPermitted.FindString(output); line != "" {
		return firstLine(line)
	}
	return ""
}

// approvalReason is the part of a refusal that names what was refused.
// Claude's refusal is a paragraph that ends "What required approval: …".
func approvalReason(msg string) string {
	if _, why, ok := strings.Cut(msg, "What required approval: "); ok {
		msg = why
	}
	return firstLine(msg)
}

// stepMark is the line an agent writes when it finishes a step of its
// brief: <ox-step n="2">what it found</ox-step>.
var stepMark = regexp.MustCompile(`<ox-step(?:\s+n="?(\d{1,3})"?)?\s*>([^<]*)</ox-step>`)

// say is a message from the agent; the last one is its final message. Each
// step it marks done is a step event of its own, after the note.
func (t *tracker) say(raw []byte, text string) []Event {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	t.out.final = text
	evs := []Event{t.event(raw, KindNote, text)}
	for _, m := range stepMark.FindAllStringSubmatch(text, -1) {
		n := m[1]
		if n == "" {
			n = "0"
		}
		evs = append(evs, t.event(raw, KindStep, n+": "+clip(strings.Join(strings.Fields(m[2]), " "), 300)))
	}
	return evs
}

// end is the stream's own last line.
func (t *tracker) end(raw []byte, failed bool, errText, doneText string) []Event {
	t.out.ended = true
	if failed {
		t.out.failed, t.out.errText = true, errText
		return []Event{t.event(raw, KindError, firstLine(errText))}
	}
	return []Event{t.event(raw, KindDone, doneText)}
}

func (t *tracker) outcome() outcome { return t.out }

// hisIn is the command of his that a shell command runs, or "".
func (t *tracker) hisIn(command string) string {
	cmd := " " + strings.Join(strings.Fields(command), " ") + " "
	for _, h := range t.his {
		if f := strings.Join(strings.Fields(h), " "); f != "" && strings.Contains(cmd, " "+f+" ") {
			return h
		}
	}
	return ""
}

// rel shortens paths inside the worktree to repo-relative ones.
func (t *tracker) rel(s string) string {
	if t.workdir == "" {
		return s
	}
	// The resolved path first: on macOS it's the longer one
	// (/private/var/… for /var/…), and holds the other.
	for _, dir := range []string{realPath(t.workdir), t.workdir} {
		s = strings.ReplaceAll(s, dir+string(filepath.Separator), "")
	}
	return s
}

func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

func pick(input map[string]any) string {
	for _, k := range inputKeys {
		if v, ok := input[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	line, _, _ := strings.Cut(s, "\n")
	return clip(line, 200)
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return clip(strings.TrimSpace(lines[len(lines)-1]), 200)
}

func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	out := strings.Join(lines, "\n")
	if len(out) > 4000 {
		out = out[len(out)-4000:]
	}
	return out
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func seconds(ms float64) string {
	return fmt.Sprintf("%.0fs", ms/1000)
}

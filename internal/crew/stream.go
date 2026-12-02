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
}

type call struct {
	kind Kind
	text string
}

func newTracker(workdir string) tracker {
	return tracker{workdir: workdir, calls: map[string]call{}}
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
	t.calls[id] = call{kind: kind, text: text}
	return []Event{t.event(raw, kind, text)}
}

// result is a tool call's outcome. Only test results and refusals make events.
func (t *tracker) result(raw []byte, id, output string, isErr bool) []Event {
	c := t.calls[id]
	delete(t.calls, id)
	if c.kind == KindTests {
		t.out.testTail = tail(output, 40)
		verdict := "passed"
		if isErr || failedText.MatchString(output) {
			verdict = "failed"
		}
		return []Event{t.event(raw, KindTests, strings.TrimSpace(verdict+": "+lastLine(output)))}
	}
	if isErr && blockedText.MatchString(output) {
		return []Event{t.event(raw, KindBlocked, strings.TrimSpace(c.text+" · "+firstLine(output)))}
	}
	return nil
}

// say is a message from the agent; the last one is its final message.
func (t *tracker) say(raw []byte, text string) []Event {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	t.out.final = text
	return []Event{t.event(raw, KindNote, text)}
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

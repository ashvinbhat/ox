package drover

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// A step opened: the exact input a call was given, what came back, the
// diff for an edit, why it ran, and the lines the CLI wrote for it. A page
// shows each step as one folded line; the rest loads when he opens it.
// Claude's transcript holds a call whole; ox's own logs hold it clipped,
// so the transcript wins wherever ox can find it.

// Detail is one step, opened.
type Detail struct {
	Tool    string // as he'd say it
	Command string // a shell call's command
	Input   string // the exact input, pretty JSON
	Output  string // what came back
	Cut     int    // bytes of output past stepMax, left out
	IsError bool
	Done    bool   // its result is in
	File    string // the file an edit changed
	Diff    []DiffLine
	Why     string   // why it ran, where ox knows
	Raw     []string // the lines the CLI wrote: the call, then its result
	RawFrom string   // where those lines are kept
	// Hidden is the secret the step touches. When it's set, nothing above
	// it but the tool shows.
	Hidden string

	tool  string         // the tool's own name, for the secret check
	input map[string]any // its input, for the secret check
}

// DiffLine is one line of an edit's diff.
type DiffLine struct {
	Op   string // add, del, ctx or hunk
	Text string
}

const (
	stepMax = 256 << 10 // the most output a step shows
	rawMax  = 256 << 10 // the most of one raw line a step shows
	diffMax = 2000      // the most diff lines a step shows
)

// Raw sources, as the step names them.
const (
	FromTranscript = "Claude's transcript"
	FromChatLog    = "ox's log of the chat"
	FromRunStream  = "the run's stream"
)

// FindCall reads the lines of one call from a transcript or a stream:
// the line that made it and the line that answered it. Only lines naming
// the call are decoded.
func FindCall(r io.Reader, id string) (use, result []byte, err error) {
	if id == "" {
		return nil, nil, nil
	}
	needle := []byte(`"` + id + `"`)
	rd := bufio.NewReaderSize(r, 1<<20)
	for use == nil || result == nil {
		line, err := rd.ReadBytes('\n')
		if len(line) > 0 && bytes.Contains(line, needle) {
			switch u, res := callFor(line, id); {
			case u && use == nil:
				use = bytes.TrimSpace(line)
			case res && result == nil:
				result = bytes.TrimSpace(line)
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return use, result, err
		}
	}
	return use, result, nil
}

// FindCallIn is FindCall over a file.
func FindCallIn(path, id string) (use, result []byte, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	return FindCall(f, id)
}

// stepLine is the part of a transcript or stream line a step reads.
type stepLine struct {
	Type    string          `json:"type"`
	Message json.RawMessage `json:"message"`
	// The transcript calls a tool's structured result toolUseResult; the
	// stream, tool_use_result.
	Result   json.RawMessage `json:"toolUseResult"`
	StreamRe json.RawMessage `json:"tool_use_result"`
	Decision *permitRecord   `json:"permissionDecision"`
}

func (l stepLine) blocks() []block {
	var msg struct {
		Content json.RawMessage `json:"content"`
	}
	var out []block
	if json.Unmarshal(l.Message, &msg) == nil {
		_ = json.Unmarshal(msg.Content, &out)
	}
	return out
}

// calls are the calls a line makes and the results it carries: a call
// only on an assistant line, a result only on a user line. No other line
// is a call's own: the transcript's api-request-blob lines keep whole
// messages, every result of a parallel batch in one.
func (l stepLine) calls() (uses, results []block) {
	for _, b := range l.blocks() {
		switch {
		case l.Type == "assistant" && b.Type == "tool_use":
			uses = append(uses, b)
		case l.Type == "user" && b.Type == "tool_result":
			results = append(results, b)
		}
	}
	return uses, results
}

// callFor says whether a line makes the call (a tool_use with its id) or
// answers it (a tool_result for it).
func callFor(line []byte, id string) (use, result bool) {
	var l stepLine
	if json.Unmarshal(line, &l) != nil {
		return false, false
	}
	uses, results := l.calls()
	for _, b := range uses {
		use = use || b.ID == id
	}
	for _, b := range results {
		result = result || b.ToolUseID == id
	}
	return use, result
}

// ownLine is a line cut to this call's own block when it holds others
// too, so a step's raw lines never carry another call's input or output.
func ownLine(line []byte, id string) []byte {
	var l map[string]json.RawMessage
	var msg map[string]json.RawMessage
	var blocks []json.RawMessage
	if json.Unmarshal(line, &l) != nil || json.Unmarshal(l["message"], &msg) != nil ||
		json.Unmarshal(msg["content"], &blocks) != nil || len(blocks) < 2 {
		return line
	}
	var keep []json.RawMessage
	for _, raw := range blocks {
		var b block
		if json.Unmarshal(raw, &b) == nil && (b.ID == id || b.ToolUseID == id) {
			keep = append(keep, raw)
		}
	}
	if len(keep) == len(blocks) {
		return line
	}
	var err error
	if msg["content"], err = json.Marshal(keep); err != nil {
		return nil
	}
	if l["message"], err = json.Marshal(msg); err != nil {
		return nil
	}
	out, err := json.Marshal(l)
	if err != nil {
		return nil
	}
	return out
}

// FromLines is a step from the line that made a call and the one that
// answered it, as Claude writes them; either may be missing.
func FromLines(use, result []byte, id string) Detail {
	var d Detail
	var l stepLine
	if use != nil && json.Unmarshal(use, &l) == nil {
		uses, _ := l.calls()
		for _, b := range uses {
			if b.ID == id {
				d.setCall(b.Name, b.Input)
				break
			}
		}
		d.Raw = append(d.Raw, clipRaw(ownLine(use, id)))
	}
	if result != nil {
		var r stepLine
		if json.Unmarshal(result, &r) == nil {
			_, results := r.calls()
			for _, b := range results {
				if b.ToolUseID == id {
					d.setOutput(toolText(b.Content), b.IsError)
					break
				}
			}
			structured := r.Result
			if len(structured) == 0 {
				structured = r.StreamRe
			}
			if diff := patchOf(structured); len(diff) > 0 {
				d.Diff = diff
			}
			if r.Decision != nil {
				d.Why = r.Decision.words()
			}
		}
		d.Raw = append(d.Raw, clipRaw(ownLine(result, id)))
	}
	return d
}

// setCall fills what a call was given: its tool, its input in full, a
// shell call's command, and an edit's diff from the input itself.
func (d *Detail) setCall(tool string, raw json.RawMessage) {
	d.tool, d.Tool = tool, toolName(tool)
	var in map[string]any
	_ = json.Unmarshal(raw, &in)
	d.input = in
	if len(in) > 0 {
		pretty, _ := json.MarshalIndent(in, "", "  ")
		d.Input = string(pretty)
	}
	if isShell(tool) {
		d.Command, _ = in["command"].(string)
	}
	d.File = firstString(in, pathKeys...)
	if isEdit(tool) {
		d.Diff = inputDiff(in)
	}
}

// setOutput is what came back, whole up to stepMax.
func (d *Detail) setOutput(out string, isErr bool) {
	d.Done, d.IsError = true, isErr
	if len(out) > stepMax {
		d.Cut = len(out) - stepMax
		out = strings.ToValidUTF8(out[:stepMax], "")
	}
	d.Output = out
}

// EventDetail is a step from a run's event when its line isn't Claude's:
// what ox read from it, and the line itself.
func EventDetail(kind, text string, raw []byte) Detail {
	d := Detail{Tool: kindWords[kind]}
	if d.Tool == "" {
		d.Tool = kind
	}
	switch kind {
	case "run", "tests":
		d.tool, d.Command = "Bash", text
		d.input = map[string]any{"command": text}
	case "read", "edit":
		d.tool, d.File = "Read", text
		d.input = map[string]any{"file_path": text}
	default:
		d.Output, d.Done = text, true
	}
	if len(raw) > 0 {
		d.Raw = []string{clipRaw(raw)}
	}
	return d
}

// kindWords names a run's event kinds as a step's tool.
var kindWords = map[string]string{
	"start": "Start", "read": "Read", "run": "Command", "edit": "Edit", "blocked": "Refused",
	"tests": "Tests", "note": "Said", "done": "Done", "error": "Failed", "step": "Step done", "ask": "Asked you",
}

func clipRaw(b []byte) string {
	if len(b) > rawMax {
		return strings.ToValidUTF8(string(b[:rawMax]), "") + fmt.Sprintf(" … %d more bytes", len(b)-rawMax)
	}
	return string(b)
}

// pathKeys are the input fields that name a file or folder a call
// touches, across the CLIs' spellings.
var pathKeys = []string{"file_path", "filePath", "absolute_path", "notebook_path", "path", "dir_path"}

func firstString(in map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := in[k].(string); ok && strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func isShell(tool string) bool {
	switch strings.ToLower(tool) {
	case "bash", "run_shell_command", "shell", "exec_command":
		return true
	}
	return false
}

func isEdit(tool string) bool {
	switch strings.ToLower(tool) {
	case "edit", "multiedit", "write", "notebookedit", "replace", "write_file", "patch", "apply_patch":
		return true
	}
	return false
}

// inputDiff is an edit's diff read from its input: the old text out and
// the new text in, or a whole file written.
func inputDiff(in map[string]any) []DiffLine {
	var out []DiffLine
	pair := func(m map[string]any) {
		old := firstString(m, "old_string", "oldString")
		neu := firstString(m, "new_string", "newString")
		if old == "" && neu == "" {
			return
		}
		out = append(out, DiffLine{Op: "hunk", Text: "@@"})
		for _, l := range splitLines(old) {
			out = append(out, DiffLine{Op: "del", Text: l})
		}
		for _, l := range splitLines(neu) {
			out = append(out, DiffLine{Op: "add", Text: l})
		}
	}
	if edits, ok := in["edits"].([]any); ok {
		for _, e := range edits {
			if m, ok := e.(map[string]any); ok {
				pair(m)
			}
		}
	} else {
		pair(in)
	}
	if len(out) == 0 {
		if content := firstString(in, "content", "new_source"); content != "" {
			out = append(out, DiffLine{Op: "hunk", Text: "@@ the whole file @@"})
			for _, l := range splitLines(content) {
				out = append(out, DiffLine{Op: "add", Text: l})
			}
		}
	}
	return clipDiff(out)
}

// patchOf is the diff Claude Code worked out for an edit
// (structuredPatch), with line numbers and context.
func patchOf(raw json.RawMessage) []DiffLine {
	var r struct {
		Patch []struct {
			OldStart int      `json:"oldStart"`
			OldLines int      `json:"oldLines"`
			NewStart int      `json:"newStart"`
			NewLines int      `json:"newLines"`
			Lines    []string `json:"lines"`
		} `json:"structuredPatch"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &r) != nil {
		return nil
	}
	var out []DiffLine
	for _, h := range r.Patch {
		out = append(out, DiffLine{Op: "hunk", Text: fmt.Sprintf("@@ -%d,%d +%d,%d @@", h.OldStart, h.OldLines, h.NewStart, h.NewLines)})
		for _, l := range h.Lines {
			op, text := "ctx", l
			if l != "" {
				switch l[0] {
				case '+':
					op, text = "add", l[1:]
				case '-':
					op, text = "del", l[1:]
				case ' ':
					text = l[1:]
				}
			}
			out = append(out, DiffLine{Op: op, Text: text})
		}
	}
	return clipDiff(out)
}

func clipDiff(d []DiffLine) []DiffLine {
	if len(d) > diffMax {
		n := len(d) - diffMax
		d = append(d[:diffMax:diffMax], DiffLine{Op: "hunk", Text: fmt.Sprintf("… %d more lines", n)})
	}
	return d
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// permitRecord is Claude Code's record of why a call was let through or
// refused (permissionDecision on its result line).
type permitRecord struct {
	Decision   string `json:"decision"` // accept or reject
	Source     string `json:"source"`   // config, hook, user_temporary, user_permanent…
	ReasonType string `json:"reasonType"`
	RuleSource string `json:"ruleSource"`
	Category   string `json:"classifierCategory"`
	Breaker    string `json:"circuitBreaker"`
	Scope      string `json:"grantScope"`
}

// ruleSources names where an allow rule came from.
var ruleSources = map[string]string{
	"cliArg": "the command line that started it", "command": "a slash command", "userSettings": "your user settings",
	"projectSettings": "the project's settings", "localSettings": "the project's local settings",
	"policySettings": "managed settings", "session": "this session", "mcpServerPolicy": "the MCP server's policy",
}

// words is a decision as he'd read it; "" when ox can't say.
func (d permitRecord) words() string {
	words := func(s string) string { return strings.ReplaceAll(strings.ReplaceAll(s, "_", " "), ":", " ") }
	if d.Decision == "reject" {
		switch {
		case d.Source == "hook":
			return "A hook refused it."
		case d.ReasonType == "classifier" && d.Category != "":
			return "Auto mode's check refused it: " + words(d.Category) + "."
		case d.ReasonType == "classifier":
			return "Auto mode's check refused it."
		case d.ReasonType == "safetyCheck" && d.Breaker != "":
			return "Claude Code's safety check refused it: " + words(d.Breaker) + "."
		case d.ReasonType == "safetyCheck":
			return "Claude Code's safety check refused it."
		case strings.HasPrefix(d.Source, "user"):
			return "You refused it."
		}
		return "Claude Code refused it."
	}
	if d.Decision != "accept" {
		return ""
	}
	switch {
	case strings.HasPrefix(d.Source, "user") && d.Scope == "once":
		return "You allowed it once."
	case strings.HasPrefix(d.Source, "user"):
		return "You allowed it."
	case d.ReasonType == "mode":
		return "The session's permission mode let it run."
	case d.ReasonType == "classifier":
		return "Auto mode's check let it run."
	case d.ReasonType == "rule" && ruleSources[d.RuleSource] != "":
		return "An allow rule from " + ruleSources[d.RuleSource] + " let it run."
	case d.ReasonType == "rule":
		return "An allow rule let it run."
	}
	return "Claude Code's settings let it run."
}

// TranscriptStep is a call opened from a session's transcript.
func TranscriptStep(path, id string, g Guard) (Detail, bool) {
	use, result, err := FindCallIn(path, id)
	if err != nil || use == nil {
		return Detail{}, false
	}
	d := FromLines(use, result, id)
	d.RawFrom = FromTranscript
	g.Keep(&d)
	return d, true
}

// transcriptOf is a session's transcript under projects, or "".
func transcriptOf(projects, session string) string {
	if projects == "" || session == "" {
		return ""
	}
	p, err := FindTranscript(projects, session)
	if err != nil {
		return ""
	}
	return filepath.Clean(p)
}

// LineCalls are the calls a Claude stream or transcript line makes (its
// tool_use ids) and answers (the ids of its tool_results).
func LineCalls(raw []byte) (uses, results []string) {
	var l stepLine
	if len(raw) == 0 || json.Unmarshal(raw, &l) != nil {
		return nil, nil
	}
	us, rs := l.calls()
	for _, b := range us {
		uses = append(uses, b.ID)
	}
	for _, b := range rs {
		results = append(results, b.ToolUseID)
	}
	return uses, results
}

// Masked is text as a page may show it: whatever is shaped like a
// secret covered.
func Masked(s string) string { return masked(s) }

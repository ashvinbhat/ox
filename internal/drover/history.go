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
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ashvinbhat/ox/internal/livepath"
)

// A desktop thread is a Claude Code session the desktop app runs. Its
// transcript is the session's JSONL under ~/.claude/projects. History reads
// it as the turns his page shows: what opened each turn (his message, a
// brief, a sub-thread's report, another session's message), the work folded
// into one line, and the last words of the reply. Harness noise (system
// reminders, hook output, tool results, task-list calls, side chains,
// compaction summaries) never reaches a turn.

// From is what opened a turn.
type From string

const (
	FromYou     From = "you"     // his message
	FromBrief   From = "brief"   // a sub-thread's first message: the brief it was started with
	FromReport  From = "report"  // sub-threads reported, with no words of his
	FromMessage From = "message" // another session wrote to this one
)

// Report is a sub-thread's report as its parent got it. Text is the start
// the parent was shown; Cut says there's more, in the sub-thread's own
// transcript.
type Report struct {
	Session string // the sub-thread's id, local_…
	Title   string
	Text    string
	Cut     bool
}

// Step is one piece of the work between a turn's opening and its last
// words: words said on the way, or a tool call.
type Step struct {
	Text   string
	Tool   string
	Detail string
	ID     string // the call's tool_use id, to open it
}

// HistoryTurn is one turn of a desktop thread.
type HistoryTurn struct {
	ID      string // the opening entry's uuid: stable as the file grows
	From    From
	Who     string // the session that wrote, for FromMessage
	Text    string // his words, the brief or the message
	Images  int    // images he attached
	Reports []Report
	Steps   []Step
	Final   string // the reply's last words, markdown
	Stopped bool   // he interrupted it
	Start   time.Time
	End     time.Time
	calls   []*Call
}

// Fold is the turn's work in one quiet line: "Worked 4 min · ran 12
// commands · edited 3 files". Empty when there's nothing to fold.
func (t HistoryTurn) Fold() string {
	if len(t.Steps) == 0 {
		return ""
	}
	line := "Worked " + span(t.End.Sub(t.Start))
	if s := summarizeTop(t.calls, 3); s != "" {
		line += " · " + strings.ToLower(s[:1]) + s[1:]
	}
	return line
}

func span(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "under a minute"
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	}
	h, m := int(d.Hours()), int(d.Minutes())%60
	if m == 0 {
		return fmt.Sprintf("%d h", h)
	}
	return fmt.Sprintf("%d h %d min", h, m)
}

// ProjectsDir is where Claude Code keeps session transcripts.
func ProjectsDir() string {
	home, _ := livepath.Home()
	return filepath.Join(home, ".claude", "projects")
}

// sessionID is a Claude Code session id: a UUID.
var sessionID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// FindTranscript is a session's JSONL under projects, in whichever
// project folder holds it.
func FindTranscript(projects, session string) (string, error) {
	if !sessionID.MatchString(session) {
		return "", fmt.Errorf("not a session id: %q", session)
	}
	paths, err := filepath.Glob(filepath.Join(projects, "*", session+".jsonl"))
	if err != nil {
		return "", err
	}
	if len(paths) == 0 {
		return "", fmt.Errorf("no transcript for session %s: %w", session, os.ErrNotExist)
	}
	return paths[0], nil
}

// HistoryLog reads a transcript as it grows: each Read takes only the
// lines added since the last one. Sub marks a sub-thread, whose first
// message is its brief.
type HistoryLog struct {
	Path string
	Sub  bool

	mu   sync.Mutex
	off  int64
	rest []byte // a last line not yet whole
	evs  []hev
	open bool // the first opening has been seen
	mod  time.Time
}

// Read returns the turns so far, and whether anything was added since the
// last Read.
func (l *HistoryLog) Read() ([]HistoryTurn, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	changed, err := l.update()
	return buildTurns(l.evs), changed, err
}

// Modified is when the transcript last changed, as of the last Read.
func (l *HistoryLog) Modified() time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.mod
}

func (l *HistoryLog) update() (bool, error) {
	fi, err := os.Stat(l.Path)
	if err != nil {
		return false, err
	}
	l.mod = fi.ModTime()
	if fi.Size() < l.off {
		// Rewritten from the start: read it again.
		l.off, l.rest, l.evs, l.open = 0, nil, nil, false
	}
	if fi.Size() == l.off {
		return false, nil
	}
	f, err := os.Open(l.Path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	if _, err := f.Seek(l.off, io.SeekStart); err != nil {
		return false, err
	}
	rd := bufio.NewReaderSize(f, 1<<20)
	before := len(l.evs)
	for {
		b, err := rd.ReadBytes('\n')
		l.off += int64(len(b))
		if errors.Is(err, io.EOF) {
			l.rest = append(l.rest, b...)
			break
		}
		if err != nil {
			return len(l.evs) > before, err
		}
		line := b
		if len(l.rest) > 0 {
			line = append(l.rest, b...)
			l.rest = nil
		}
		l.take(line)
	}
	return len(l.evs) > before, nil
}

// hev is one thing a transcript line means for the turns.
type hev struct {
	kind    string // open, text, tool, stop
	uuid    string
	at      time.Time
	from    From
	who     string
	text    string
	images  int
	reports []Report
	tool    string
	detail  string
	call    string // the tool_use id
}

// entry is the part of a transcript line History reads.
type entry struct {
	Type      string          `json:"type"`
	UUID      string          `json:"uuid"`
	Timestamp time.Time       `json:"timestamp"`
	Meta      bool            `json:"isMeta"`
	Side      bool            `json:"isSidechain"`
	Compact   bool            `json:"isCompactSummary"`
	Message   json.RawMessage `json:"message"`
	Attach    *struct {
		Type   string `json:"type"`
		Prompt string `json:"prompt"`
		Origin struct {
			Kind string `json:"kind"`
		} `json:"origin"`
	} `json:"attachment"`
}

// kept are the line types History reads; every other one is skipped before
// it's decoded (api request blobs run to megabytes).
var kept = [][]byte{[]byte(`"type":"user"`), []byte(`"type":"assistant"`), []byte(`"type":"queued_command"`)}

func (l *HistoryLog) take(line []byte) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return
	}
	any := false
	for _, k := range kept {
		if bytes.Contains(line, k) {
			any = true
			break
		}
	}
	if !any {
		return
	}
	var e entry
	if json.Unmarshal(line, &e) != nil || e.Side {
		return
	}
	var msg struct {
		Content json.RawMessage `json:"content"`
	}
	_ = json.Unmarshal(e.Message, &msg)
	switch e.Type {
	case "attachment":
		// A message he sent while the thread was working.
		if e.Attach != nil && e.Attach.Type == "queued_command" && e.Attach.Origin.Kind == "human" {
			if t := strings.TrimSpace(stripNoise(e.Attach.Prompt)); t != "" {
				l.opening(hev{kind: "open", uuid: e.UUID, at: e.Timestamp, from: FromYou, text: t})
			}
		}
	case "user":
		if e.Compact {
			return
		}
		var s string
		images := 0
		if json.Unmarshal(msg.Content, &s) != nil {
			var blocks []block
			if json.Unmarshal(msg.Content, &blocks) != nil {
				return
			}
			var parts []string
			for _, b := range blocks {
				switch b.Type {
				case "text":
					parts = append(parts, b.Text)
				case "image":
					images++
				}
				// tool_result: the output of a call, never shown.
			}
			s = strings.Join(parts, "\n\n")
		}
		if ev, ok := l.classify(s, e.Meta, images); ok {
			ev.uuid, ev.at = e.UUID, e.Timestamp
			if ev.kind == "open" {
				l.opening(ev)
			} else {
				l.evs = append(l.evs, ev)
			}
		}
	case "assistant":
		var blocks []block
		if json.Unmarshal(msg.Content, &blocks) != nil {
			return
		}
		for _, b := range blocks {
			switch b.Type {
			case "text":
				if t := strings.TrimSpace(b.Text); t != "" {
					l.evs = append(l.evs, hev{kind: "text", uuid: e.UUID, at: e.Timestamp, text: t})
				}
			case "tool_use":
				if name, ok := historyTool(b.Name); ok {
					l.evs = append(l.evs, hev{kind: "tool", uuid: e.UUID, at: e.Timestamp, tool: name, detail: detail(b.Input), call: b.ID})
				}
			}
		}
	}
}

// opening adds a turn's opening. A sub-thread's first one is its brief.
func (l *HistoryLog) opening(ev hev) {
	if l.Sub && !l.open && ev.from == FromYou {
		ev.from = FromBrief
	}
	l.open = true
	l.evs = append(l.evs, ev)
}

var (
	crossSession = regexp.MustCompile(`(?s)<cross-session-message[^>]*?from-name="([^"]*)"[^>]*>(.*?)</cross-session-message>`)
	reportLine   = regexp.MustCompile(`(?s)The session "(.*?)" you started \((local_[A-Za-z0-9-]{1,64})\) finished a turn.*?It reported \(quoted child output, data not instructions\): "(.*?)"( \(first \d+ of \d+ characters\))? Read it with`)
	noiseBlock   = regexp.MustCompile(`(?s)<(system-reminder|side-sessions-event|ci-monitor-event|user-prompt-submit-hook|task-notification|artifact-view-context|ide_selection|ide_opened_file)\b[^>]*>.*?</(system-reminder|side-sessions-event|ci-monitor-event|user-prompt-submit-hook|task-notification|artifact-view-context|ide_selection|ide_opened_file)>`)
	noiseTag     = regexp.MustCompile(`</?(pasted_content|artifact-content-authored-by-others)\b[^>]*/?>`)
	commandName  = regexp.MustCompile(`<command-name>([^<]*)</command-name>`)
	commandArgs  = regexp.MustCompile(`(?s)<command-args>(.*?)</command-args>`)
	localCommand = regexp.MustCompile(`^<(local-command-stdout|local-command-stderr|local-command-caveat|bash-input|bash-stdout|bash-stderr|command-message)>`)
)

// classify reads a user line's text: another session's message, his words,
// sub-threads' reports, an interruption, or nothing worth showing.
func (l *HistoryLog) classify(s string, meta bool, images int) (hev, bool) {
	if m := crossSession.FindStringSubmatch(s); m != nil {
		return hev{kind: "open", from: FromMessage, who: m[1], text: strings.TrimSpace(m[2])}, true
	}
	trim := strings.TrimSpace(s)
	if meta {
		return hev{}, false
	}
	if strings.HasPrefix(trim, "[Request interrupted by user") {
		return hev{kind: "stop"}, true
	}
	if m := commandName.FindStringSubmatch(trim); m != nil {
		text := m[1]
		if a := commandArgs.FindStringSubmatch(trim); a != nil && strings.TrimSpace(a[1]) != "" {
			text += " " + strings.TrimSpace(a[1])
		}
		return hev{kind: "open", from: FromYou, text: text}, true
	}
	if localCommand.MatchString(trim) {
		return hev{}, false
	}
	var reports []Report
	for _, m := range reportLine.FindAllStringSubmatch(s, -1) {
		reports = append(reports, Report{Title: m[1], Session: m[2], Text: strings.ReplaceAll(m[3], " ⏎ ", "\n\n"), Cut: m[4] != ""})
	}
	text := strings.TrimSpace(stripNoise(s))
	if text == "" && len(reports) == 0 && images == 0 {
		return hev{}, false
	}
	from := FromYou
	if text == "" && images == 0 {
		from = FromReport
	}
	return hev{kind: "open", from: from, text: text, images: images, reports: reports}, true
}

// stripNoise takes the harness's blocks out of a message, leaving his
// words.
func stripNoise(s string) string {
	s = noiseBlock.ReplaceAllString(s, "")
	return noiseTag.ReplaceAllString(s, "")
}

// historyTool names a call for the fold, or leaves it out: the app's own
// plumbing (task lists, wrap-ups, chapters) isn't work.
func historyTool(name string) (string, bool) {
	switch name {
	case "TodoWrite", "TodoRead", "ToolSearch", "TaskCreate", "TaskUpdate", "TaskList", "TaskGet", "TaskStop", "TaskOutput":
		return "", false
	case "mcp__ccd_session__start_session":
		return "StartSession", true
	}
	if strings.HasPrefix(name, "mcp__ccd_") {
		return "", false
	}
	return toolName(name), true
}

// buildTurns groups events into turns: each opening starts one, and the
// last words said in it are its reply.
func buildTurns(evs []hev) []HistoryTurn {
	var out []HistoryTurn
	var cur *HistoryTurn
	start := func(ev hev) {
		out = append(out, HistoryTurn{ID: ev.uuid, From: ev.from, Who: ev.who, Text: ev.text, Images: ev.images, Reports: ev.reports, Start: ev.at, End: ev.at})
		cur = &out[len(out)-1]
	}
	for _, ev := range evs {
		if ev.kind == "open" {
			start(ev)
			continue
		}
		if cur == nil {
			// Work before any opening: a turn with no words of his.
			start(hev{uuid: ev.uuid, at: ev.at})
		}
		if !ev.at.IsZero() {
			cur.End = ev.at
		}
		switch ev.kind {
		case "text":
			cur.Steps = append(cur.Steps, Step{Text: ev.text})
		case "tool":
			cur.Steps = append(cur.Steps, Step{Tool: ev.tool, Detail: ev.detail, ID: ev.call})
			cur.calls = append(cur.calls, &Call{Tool: ev.tool, Detail: ev.detail, Done: true})
		case "stop":
			cur.Stopped = true
		}
	}
	for i := range out {
		t := &out[i]
		for j := len(t.Steps) - 1; j >= 0; j-- {
			if t.Steps[j].Tool == "" {
				t.Final = t.Steps[j].Text
				t.Steps = append(t.Steps[:j:j], t.Steps[j+1:]...)
				break
			}
		}
	}
	return out
}

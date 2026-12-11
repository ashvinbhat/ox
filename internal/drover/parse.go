package drover

import (
	"encoding/json"
	"regexp"
	"strings"
)

// line is one line of `claude -p --output-format stream-json --verbose`.
type line struct {
	Type    string          `json:"type"`
	Subtype string          `json:"subtype"`
	Session string          `json:"session_id"`
	IsError bool            `json:"is_error"`
	Result  string          `json:"result"`
	Error   string          `json:"error"` // on an assistant line Claude made up itself, e.g. authentication_failed
	Message json.RawMessage `json:"message"`
	Errors  []string        `json:"errors"`
	// A stream_event line (--include-partial-messages) carries one of the
	// API's streaming events; a subagent's carry its parent tool call.
	Event  *streamEvent `json:"event"`
	Parent *string      `json:"parent_tool_use_id"`
	// IsReplay marks his message echoed back as Claude takes it in
	// (--replay-user-messages): mid-turn, before its next step.
	IsReplay bool `json:"isReplay"`
	// RateLimit is a rate_limit_event's reading of his plan's windows.
	RateLimit json.RawMessage `json:"rate_limit_info"`
}

type streamEvent struct {
	Type  string `json:"type"`
	Delta struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"delta"`
}

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

// parsed is what one stream line means for the chat.
type parsed struct {
	events  []Event
	session string // set by system/init
	init    bool
	turnEnd bool            // the line ended a turn
	failed  bool            // the turn ended in an error
	delta   string          // more of the text Drover is writing
	reset   bool            // the text written so far is done: logged, or a new message began
	replay  string          // his message, as Claude took it in
	limits  json.RawMessage // a rate_limit_event's windows, for usage
	result  []byte          // the result line, for its cost
}

// resultMax keeps a tool's output in the log short: the chat shows a peek,
// Claude's own transcript has the rest.
const resultMax = 4000

// parse reads one line. Hooks, rate limits, control replies and partial
// messages make no event; a rate limit's reading and a result's cost go to
// usage.
func parse(raw []byte) parsed {
	var l line
	if json.Unmarshal(raw, &l) != nil {
		return parsed{}
	}
	var msg struct {
		Content json.RawMessage `json:"content"`
	}
	var blocks []block
	if json.Unmarshal(l.Message, &msg) == nil {
		_ = json.Unmarshal(msg.Content, &blocks)
	}
	var p parsed
	switch l.Type {
	case "stream_event":
		if l.Event == nil || l.Parent != nil {
			return p
		}
		switch {
		case l.Event.Type == "message_start":
			p.reset = true
		case l.Event.Type == "content_block_delta" && l.Event.Delta.Type == "text_delta":
			p.delta = l.Event.Delta.Text
		}
	case "system":
		if l.Subtype == "init" {
			p.init, p.session = true, l.Session
		}
	case "rate_limit_event":
		p.limits = l.RateLimit
	case "assistant":
		if l.Error != "" {
			// Claude Code's own message about a failed request: the
			// result line that follows says it again, as the error.
			return p
		}
		for _, b := range blocks {
			switch b.Type {
			case "text":
				p.reset = true
				if t := strings.TrimSpace(b.Text); t != "" {
					p.events = append(p.events, Event{Kind: KindDrover, Text: t})
				}
			case "tool_use":
				p.events = append(p.events, Event{Kind: KindTool, Tool: b.Name, ID: b.ID, Input: b.Input})
			}
		}
	case "user":
		if l.IsReplay {
			var text string
			if json.Unmarshal(msg.Content, &text) == nil {
				p.replay = text
			}
			return p
		}
		for _, b := range blocks {
			if b.Type == "tool_result" {
				p.events = append(p.events, Event{Kind: KindResult, ID: b.ToolUseID, Text: clipBytes(toolText(b.Content), resultMax), IsError: b.IsError})
			}
		}
	case "result":
		p.turnEnd, p.result = true, raw
		if l.Session != "" {
			p.session = l.Session
		}
		if !l.IsError && l.Subtype == "success" {
			p.events = append(p.events, Event{Kind: KindEnd, Text: "done"})
			return p
		}
		p.failed = true
		text := strings.TrimSpace(l.Result)
		if text == "" && len(l.Errors) > 0 {
			text = strings.Join(l.Errors, "; ")
		}
		if text == "" {
			text = strings.ReplaceAll(l.Subtype, "_", " ")
		}
		ev := Event{Kind: KindError, Text: firstLine(text)}
		if signedOut(text) {
			ev.Fix = FixSignIn
		}
		p.events = append(p.events, ev)
	}
	return p
}

// signedOutText matches Claude Code's words for a missing or expired login.
var signedOutText = regexp.MustCompile(`(?i)failed to authenticate|not logged in|please run /login|oauth (session|token) (has )?expired|invalid api key|authentication_failed`)

func signedOut(text string) bool { return signedOutText.MatchString(text) }

// toolText is a tool_result's content: a string, or text blocks.
func toolText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &parts)
	var b strings.Builder
	for _, p := range parts {
		if p.Type == "text" || p.Text != "" {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	l, _, _ := strings.Cut(s, "\n")
	return clipRunes(l, 300)
}

func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n-1])) + "…"
}

func clipBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return clipRunes(s[:n], n) + "\n…"
}

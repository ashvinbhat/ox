package drover

import (
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Block is one piece of the chat page: his message, or Drover's turn after
// it. Its ID stays the same as the turn grows, so the page swaps it in place.
type Block struct {
	ID    string
	You   *You
	Turn  *Turn
	Fresh *Fresh
}

// Fresh is the line a chat's new session opens with: when and why it
// started fresh, and the session before, in Archive.
type Fresh struct {
	Text string
	URL  string
}

// You is his message. Ask is the ask the message carried, if any.
type You struct {
	Text string
	Ask  string
	// Steer marks a message he sent while Drover worked; Read, that
	// Drover took it in before its next step.
	Steer bool
	Read  bool
	// Drover marks Drover's words in a track's chat: "handed" when it
	// handed his ask over, "asked" when it asked a question.
	Drover string
}

// Hand is Drover handing an ask to a track's chat, or asking it a
// question, and what came back.
type Hand struct {
	Ask    bool
	Name   string // the track's name
	Track  string // its label
	Text   string // what Drover sent
	Line   string // what came back; "" while that chat works
	Answer string // its answer, to a question
}

// URL is the track's page, where its chat is.
func (h *Hand) URL() string { return "/?track=" + url.QueryEscape(h.Track) }

// Turn is Drover's reply to one message: text, folded tool lines and cards
// in the order they came. Working is set while it runs and nothing waits
// on him.
type Turn struct {
	Parts   []Part
	Working bool
}

// Part is one piece of a turn.
type Part struct {
	Text   string // Drover's words (markdown), or an end or error's text
	Tools  *Tools
	Card   *Card
	End    string // "stopped" or "restarted"
	Error  bool
	Fix    string
	Latest bool // the chat's last part, so its buttons work
	// Act is something a tool did: a ✓ line, with Undo when it has one.
	Act *ActLine
	// CardID is a card a tool raised. Raised is filled in by the page: the
	// card as it stands now, answerable in the chat.
	CardID string
	Raised any
	// Hand is a hand-over to a track's chat, or a question to one.
	Hand *Hand
}

// ActLine is a ✓ line: what a tool did, and its Undo.
type ActLine struct {
	ID     string // the act, for Undo; "" when there's nothing to undo
	Line   string
	Undone bool
	// Goal is the quick the line started: it opens there, where its
	// track can change.
	Goal string
}

// Tools is a run of tool calls folded into one quiet line. Yours counts
// the calls he allowed: answered cards fold in here, so only a card still
// waiting on him stands on its own.
type Tools struct {
	Summary string
	Yours   string // "3 you allowed"
	Calls   []*Call
	Running bool
}

// Line is the fold's whole line, as home shows it.
func (t *Tools) Line() string {
	if t.Yours == "" {
		return t.Summary
	}
	return t.Summary + " · " + t.Yours
}

// Call is one tool call in the fold.
type Call struct {
	id      string
	Tool    string
	Detail  string
	Output  string
	IsError bool
	Done    bool
	Waiting bool   // a card for it waits on him
	Denied  bool   // it didn't run: he said no, asked why, or the turn ended
	Refused bool   // a deny rule in Drover's settings refused it
	Answer  string // his answer to its card: Allow, Always, Deny, Why or Ended
	card    bool   // a card was raised for it
	standIn bool   // made from a card that matched no call
	looked  bool   // ox proved it only reads, so it ran with no card
	// Step is where the call opens: its input, output, diff and raw
	// lines. The page fills it in; "" leaves the call a plain line.
	Step string
}

// Card is a permission card.
type Card struct {
	ID       string
	Tool     string
	Question string // "Run this command?"
	Why      string // Claude's own description of the call, when it gave one
	Show     string // what the call does, in full: the command, the file, the URL
	Input    string // the exact input, pretty JSON
	// Learn is what Always allow remembers ("gh run watch"); empty: the
	// card has a stop in it, or a part ox never learns, and no Always.
	Learn string
}

// Blocks lays out a chat's log. state is the chat's state now: a turn
// running shows as working, even before Claude's first line.
func Blocks(evs []Event, state State) []Block { return View(evs, state, "") }

// View is Blocks with the text Drover is writing right now at the end of
// the running turn.
//
// A card he answered doesn't stand on its own: it folds into its call's
// tool line, which counts what he allowed. Only a card still waiting shows.
func View(evs []Event, state State, draft string) []Block {
	var out []Block
	var turn *Turn
	calls := map[string]*Call{}
	var order []*Call
	cardCall := map[string]*Call{}
	answered := map[string]bool{}
	looked := map[string]bool{}
	for _, ev := range evs {
		switch ev.Kind {
		case KindDecided:
			answered[ev.ID] = true
		case KindLooked:
			looked[ev.Text] = true
		}
	}
	acts := map[string]*ActLine{}
	yous := map[string]*You{}
	hands := map[string][]*Hand{}
	lastYou := 0
	open := func() *Turn {
		if turn == nil {
			turn = &Turn{}
			out = append(out, Block{ID: fmt.Sprintf("t%d", lastYou), Turn: turn})
		}
		return turn
	}
	for _, ev := range evs {
		switch ev.Kind {
		case KindYou:
			turn = nil
			lastYou = ev.Seq
			y := &You{Text: ev.Text, Steer: ev.Steer}
			switch {
			case ev.From == FromDrover && ev.Tool == HandTool(true):
				y.Drover = "asked"
			case ev.From == FromDrover:
				y.Drover = "handed"
			case ev.Context != "":
				y.Ask = askLine(ev.Context)
			}
			yous[fmt.Sprint(ev.Seq)] = y
			out = append(out, Block{ID: fmt.Sprintf("y%d", ev.Seq), You: y})
		case KindFresh:
			turn = nil
			out = append(out, Block{ID: fmt.Sprintf("f%d", ev.Seq), Fresh: &Fresh{Text: ev.Text, URL: ev.Context}})
		case KindHand:
			h := &Hand{Ask: ev.Tool == HandTool(true), Name: ev.Text, Track: ev.Track, Text: ev.Context}
			hands[ev.ID] = append(hands[ev.ID], h)
			t := open()
			t.Parts = append(t.Parts, Part{Hand: h})
		case KindHeard:
			var h *Hand
			for _, x := range hands[ev.ID] {
				if x.Line == "" {
					h = x
					break
				}
			}
			if h == nil {
				h = &Hand{Ask: ev.Tool == HandTool(true), Name: ev.Track, Track: ev.Track}
				t := open()
				t.Parts = append(t.Parts, Part{Hand: h})
			}
			h.Line, h.Answer = ev.Text, ev.Context
		case KindRead:
			if y := yous[ev.ID]; y != nil {
				y.Read = true
			}
		case KindAct:
			a := &ActLine{ID: ev.ID, Line: ev.Text}
			if ev.ID != "" {
				if old := acts[ev.ID]; old != nil {
					// the same act again: done after its card, or its call ran
					old.Line = ev.Text
					continue
				}
				acts[ev.ID] = a
			}
			t := open()
			t.Parts = append(t.Parts, Part{Act: a})
		case KindQuick:
			t := open()
			t.Parts = append(t.Parts, Part{Act: &ActLine{Line: ev.Text, Goal: ev.ID}})
		case KindUndone:
			if a := acts[ev.ID]; a != nil {
				a.Undone = true
			}
		case KindCard, KindPlan:
			t := open()
			t.Parts = append(t.Parts, Part{CardID: ev.ID})
		case KindDrover:
			t := open()
			t.Parts = append(t.Parts, Part{Text: ev.Text})
		case KindTool:
			if skipTool(ev.Tool) {
				continue
			}
			g := group(open())
			c := &Call{id: ev.ID, Tool: toolName(ev.Tool), Detail: detail(ev.Input), looked: looked[ev.ID]}
			if ev.Tool == "mcp__ox__"+toolLook {
				var in lookIn
				_ = json.Unmarshal(ev.Input, &in)
				c.Tool, c.Detail = "Look", lookWords(in)
			}
			calls[ev.ID] = c
			order = append(order, c)
			g.Calls = append(g.Calls, c)
		case KindResult:
			if c := calls[ev.ID]; c != nil {
				c.Done, c.Output, c.IsError, c.Waiting = true, ev.Text, ev.IsError, false
				c.Refused = ev.IsError && !c.Denied && refusedText.MatchString(ev.Text)
			}
		case KindPermit:
			c := cardFor(ev, calls, order)
			if answered[ev.ID] {
				if c == nil {
					// No call to fold into: the card stands in for it.
					c = &Call{id: "card-" + ev.ID, Tool: toolName(ev.Tool), Detail: detail(ev.Input), standIn: true}
					g := group(open())
					g.Calls = append(g.Calls, c)
				}
				c.card = true
				cardCall[ev.ID] = c
				continue
			}
			t := open()
			t.Parts = append(t.Parts, Part{Card: newCard(ev)})
			if c != nil {
				c.card, c.Waiting = true, true
				cardCall[ev.ID] = c
			}
		case KindDecided:
			c := cardCall[ev.ID]
			if c == nil {
				continue
			}
			c.Waiting, c.Answer = false, ev.Decision
			if ev.Decision != Allow && ev.Decision != Always {
				c.Denied = true
			} else if c.standIn {
				c.Done = true // allowed; its result has no call to land on
			}
		case KindEnd:
			if ev.Text == "stopped" || ev.Text == "restarted" {
				t := open()
				t.Parts = append(t.Parts, Part{End: ev.Text})
			}
		case KindError:
			t := open()
			t.Parts = append(t.Parts, Part{Text: ev.Text, Error: true, Fix: ev.Fix})
		}
	}
	// A turn that hasn't said anything yet still shows, working.
	running := state == StateWorking || state == StatePermit
	if running && turn == nil && lastYou > 0 {
		turn = &Turn{}
		out = append(out, Block{ID: fmt.Sprintf("t%d", lastYou), Turn: turn})
	}
	for _, b := range out {
		if b.Turn == nil {
			continue
		}
		for _, p := range b.Turn.Parts {
			if p.Tools != nil {
				p.Tools.Summary = summarize(p.Tools.Calls)
				p.Tools.Yours = yours(p.Tools.Calls)
				for _, c := range p.Tools.Calls {
					if !c.Done && !c.Denied {
						p.Tools.Running = running && b.Turn == turn
					}
				}
			}
		}
	}
	if turn != nil && running {
		turn.Working = !waiting(turn)
		if strings.TrimSpace(draft) != "" {
			turn.Parts = append(turn.Parts, Part{Text: draft})
		}
	}
	if n := len(out); n > 0 && out[n-1].Turn != nil {
		if parts := out[n-1].Turn.Parts; len(parts) > 0 {
			parts[len(parts)-1].Latest = true
		}
	}
	return out
}

// group is the turn's tool line to add a call to: its last part if that's
// one, else a new one.
func group(t *Turn) *Tools {
	if n := len(t.Parts); n > 0 && t.Parts[n-1].Tools != nil {
		return t.Parts[n-1].Tools
	}
	g := &Tools{}
	t.Parts = append(t.Parts, Part{Tools: g})
	return g
}

// cardFor is the call a card asks about: the one its tool_use id names,
// else the latest call of that tool still waiting to run.
func cardFor(ev Event, calls map[string]*Call, order []*Call) *Call {
	if c := calls[ev.Text]; c != nil {
		return c
	}
	name := toolName(ev.Tool)
	for i := len(order) - 1; i >= 0; i-- {
		if c := order[i]; c.Tool == name && !c.Done && !c.card {
			return c
		}
	}
	return nil
}

// yours counts the calls in a fold he allowed.
func yours(calls []*Call) string {
	n := 0
	for _, c := range calls {
		if c.Answer == Allow || c.Answer == Always {
			n++
		}
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("%d you allowed", n)
}

func waiting(t *Turn) bool {
	for _, p := range t.Parts {
		if p.Card != nil {
			return true
		}
	}
	return false
}

// askLine is the ask's own text out of a message's context, for the line
// above his message.
func askLine(context string) string {
	for _, l := range strings.Split(context, "\n") {
		if rest, ok := strings.CutPrefix(l, "- Ask: "); ok {
			return rest
		}
	}
	return ""
}

func newCard(ev Event) *Card {
	var in map[string]any
	_ = json.Unmarshal(ev.Input, &in)
	pretty, _ := json.MarshalIndent(in, "", "  ")
	c := &Card{ID: ev.ID, Tool: toolName(ev.Tool), Input: string(pretty), Learn: strings.Join(ev.Learn, ", ")}
	str := func(k string) string { s, _ := in[k].(string); return strings.TrimSpace(s) }
	switch strings.ToLower(ev.Tool) {
	case "bash":
		c.Question, c.Show, c.Why = "Run this command?", str("command"), str("description")
	case "edit", "multiedit":
		c.Question, c.Show = "Edit "+filepath.Base(str("file_path"))+"?", str("file_path")
	case "write":
		c.Question, c.Show = "Write "+filepath.Base(str("file_path"))+"?", str("file_path")
	case "notebookedit":
		c.Question, c.Show = "Edit "+filepath.Base(str("notebook_path"))+"?", str("notebook_path")
	case "webfetch":
		c.Question, c.Show = "Fetch this page?", str("url")
	case "websearch":
		c.Question, c.Show = "Search the web?", str("query")
	default:
		c.Question = "Use " + c.Tool + "?"
	}
	return c
}

// skipTool leaves out calls that are bookkeeping, not work.
// ox's own tools show as what they did (a ✓ line, a card), not as calls;
// a look folds in with the reads.
func skipTool(tool string) bool {
	switch strings.ToLower(tool) {
	case "todowrite", "todoread", "toolsearch":
		return true
	}
	return strings.HasPrefix(tool, "mcp__ox__") && tool != "mcp__ox__"+toolLook
}

// toolName is a tool as he'd say it: "Slack · send message" for an MCP
// tool, the name itself otherwise.
func toolName(tool string) string {
	if server, name, ok := mcpTool(tool); ok {
		return server + " · " + strings.ReplaceAll(name, "_", " ")
	}
	return tool
}

// mcpTool splits mcp__claude_ai_Slack__slack_send_message into "Slack" and
// "slack_send_message".
func mcpTool(tool string) (server, name string, ok bool) {
	rest, ok := strings.CutPrefix(tool, "mcp__")
	if !ok {
		return "", "", false
	}
	server, name, ok = strings.Cut(rest, "__")
	if !ok {
		return "", "", false
	}
	server = strings.TrimPrefix(server, "claude_ai_")
	server = strings.ReplaceAll(server, "_", " ")
	return server, name, true
}

// detailKeys are the input fields that say what a call does, first match
// wins.
var detailKeys = []string{"command", "file_path", "notebook_path", "pattern", "path", "url", "query", "skill", "description", "prompt"}

func detail(raw json.RawMessage) string {
	var in map[string]any
	_ = json.Unmarshal(raw, &in)
	for _, k := range detailKeys {
		if s, ok := in[k].(string); ok && strings.TrimSpace(s) != "" {
			return clipRunes(masked(strings.Join(strings.Fields(s), " ")), 200)
		}
	}
	return ""
}

// summarize folds calls into one line: "Ran ox asks · read 2 files".
func summarize(calls []*Call) string { return summarizeTop(calls, 0) }

// summarizeTop is summarize with only the top kinds of work, by count, when
// top is set: a long turn's fold stays one line.
func summarizeTop(calls []*Call, top int) string {
	type group struct {
		n     int
		first string
	}
	groups := map[string]*group{}
	var order []string
	add := func(key, first string) {
		g := groups[key]
		if g == nil {
			g = &group{first: first}
			groups[key] = g
			order = append(order, key)
		}
		g.n++
	}
	var pending []string
	for _, c := range calls {
		raw := c.Tool
		what := strings.TrimSpace(c.Tool + " " + clipRunes(c.Detail, 48))
		if raw == "Bash" {
			what = clipRunes(c.Detail, 48)
		}
		switch {
		case c.Waiting:
			pending = append(pending, "waiting on you to allow "+what)
			continue
		case c.Denied && c.Answer == Why:
			pending = append(pending, "didn't run "+what+" yet: you asked why")
			continue
		case c.Denied:
			pending = append(pending, "didn't run "+what)
			continue
		case c.Refused:
			pending = append(pending, "refused "+refusedWhat(c)+": it's on Drover's deny list")
			continue
		case !c.Done:
			pending = append(pending, "running "+what)
			continue
		}
		switch {
		case raw == "Bash" && c.looked:
			add("look", c.Detail)
		case raw == "Bash":
			add("run", c.Detail)
		case raw == "Read" || raw == "NotebookRead":
			add("read", "")
		case raw == "Look":
			add("look", c.Detail)
		case raw == "Grep" || raw == "Glob" || raw == "LS":
			add("search", "")
		case raw == "Edit" || raw == "Write" || raw == "MultiEdit" || raw == "NotebookEdit":
			add("edit", "")
		case raw == "WebFetch" || raw == "WebSearch":
			add("web", "")
		case raw == "Task" || raw == "Agent":
			add("agent", "")
		case raw == "Skill":
			add("skill:"+c.Detail, "")
		case raw == "StartSession":
			add("chat", "")
		case raw == "SendMessage":
			add("message", "")
		case strings.Contains(raw, " · "):
			server, _, _ := strings.Cut(raw, " · ")
			add("mcp:"+server, "")
		default:
			add("tool:"+raw, "")
		}
	}
	type part struct {
		text string
		n    int
	}
	var ps []part
	for _, key := range order {
		g := groups[key]
		var parts []string
		switch {
		case key == "run" && g.n == 1:
			parts = append(parts, "ran "+clipRunes(g.first, 48))
		case key == "run":
			parts = append(parts, fmt.Sprintf("ran %d commands", g.n))
		case key == "read":
			parts = append(parts, "read "+plural(g.n, "file"))
		case key == "look" && g.n == 1:
			parts = append(parts, "looked at "+g.first)
		case key == "look":
			parts = append(parts, fmt.Sprintf("looked at %d things", g.n))
		case key == "search":
			parts = append(parts, "searched "+times(g.n))
		case key == "edit":
			parts = append(parts, "edited "+plural(g.n, "file"))
		case key == "web":
			parts = append(parts, "looked up "+plural(g.n, "page"))
		case key == "agent":
			parts = append(parts, "started "+plural(g.n, "helper"))
		case key == "chat":
			parts = append(parts, "started "+plural(g.n, "chat"))
		case key == "message":
			parts = append(parts, "sent "+plural(g.n, "message"))
		case strings.HasPrefix(key, "skill:"):
			parts = append(parts, "used the "+strings.TrimPrefix(key, "skill:")+" skill")
		case strings.HasPrefix(key, "mcp:"):
			parts = append(parts, "used "+strings.TrimPrefix(key, "mcp:"))
		default:
			parts = append(parts, "used "+strings.TrimPrefix(key, "tool:"))
		}
		ps = append(ps, part{parts[0], g.n})
	}
	if top > 0 && len(ps) > top {
		sort.SliceStable(ps, func(i, j int) bool { return ps[i].n > ps[j].n })
		ps = ps[:top]
	}
	var parts []string
	for _, p := range ps {
		parts = append(parts, p.text)
	}
	return capitalize(strings.Join(append(parts, pending...), " · "))
}

// refusedText matches Claude's words for a call a deny rule refused: the
// Read tool's, and a command's.
var refusedText = regexp.MustCompile(`denied by your permission settings|Permission to use \S+ with .* has been denied`)

// refusedWhat says what a refused call tried, in his words.
func refusedWhat(c *Call) string {
	switch c.Tool {
	case "Read":
		return "to read " + filepath.Base(c.Detail)
	case "Bash":
		return clipRunes(c.Detail, 48)
	}
	return strings.TrimSpace(c.Tool + " " + clipRunes(c.Detail, 48))
}

func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

func times(n int) string {
	switch n {
	case 1:
		return "once"
	case 2:
		return "twice"
	}
	return fmt.Sprintf("%d times", n)
}

func capitalize(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	return string(unicode.ToUpper(r)) + s[n:]
}

// Summary is a chat as home shows it.
type Summary struct {
	Meta
	Status string // what it's doing, or what it last said
	Card   string // the open card's question and what it does
	Cards  int    // cards waiting on him
	Failed bool   // its last turn ended in an error
}

// Summarize reads what home needs from a chat's log.
func Summarize(m Meta, evs []Event) Summary {
	s := Summary{Meta: m}
	blocks := Blocks(evs, m.State)
	for _, b := range blocks {
		if b.Turn == nil {
			continue
		}
		for _, p := range b.Turn.Parts {
			if p.Card != nil {
				s.Cards++
			}
		}
	}
	if m.State == StatePermit {
		// The card he's asked is the news, even when Claude's tool line
		// reached the log after it.
		s.Card = waitingCard(blocks)
		s.Status = s.Card
	}
	for i := len(blocks) - 1; i >= 0 && s.Status == ""; i-- {
		t := blocks[i].Turn
		if t == nil {
			if blocks[i].Fresh != nil {
				s.Status = blocks[i].Fresh.Text
				continue
			}
			if blocks[i].You != nil && m.State == StateYours {
				s.Status = "Not answered yet"
			}
			continue
		}
		for j := len(t.Parts) - 1; j >= 0 && s.Status == ""; j-- {
			p := t.Parts[j]
			switch {
			case p.Card != nil:
				s.Card = cardLine(p.Card)
				s.Status = s.Card
			case p.Error:
				s.Failed, s.Status = true, p.Text
			case p.End == "stopped":
				s.Status = "You stopped it"
			case p.End == "restarted":
				s.Status = "ox restarted before Drover finished"
			case p.Tools != nil:
				s.Status = p.Tools.Line()
			case p.Act != nil:
				s.Status = "✓ " + p.Act.Line
			case p.CardID != "":
				s.Status = "Raised a card for you"
			case p.Hand != nil && p.Hand.Line != "":
				s.Status = p.Hand.Line
			case p.Hand != nil && p.Hand.Ask:
				s.Status = "Asked the " + p.Hand.Name + " chat"
			case p.Hand != nil:
				s.Status = "Handed it to the " + p.Hand.Name + " chat"
			case p.Text != "":
				s.Status = plainLine(p.Text)
			}
		}
		if s.Status == "" && t.Working {
			s.Status = "Thinking"
		}
	}
	if s.Status == "" {
		if m.Ask != nil {
			s.Status = "Not started"
		} else {
			s.Status = "New chat"
		}
	}
	s.Status = clipRunes(s.Status, 140)
	return s
}

// waitingCard is the latest card waiting in the chat, as a line.
func waitingCard(blocks []Block) string {
	for i := len(blocks) - 1; i >= 0; i-- {
		if t := blocks[i].Turn; t != nil {
			for j := len(t.Parts) - 1; j >= 0; j-- {
				if t.Parts[j].Card != nil {
					return cardLine(t.Parts[j].Card)
				}
			}
		}
	}
	return ""
}

// cardLine is a card's question and what it runs.
func cardLine(c *Card) string {
	line := strings.TrimSuffix(c.Question, "?")
	if c.Show != "" {
		line += ": " + clipRunes(strings.Join(strings.Fields(c.Show), " "), 80)
	}
	return line
}

// plainLine is markdown's first line without its marks.
func plainLine(md string) string {
	for _, l := range strings.Split(md, "\n") {
		l = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "#>-*0123456789. "))
		if l == "" || strings.HasPrefix(l, "```") || strings.HasPrefix(l, "|") {
			continue
		}
		return strings.NewReplacer("**", "", "`", "", "__", "").Replace(l)
	}
	return ""
}

// SortRecent orders chats by when they last changed, newest first.
func SortRecent(s []Summary) {
	sort.SliceStable(s, func(i, j int) bool { return s[i].Updated.After(s[j].Updated) })
}

// Key names the call, for the page to keep its fold open across updates.
func (c *Call) Key() string { return c.id }

// Opens says the call can open as a step: a call Claude made, not a
// card that stands in for one.
func (c *Call) Opens() bool { return !c.standIn && c.id != "" }

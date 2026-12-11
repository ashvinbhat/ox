package drover

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ashvinbhat/ox/internal/asks"
	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/goals"
	"github.com/ashvinbhat/ox/internal/journal"
)

// Drover's typed tools: the only way Drover changes anything. Each one is
// on ox's own MCP server (mcp__ox__<name>), checks its input, and either
// does a small thing with Undo, or raises a card that ox writes from what
// the tool will do, so the card says exactly what happens. Raw commands
// that write are refused at the permit tool; reads stay free.
//
// A card a tool raises is answered anywhere (Today, the dock, the chat);
// the answer comes back to the chat as his next message. On a change's
// "Do it", ox makes the change itself, exactly as the card showed it.

// Engine is the part of ox's engine Drover's tools call.
type Engine interface {
	NewGoal(g goals.Goal, runs []goals.RunSpec) (goals.Goal, error)
	// NewQuick starts his one line as a quick on the track ox picks.
	NewQuick(q goals.QuickAsk) (goals.Goal, error)
	StartRun(goalID string, rs goals.RunSpec) (goals.Run, error)
	DroverNote(runID, text string) (string, error)
	StopRun(runID string) error
	StopEverything(by string) error
	// MoveGoal files a goal and its open cards under another track and
	// says which track it was under.
	MoveGoal(goalID, track string) (string, error)
}

// Tasks is yoke, as Drover's tools need it.
type Tasks interface {
	Add(title string, tags []string, priority int, body string) (int, error)
	Drop(n int) error
}

// Card labels Drover's tools give, over the card's kind.
const (
	PlanLabel = "Plan"
	OKLabel   = "Needs your OK"
)

// ExplorerAgent is the read-only subagent Drover hands wide reads to.
const ExplorerAgent = "explorer"

// Tool names, as Drover calls them on the ox server.
const (
	toolPlan     = "plan"
	toolStep     = "plan_step"
	toolChange   = "change"
	toolMemory   = "save_memory"
	toolSnooze   = "snooze_ask"
	toolDrop     = "drop_ask"
	toolTask     = "add_task"
	toolDecision = "log_decision"
	toolCrew     = "crew"
	toolQuick    = "quick"
	toolSend     = "send"
	toolDelete   = "delete"
	toolMerge    = "merge"
	toolCall     = "call"
	toolAsk      = "ask"
	toolMessage  = "message_run"
	toolStopRun  = "stop_run"
	toolStopAll  = "stop_everything"
	toolLook     = "look"
)

// ToolNames are every typed tool. There's no tool that turns Stop
// everything back off: that's his click only.
var ToolNames = []string{toolPlan, toolStep, toolChange, toolMemory, toolSnooze, toolDrop, toolTask, toolDecision, toolCrew, toolQuick, toolSend, toolDelete, toolMerge, toolCall, toolAsk, toolMessage, toolStopRun, toolStopAll, toolLook, toolHand, toolAskT, toolMove, toolNote}

// beforeGo are the tools that work while a plan waits on his Go: reading,
// asking him, the plan itself, and Stop everything. Everything else changes
// something, stopping a run included, and nothing changes before Go.
var beforeGo = []string{toolPlan, toolLook, toolAsk, toolCall, toolStopAll, toolAskT}

// ToolRules are the allow rules that let Drover call its tools without a
// permission prompt: each tool raises its own card when it needs him.
func ToolRules() []string {
	out := make([]string, len(ToolNames))
	for i, n := range ToolNames {
		out[i] = "mcp__ox__" + n
	}
	return out
}

// SetEngine gives the tools the engine, once ox serve has one.
func (m *Manager) SetEngine(e Engine) {
	m.mu.Lock()
	m.engine = e
	m.mu.Unlock()
}

func (m *Manager) eng() Engine {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.engine
}

// Home is ox's home: the folder the chats are in.
func (m *Manager) Home() string { return filepath.Dir(m.cfg.Store.Dir) }

func (m *Manager) roots() Roots {
	claude := m.cfg.Claude
	if claude == "" {
		claude = filepath.Dir(ProjectsDir())
	}
	return Roots{Claude: claude, OxHome: m.Home(), Memory: MemoryDir(claude, m.cfg.Dir)}
}

// toolFn is one tool's work for a Drover chat: what to tell Drover, or why
// it didn't happen.
type toolFn[In any] func(ctx context.Context, chat Meta, in In) (string, error)

// addTool puts a tool on the server. It answers only a Drover chat's own
// claude, and while a plan waits on Go it refuses anything that changes.
func addTool[In any](m *Manager, srv *mcp.Server, name, desc string, fn toolFn[In]) {
	mcp.AddTool(srv, &mcp.Tool{Name: name, Description: desc}, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		var hdr http.Header
		if req.Extra != nil {
			hdr = req.Extra.Header
		}
		id, ok := m.chatFor(hdr)
		if !ok {
			return toolErr("ox doesn't know this chat"), nil, nil
		}
		meta, err := m.cfg.Store.Get(id)
		if err != nil || roleOf(meta) != roleDrover {
			return toolErr("this tool is Drover's own"), nil, nil
		}
		if meta.Plan.Waiting() && !slices.Contains(beforeGo, name) {
			return toolErr("The plan waits on Ashvin's Go: nothing changes before Go. End your turn; his Go comes back as a message, or change the plan with " + toolPlan + "."), nil, nil
		}
		if err := allowedFor(meta, name); err != nil {
			return toolErr(sentenceOf(err.Error())), nil, nil
		}
		text, err := fn(ctx, meta, in)
		if err != nil {
			return toolErr(sentenceOf(err.Error())), nil, nil
		}
		m.changed(id)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
	})
}

func toolErr(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

func sentenceOf(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "That didn't work."
	}
	s = strings.ToUpper(s[:1]) + s[1:]
	if !strings.HasSuffix(s, ".") && !strings.HasSuffix(s, "?") {
		s += "."
	}
	return s
}

// addTools puts every typed tool on Drover's server.
func (m *Manager) addTools(srv *mcp.Server) {
	addTool(m, srv, toolPlan, "Show Ashvin a plan before a multi-step ask: each step in plain words, tagged reads (just reads), does (a ✓ line with Undo), asks (a card for his OK or answer) or crew (a PR). It becomes a card with Go and Change the plan. Nothing changes before Go: end your turn after it; his Go comes back as a message. Calling it again replaces the plan; cancel drops it.", m.toolPlan)
	addTool(m, srv, toolStep, "Mark a step of the plan he said Go to: working, done or skipped, with a short note. The plan pinned on top of the chat updates live.", m.toolStep)
	addTool(m, srv, toolChange, "Ask Ashvin's OK for a change on this machine: memory files, skill files, or his settings (~/.ox/drover/settings.json, ~/.ox/tracks.yaml, ~/.ox/stops.md). Give the area, why, and the exact operations (write with full new content, move, remove). ox writes the card from the operations and makes exactly that change on Do it, with Undo. Never for a repo: that's crew.", m.toolChange)
	addTool(m, srv, toolMemory, "Save a new memory in this folder's memory store, with its line in MEMORY.md. It just happens, with Undo on a ✓ line, unless Ashvin set memory saves to ask first. To change or move existing memories, use change.", m.toolMemory)
	addTool(m, srv, toolSnooze, "Snooze one of Ashvin's asks or cards for a day. Takes the id from ox asks --json or ox card list --json. It just happens, with Undo.", m.toolSnooze)
	addTool(m, srv, toolDrop, "Drop one of Ashvin's asks (until it changes) or withdraw a card a thread or Drover raised, saying why. Not for the engine's cards: stop the run instead. It just happens, with Undo.", m.toolDrop)
	addTool(m, srv, toolTask, "Add a yoke task (a finding, a follow-up). It just happens, with Undo.", m.toolTask)
	addTool(m, srv, toolDecision, "Log a real decision in today's journal: what was decided, over what, and why. It just happens, with Undo.", m.toolDecision)
	addTool(m, srv, toolQuick, "Start his one-line ask for a change to a repo as a quick: his line as he wrote it is the whole brief, and it gets one run and a PR he reviews. ox picks the track from the line and the repo, and starts it as that track's level says. Never ask him which track: give track only when he picked or named one, and closest as your guess for when no track's words fit.", m.toolQuick)
	addTool(m, srv, toolCrew, "A track's chat only: start crew work on this track from a full brief he wrote, or work that plainly takes several runs; his one-line ask is a quick. Any change to a repo goes here as a brief. Raises a Start card with the repo, what done looks like and the brief; it comes back as a PR he reviews. ox commits, pushes and opens that PR itself once a fresh check passes, so no step, end state or done_when asks for a commit, a push or a PR: ox refuses one that does. Nothing runs before his Go, and he can change the brief first. With goal, adds a run to that goal instead.", m.toolCrew)
	addTool(m, srv, toolSend, "Ask to send something as Ashvin (Slack, a PR comment, an email). Give where it goes, the exact text, and the exact call that sends it. Go lets exactly that call through once, and a gh comment the same send again within the hour if it has to retry; the text on the card is what goes out.", m.toolSend)
	addTool(m, srv, toolDelete, "Ask to delete something that has no undo. Give what, the items, why, and the exact call that deletes them. Go lets exactly that call through once.", m.toolDelete)
	addTool(m, srv, toolMerge, "Ask Ashvin to merge a PR. The card opens it on GitHub, where he merges; ox never merges.", m.toolMerge)
	addTool(m, srv, toolCall, "Ask Ashvin to choose: a decision that changes direction. Give the options, your pick and why, what Go does and how to undo it.", m.toolCall)
	addTool(m, srv, toolAsk, "Ask Ashvin something only he knows, when you can't go on without it: with options, or for a typed answer.", m.toolAsk)
	addTool(m, srv, toolMessage, "Send a note to one of the engine's runs (g3-2). The run reads it at its next turn as yours, not Ashvin's. A run waiting on his card waits for his answer there.", m.toolMessage)
	addTool(m, srv, toolStopRun, "Stop one of the engine's runs for good. Nothing merges.", m.toolStopRun)
	addTool(m, srv, toolStopAll, "Stop everything: every run pauses at its next step and nothing new starts. Only Ashvin's click on Today turns it back on.", m.toolStopAll)
	addTool(m, srv, toolHand, "Drover only: hand his ask to a track's chat, which takes it on (plans, raises cards, starts crew work on his Go). Give the track and his ask in full. Waits for that chat's turn and says what it put up.", m.toolHand)
	addTool(m, srv, toolAskT, "Drover only: ask a track's chat a question and get its answer. It answers from what it knows; it doesn't start anything for it.", m.toolAskTrack)
	addTool(m, srv, toolMove, "Drover only: move a goal (g3) and its open cards to another track. It just happens, with Undo.", m.toolMoveGoal)
	addTool(m, srv, toolNote, "A track's chat only: keep the track note, the whole note each time: goals, repos, people, decisions. Short; never a secret. It just happens, with Undo.", m.toolKeepNote)
	addTool(m, srv, toolLook, "Read something long without filling the chat: now (ox now), asks, journal, cards, goal (goals and runs), pr, pr_checks, pr_diff, ci_log. Long output goes to a file; you get the last lines and the path to read or grep.", m.toolLook)
}

// limits on what a tool takes.
const (
	lineMax  = 200
	whyMax   = 600
	titleMax = 120
	opsMax   = 20
)

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// need checks a one-line field: there, and under max.
func need(name, v string, max int) (string, error) {
	v = oneLine(v)
	if v == "" {
		return "", fmt.Errorf("give %s", name)
	}
	if len([]rune(v)) > max {
		return "", fmt.Errorf("keep %s under %d characters", name, max)
	}
	return v, nil
}

// optional checks a one-line field that may be empty.
func optional(name, v string, max int) (string, error) {
	if strings.TrimSpace(v) == "" {
		return "", nil
	}
	return need(name, v, max)
}

// ---- plan ----

// Plan is a plan Drover showed him: its card, its steps, and his Go.
type Plan struct {
	Card    string     `json:"card"`
	Title   string     `json:"title"`
	Minutes int        `json:"minutes,omitempty"`
	Steps   []PlanStep `json:"steps"`
	Go      time.Time  `json:"go,omitzero"`
	Ended   time.Time  `json:"ended,omitzero"`
	Created time.Time  `json:"created"`
}

// PlanStep is one step: what it does, its tag, and where it stands.
type PlanStep struct {
	Text  string `json:"text"`
	Tag   string `json:"tag"`   // reads, does, asks or crew
	State string `json:"state"` // "", working, done, skipped, stopped
	Note  string `json:"note,omitempty"`
}

// Waiting says whether a plan waits on his Go.
func (p *Plan) Waiting() bool { return p != nil && p.Go.IsZero() && p.Ended.IsZero() }

// Live says whether a plan is under way: his Go given, not ended.
func (p *Plan) Live() bool { return p != nil && !p.Go.IsZero() && p.Ended.IsZero() }

// Step states.
const (
	StepWorking = "working"
	StepDone    = "done"
	StepSkipped = "skipped"
	StepStopped = "stopped"
)

// tagWords are a step's tag as the card says it.
var tagWords = map[string]string{"reads": "just reads", "does": "does it · Undo", "asks": "asks you once", "crew": "crew · a PR"}

// TagWords is a step's tag in words.
func TagWords(tag string) string { return tagWords[tag] }

type planIn struct {
	Title   string       `json:"title,omitempty" jsonschema:"what the plan does, in a line"`
	Track   string       `json:"track,omitempty" jsonschema:"in Drover's chat, the track's short name when the plan is one track's; a track's chat plans under its own"`
	Steps   []planStepIn `json:"steps,omitempty" jsonschema:"the steps, in order (at most 12)"`
	Minutes int          `json:"minutes,omitempty" jsonschema:"about how long it takes, in minutes"`
	Cancel  bool         `json:"cancel,omitempty" jsonschema:"drop the plan that waits on Go"`
}

type planStepIn struct {
	Text string `json:"text" jsonschema:"what the step does, in plain words"`
	Kind string `json:"kind" jsonschema:"reads (only reads), does (a ✓ line with Undo: snooze, drop, task, decision, memory), asks (a card for his OK or answer) or crew (a PR)"`
}

func (m *Manager) toolPlan(_ context.Context, chat Meta, in planIn) (string, error) {
	now := m.cfg.Now()
	home := m.Home()
	if in.Cancel {
		if chat.Plan == nil || !chat.Plan.Ended.IsZero() {
			return "", errors.New("there's no plan to drop")
		}
		_, _ = cards.Withdraw(home, chat.Plan.Card, "Drover dropped the plan", now)
		_, err := m.cfg.Store.Update(chat.ID, now, func(c *Meta) { c.Plan.Ended = now })
		return "Dropped the plan.", err
	}
	title, err := need("the plan's title", in.Title, titleMax)
	if err != nil {
		return "", err
	}
	if len(in.Steps) == 0 || len(in.Steps) > 12 {
		return "", errors.New("give 1 to 12 steps")
	}
	if in.Minutes < 0 || in.Minutes > 24*60 {
		return "", errors.New("minutes: give 0 to 1440")
	}
	track, err := trackFor(chat, in.Track)
	if err != nil {
		return "", err
	}
	plan := &Plan{Title: title, Minutes: in.Minutes, Created: now}
	var steps []cards.Step
	for i, s := range in.Steps {
		text, err := need(fmt.Sprintf("step %d", i+1), s.Text, lineMax)
		if err != nil {
			return "", err
		}
		if tagWords[s.Kind] == "" {
			return "", fmt.Errorf("step %d's kind is reads, does, asks or crew", i+1)
		}
		plan.Steps = append(plan.Steps, PlanStep{Text: text, Tag: s.Kind})
		steps = append(steps, cards.Step{Text: text, Tag: tagWords[s.Kind]})
	}
	pick := fmt.Sprintf("%d steps", len(steps))
	if len(steps) == 1 {
		pick = "1 step"
	}
	switch {
	case in.Minutes == 1:
		pick += " · about a minute"
	case in.Minutes > 1:
		pick += fmt.Sprintf(" · about %d minutes", in.Minutes)
	}
	c, err := cards.Add(home, cards.Card{
		Kind: cards.Start, Label: PlanLabel, Source: cards.SourceDrover + chat.ID, Track: track, Where: m.whereOf(chat),
		Question: "Plan: " + title,
		Pick:     pick,
		Go:       "Drover works through the steps in order. Each change still comes as its own card, or a ✓ line with Undo.",
		Undo:     "Stop in the chat ends the step it's on and keeps what's done.",
		Steps:    steps, Options: []string{"Go"},
	}, now)
	if err != nil {
		return "", err
	}
	plan.Card = c.ID
	old := chat.Plan
	if _, err := m.cfg.Store.Update(chat.ID, now, func(c *Meta) { c.Plan = plan }); err != nil {
		return "", err
	}
	if old != nil && old.Ended.IsZero() {
		_, _ = cards.Withdraw(home, old.Card, "Drover changed the plan", now)
	}
	m.log(chat.ID, Event{Kind: KindPlan, ID: c.ID})
	return fmt.Sprintf("Plan %s is on screen with Go and Change the plan, in this chat and on Today. Nothing changes before Go. End your turn now; his Go comes back as his next message.", c.ID), nil
}

type stepIn struct {
	Step  int    `json:"step" jsonschema:"the step's number, from 1"`
	State string `json:"state" jsonschema:"working, done or skipped"`
	Note  string `json:"note,omitempty" jsonschema:"a short note: what it found, or why it's skipped"`
}

func (m *Manager) toolStep(_ context.Context, chat Meta, in stepIn) (string, error) {
	if !chat.Plan.Live() {
		return "", errors.New("there's no plan under way: mark steps once he says Go")
	}
	if in.Step < 1 || in.Step > len(chat.Plan.Steps) {
		return "", fmt.Errorf("the plan has steps 1 to %d", len(chat.Plan.Steps))
	}
	if !slices.Contains([]string{StepWorking, StepDone, StepSkipped}, in.State) {
		return "", errors.New("state is working, done or skipped")
	}
	note, err := optional("the note", in.Note, lineMax)
	if err != nil {
		return "", err
	}
	now := m.cfg.Now()
	ended := false
	_, err = m.cfg.Store.Update(chat.ID, now, func(c *Meta) {
		s := &c.Plan.Steps[in.Step-1]
		s.State, s.Note = in.State, note
		all := true
		for _, s := range c.Plan.Steps {
			if s.State != StepDone && s.State != StepSkipped {
				all = false
			}
		}
		if all {
			c.Plan.Ended, ended = now, true
		}
	})
	if err != nil {
		return "", err
	}
	if ended {
		return fmt.Sprintf("Step %d is %s. Every step is done or skipped: the plan is finished.", in.Step, in.State), nil
	}
	return fmt.Sprintf("Step %d is %s.", in.Step, in.State), nil
}

// endSteps marks the step at work as stopped when he stops a turn: what's
// done stays done.
func (m *Manager) endSteps(id string) {
	_, _ = m.cfg.Store.Update(id, m.cfg.Now(), func(c *Meta) {
		if !c.Plan.Live() {
			return
		}
		for i := range c.Plan.Steps {
			if c.Plan.Steps[i].State == StepWorking {
				c.Plan.Steps[i].State = StepStopped
			}
		}
	})
}

// ---- change ----

type changeIn struct {
	Area string     `json:"area" jsonschema:"memory, skill or settings"`
	Why  string     `json:"why" jsonschema:"why the change, in a sentence he reads on the card"`
	Ops  []changeOp `json:"ops" jsonschema:"the operations, in order (at most 20)"`
}

type changeOp struct {
	Op      string `json:"op" jsonschema:"write, move or remove"`
	Path    string `json:"path" jsonschema:"the file's full path (~/ is fine)"`
	To      string `json:"to,omitempty" jsonschema:"for move: where it goes"`
	Content string `json:"content,omitempty" jsonschema:"for write: the file's whole new content"`
}

func (m *Manager) toolChange(_ context.Context, chat Meta, in changeIn) (string, error) {
	area := Area(in.Area)
	why, err := need("why", in.Why, whyMax)
	if err != nil {
		return "", err
	}
	if len(in.Ops) == 0 || len(in.Ops) > opsMax {
		return "", fmt.Errorf("give 1 to %d operations", opsMax)
	}
	r := m.roots()
	var ops []FileOp
	seen := map[string]bool{}
	var moves []moveRef
	addOp := func(o FileOp) error {
		if seen[o.Path] {
			return fmt.Errorf("%s comes up twice: one operation per file", tilde(o.Path))
		}
		seen[o.Path] = true
		ops = append(ops, o)
		return nil
	}
	for i, op := range in.Ops {
		p, err := r.resolve(area, op.Path)
		if err != nil {
			return "", fmt.Errorf("operation %d: %w", i+1, err)
		}
		before, err := readOp(p)
		if err != nil {
			return "", err
		}
		switch op.Op {
		case "write":
			if err := checkContent(area, p, op.Content); err != nil {
				return "", err
			}
			if before != nil && *before == op.Content {
				return "", fmt.Errorf("%s already holds that", tilde(p))
			}
			after := op.Content
			if err := addOp(FileOp{Path: p, Before: before, After: &after}); err != nil {
				return "", err
			}
		case "remove":
			if before == nil {
				return "", fmt.Errorf("%s isn't there", tilde(p))
			}
			if err := addOp(FileOp{Path: p, Before: before}); err != nil {
				return "", err
			}
		case "move":
			if area == AreaSettings {
				return "", fmt.Errorf("operation %d: settings files aren't moved", i+1)
			}
			to, err := r.resolve(area, op.To)
			if err != nil {
				return "", fmt.Errorf("operation %d: %w", i+1, err)
			}
			if before == nil {
				return "", fmt.Errorf("%s isn't there to move", tilde(p))
			}
			// What lands at the new name is checked as a write there would be.
			if err := checkContent(area, to, *before); err != nil {
				return "", fmt.Errorf("operation %d: %w", i+1, err)
			}
			if there, _ := readOp(to); there != nil {
				return "", fmt.Errorf("%s is already there: ox won't write over it", tilde(to))
			}
			if err := addOp(FileOp{Path: p, Before: before}); err != nil {
				return "", err
			}
			if err := addOp(FileOp{Path: to, After: before}); err != nil {
				return "", err
			}
			moves = append(moves, moveRef{p, to})
		default:
			return "", fmt.Errorf("operation %d: op is write, move or remove", i+1)
		}
	}
	return m.askChange(chat, area, why, ops, moves, ActChange, "")
}

type moveRef struct{ from, to string }

// askChange raises the Needs-your-OK card for file changes: its question,
// what Go does and the exact change, all written from the operations.
func (m *Manager) askChange(chat Meta, area Area, why string, ops []FileOp, moves []moveRef, kind ActKind, line string) (string, error) {
	now := m.cfg.Now()
	home := m.Home()
	q := describe(m.roots(), area, ops, moves)
	detail, err := detailOf(area, ops, moves)
	if err != nil {
		return "", err
	}
	if line == "" {
		line = strings.TrimSuffix(q, "?")
	}
	a, err := addAct(home, Act{Chat: chat.ID, Kind: kind, Line: line, State: ActPending, Area: area, Files: ops}, now)
	if err != nil {
		return "", err
	}
	c, err := cards.Add(home, cards.Card{
		Kind: cards.Call, Label: OKLabel, Source: cards.SourceDrover + chat.ID,
		Question: q,
		Note:     "Why: " + why,
		Go:       goWords(ops, moves),
		Undo:     "Undo on the ✓ line in the chat puts every file back as it was, if nobody changed it since.",
		Detail:   detail,
		Options:  []string{"Do it", "Not that"},
	}, now)
	if err != nil {
		_, _ = updateAct(home, a.ID, now, func(a *Act) error { a.State, a.Err = ActFailed, err.Error(); return nil })
		return "", err
	}
	_, _ = updateAct(home, a.ID, now, func(a *Act) error { a.Card = c.ID; return nil })
	m.log(chat.ID, Event{Kind: KindCard, ID: c.ID, Text: "Needs your OK"})
	return fmt.Sprintf("Card %s asks him: %q. ox makes exactly that change on Do it; his answer comes back as his next message.", c.ID, q), nil
}

// counts of what a change does to files.
func counts(ops []FileOp, moves []moveRef) (added, changed, removed int) {
	moved := map[string]bool{}
	for _, mv := range moves {
		moved[mv.from], moved[mv.to] = true, true
	}
	for _, o := range ops {
		switch {
		case moved[o.Path]:
		case o.Before == nil:
			added++
		case o.After == nil:
			removed++
		default:
			changed++
		}
	}
	return
}

// describe is the card's question, from the operations alone.
func describe(r Roots, area Area, ops []FileOp, moves []moveRef) string {
	added, changed, removed := counts(ops, moves)
	one, many := "memory", "memories"
	switch area {
	case AreaSkill:
		one, many = "skill file", "skill files"
	case AreaSettings:
		one, many = "settings file", "settings files"
	}
	noun := func(n int) string {
		if n == 1 {
			return one
		}
		return fmt.Sprintf("%d %s", n, many)
	}
	var names []string
	for _, o := range ops {
		names = append(names, shortName(area, o.Path))
	}
	list := ""
	if len(names) <= 3 {
		list = ": " + strings.Join(names, ", ")
	}
	switch {
	case len(moves) > 0 && added+changed+removed == 0:
		dest := filepath.Dir(moves[0].to)
		for _, mv := range moves {
			if filepath.Dir(mv.to) != dest {
				dest = ""
			}
		}
		where := "new places"
		switch {
		case dest == r.Memory:
			where = "this folder's memory"
		case dest != "":
			where = tilde(dest)
		}
		if len(moves) == 1 {
			return fmt.Sprintf("Move %s %s into %s?", one, filepath.Base(moves[0].from), where)
		}
		return fmt.Sprintf("Move %d %s into %s?", len(moves), many, where)
	case added > 0 && changed+removed+len(moves) == 0:
		if added == 1 {
			return fmt.Sprintf("Add %s %s?", one, names[0])
		}
		return fmt.Sprintf("Add %s%s?", noun(added), list)
	case changed > 0 && added+removed+len(moves) == 0:
		if changed == 1 {
			return fmt.Sprintf("Change %s %s?", one, names[0])
		}
		return fmt.Sprintf("Change %s%s?", noun(changed), list)
	case removed > 0 && added+changed+len(moves) == 0:
		if removed == 1 {
			return fmt.Sprintf("Remove %s %s?", one, names[0])
		}
		return fmt.Sprintf("Remove %s%s?", noun(removed), list)
	}
	var parts []string
	for _, p := range []struct {
		n    int
		verb string
	}{{added, "add"}, {changed, "change"}, {len(moves), "move"}, {removed, "remove"}} {
		if p.n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", p.verb, p.n))
		}
	}
	return fmt.Sprintf("Change your %s: %s?", many, strings.Join(parts, ", "))
}

// shortName is a file as a card names it: a memory's file name, a skill's
// folder and file, a settings file under ~.
func shortName(area Area, p string) string {
	switch area {
	case AreaMemory:
		return filepath.Base(p)
	case AreaSkill:
		return filepath.Join(filepath.Base(filepath.Dir(p)), filepath.Base(p))
	}
	return tilde(p)
}

// goWords say what Do it does, from the operations.
func goWords(ops []FileOp, moves []moveRef) string {
	added, changed, removed := counts(ops, moves)
	var parts []string
	for _, p := range []struct {
		n          int
		one, other string
	}{{added, "adds 1 file", "adds %d files"}, {changed, "changes 1 file", "changes %d files"}, {len(moves), "moves 1 file", "moves %d files"}, {removed, "removes 1 file", "removes %d files"}} {
		if p.n == 1 {
			parts = append(parts, p.one)
		} else if p.n > 1 {
			parts = append(parts, fmt.Sprintf(p.other, p.n))
		}
	}
	s := "ox " + strings.Join(parts, ", ") + ", exactly as under Details. Nothing else changes."
	if len(moves) > 0 && added+changed+removed == 0 {
		s = "ox " + strings.Join(parts, ", ") + ". Nothing inside them changes."
	}
	return s
}

// detailOf is the exact change, as Details shows it.
func detailOf(area Area, ops []FileOp, moves []moveRef) (string, error) {
	var b strings.Builder
	moved := map[string]bool{}
	for _, mv := range moves {
		moved[mv.from], moved[mv.to] = true, true
		fmt.Fprintf(&b, "move %s\n  → %s\n", tilde(mv.from), tilde(mv.to))
	}
	for _, o := range ops {
		if moved[o.Path] {
			continue
		}
		switch {
		case o.Before == nil:
			fmt.Fprintf(&b, "add %s\n%s\n", tilde(o.Path), prefixLines(*o.After, "  + "))
		case o.After == nil:
			fmt.Fprintf(&b, "remove %s\n%s\n", tilde(o.Path), prefixLines(*o.Before, "  - "))
		default:
			fmt.Fprintf(&b, "change %s\n%s\n", tilde(o.Path), lineDiff(*o.Before, *o.After))
		}
	}
	// Go says "exactly as under Details": a change too big to show whole
	// doesn't go on a card.
	d := strings.TrimRight(b.String(), "\n")
	if len(d) > detailMax {
		return "", fmt.Errorf("the change is too big to show whole on one card (%d KB): split it", len(d)>>10)
	}
	return d, nil
}

// detailMax is the most a card's Details shows.
const detailMax = 38000

func prefixLines(s, p string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = p + l
	}
	return strings.Join(lines, "\n")
}

// lineDiff shows the lines a change takes out (-) and puts in (+), with
// the line before each run of changes for where it is.
func lineDiff(a, b string) string {
	x := strings.Split(strings.TrimRight(a, "\n"), "\n")
	y := strings.Split(strings.TrimRight(b, "\n"), "\n")
	if len(x)*len(y) > 4_000_000 {
		return prefixLines(a, "  - ") + "\n" + prefixLines(b, "  + ")
	}
	// longest common subsequence, by table
	n, mm := len(x), len(y)
	t := make([][]int32, n+1)
	for i := range t {
		t[i] = make([]int32, mm+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := mm - 1; j >= 0; j-- {
			if x[i] == y[j] {
				t[i][j] = t[i+1][j+1] + 1
			} else {
				t[i][j] = max(t[i+1][j], t[i][j+1])
			}
		}
	}
	var out []string
	i, j := 0, 0
	last := ""
	shown := false
	for i < n || j < mm {
		switch {
		case i < n && j < mm && x[i] == y[j]:
			last, shown = x[i], false
			i++
			j++
		case i < n && (j == mm || t[i+1][j] >= t[i][j+1]):
			if !shown && last != "" {
				out = append(out, "    "+last)
			}
			shown = true
			out = append(out, "  - "+x[i])
			i++
		default:
			if !shown && last != "" {
				out = append(out, "    "+last)
			}
			shown = true
			out = append(out, "  + "+y[j])
			j++
		}
	}
	return strings.Join(out, "\n")
}

// ---- memory ----

type memoryIn struct {
	Name        string `json:"name" jsonschema:"a short kebab-case slug, like plan-before-changes"`
	Type        string `json:"type" jsonschema:"user, feedback, project or reference"`
	Title       string `json:"title" jsonschema:"the memory's title in MEMORY.md"`
	Description string `json:"description" jsonschema:"one line used to decide relevance"`
	Body        string `json:"body" jsonschema:"the memory itself"`
	Hook        string `json:"hook" jsonschema:"the short hook after the title in MEMORY.md"`
}

var (
	memorySlug  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	memoryTypes = []string{"user", "feedback", "project", "reference"}
)

func (m *Manager) toolMemory(_ context.Context, chat Meta, in memoryIn) (string, error) {
	if !memorySlug.MatchString(in.Name) {
		return "", errors.New("name is a kebab-case slug: lowercase letters, digits and dashes")
	}
	if !slices.Contains(memoryTypes, in.Type) {
		return "", errors.New("type is user, feedback, project or reference")
	}
	title, err := need("the title", in.Title, 80)
	if err != nil {
		return "", err
	}
	desc, err := need("the description", in.Description, 300)
	if err != nil {
		return "", err
	}
	hook, err := need("the hook", in.Hook, 200)
	if err != nil {
		return "", err
	}
	body := strings.TrimSpace(in.Body)
	if body == "" || len(body) > 8000 {
		return "", errors.New("give the memory's body, under 8000 characters")
	}
	r := m.roots()
	file := in.Type + "_" + strings.ReplaceAll(in.Name, "-", "_") + ".md"
	path, err := r.resolve(AreaMemory, filepath.Join(r.Memory, file))
	if err != nil {
		return "", err
	}
	if there, _ := readOp(path); there != nil {
		return "", fmt.Errorf("%s is already a memory: change it with %s", file, toolChange)
	}
	index, err := r.resolve(AreaMemory, filepath.Join(r.Memory, "MEMORY.md"))
	if err != nil {
		return "", err
	}
	content := fmt.Sprintf("---\nname: %s\ndescription: %s\nmetadata:\n  type: %s\n---\n\n%s\n", in.Name, yamlString(desc), in.Type, body)
	if err := checkContent(AreaMemory, path, content); err != nil {
		return "", err
	}
	before, err := readOp(index)
	if err != nil {
		return "", err
	}
	after := ""
	if before != nil {
		after = *before
		if after != "" && !strings.HasSuffix(after, "\n") {
			after += "\n"
		}
	}
	after += fmt.Sprintf("- [%s](%s) — %s\n", title, file, hook)
	ops := []FileOp{{Path: path, After: &content}, {Path: index, Before: before, After: &after}}
	line := "Saved a memory: " + title
	if m.cfg.MemoryAsk {
		return m.askChange(chat, AreaMemory, "save a memory: "+title, ops, nil, ActMemory, line)
	}
	now := m.cfg.Now()
	if err := applyFiles(r, AreaMemory, ops, true); err != nil {
		return "", err
	}
	a, err := addAct(m.Home(), Act{Chat: chat.ID, Kind: ActMemory, Line: line, State: ActDone, Area: AreaMemory, Files: ops, Done: now.UTC()}, now)
	if err != nil {
		_ = applyFiles(r, AreaMemory, ops, false)
		return "", err
	}
	m.log(chat.ID, Event{Kind: KindAct, ID: a.ID, Text: line})
	return fmt.Sprintf("Saved %s and its line in MEMORY.md (%s). Undo is on the ✓ line.", file, a.ID), nil
}

// yamlString quotes a frontmatter value when YAML would read it as
// something else.
func yamlString(s string) string {
	if strings.ContainsAny(s, ":#'\"{}[],&*!|>%@`") || strings.HasPrefix(s, "-") || strings.HasPrefix(s, "?") {
		b, _ := json.Marshal(s)
		return string(b)
	}
	return s
}

// ---- asks and cards ----

type askIDIn struct {
	ID  string `json:"id" jsonschema:"the ask's id (review:backend#12, memory) or the card's (c12)"`
	Why string `json:"why,omitempty" jsonschema:"why, in a few words"`
}

// openCardFor is the open card an id names: a card's own id, or the card an ask
// became.
func openCardFor(home, id string) (cards.Card, bool) {
	all, _ := cards.Load(home)
	for _, c := range all {
		if c.ID == id || c.Source == cards.SourceAsk+id {
			if c.State == cards.Open {
				return c, true
			}
		}
	}
	return cards.Card{}, false
}

// hideable refuses the cards Drover may not snooze or drop: a run's wait,
// which only his answer or a stop settles, and a Merge, which stays until
// he merges or closes the PR.
func hideable(c cards.Card, found bool) error {
	switch {
	case !found:
		return nil
	case strings.HasPrefix(c.Source, cards.SourceEngine):
		return errors.New("that's the engine's card: answer it, or stop its run")
	case c.Kind == cards.Merge:
		return errors.New("a Merge card stays until he merges or closes the PR")
	}
	return nil
}

func (m *Manager) toolSnooze(_ context.Context, chat Meta, in askIDIn) (string, error) {
	home := m.Home()
	now := m.cfg.Now()
	id := strings.TrimSpace(in.ID)
	c, found := openCardFor(home, id)
	ask := ""
	switch {
	case cards.ValidID(id):
		if !found {
			return "", fmt.Errorf("card %s isn't open", id)
		}
	case asks.ValidID(id):
		ask = id
	default:
		return "", fmt.Errorf("%q isn't an ask's or a card's id", id)
	}
	if err := hideable(c, found); err != nil {
		return "", err
	}
	if found && strings.HasPrefix(c.Source, cards.SourceAsk) {
		ask = strings.TrimPrefix(c.Source, cards.SourceAsk)
	}
	what := id
	if found {
		if _, err := cards.Snooze(home, c.ID, now.Add(cards.SnoozeFor), now); err != nil {
			return "", err
		}
		what = c.Question
	}
	if ask != "" {
		if err := asks.Act(home, asks.DoSnooze, []string{ask}, "", now); err != nil {
			return "", err
		}
	}
	line := fmt.Sprintf("Snoozed %q until %s", clipRunes(what, 80), now.Add(cards.SnoozeFor).Format("15:04 tomorrow"))
	a, err := addAct(home, Act{Chat: chat.ID, Kind: ActSnooze, Line: line, State: ActDone, Ask: ask, CardID: c.ID, Done: now.UTC()}, now)
	if err != nil {
		return "", err
	}
	m.log(chat.ID, Event{Kind: KindAct, ID: a.ID, Text: line})
	return line + ". Undo is on the ✓ line.", nil
}

func (m *Manager) toolDrop(_ context.Context, chat Meta, in askIDIn) (string, error) {
	home := m.Home()
	now := m.cfg.Now()
	id := strings.TrimSpace(in.ID)
	why, err := need("why", in.Why, 200)
	if err != nil {
		return "", err
	}
	c, found := openCardFor(home, id)
	if cards.ValidID(id) && !found {
		return "", fmt.Errorf("card %s isn't open", id)
	}
	if !cards.ValidID(id) && !asks.ValidID(id) {
		return "", fmt.Errorf("%q isn't an ask's or a card's id", id)
	}
	if err := hideable(c, found); err != nil {
		return "", err
	}
	what := id
	if found {
		what = c.Question
	}
	act := Act{Chat: chat.ID, Kind: ActDrop, Line: fmt.Sprintf("Dropped %q: %s", clipRunes(what, 80), why), State: ActDone}
	switch {
	case found && !strings.HasPrefix(c.Source, cards.SourceAsk):
		reason := "Drover dropped it: " + why
		if _, err := cards.Withdraw(home, c.ID, reason, now); err != nil {
			return "", err
		}
		act.CardID, act.Why = c.ID, oneLine(reason)
	default:
		ask := id
		if found {
			ask = strings.TrimPrefix(c.Source, cards.SourceAsk)
		}
		if err := asks.Act(home, asks.DoDrop, []string{ask}, why, now); err != nil {
			return "", err
		}
		act.Ask = ask
	}
	act.Done = now.UTC()
	a, err := addAct(home, act, now)
	if err != nil {
		return "", err
	}
	m.log(chat.ID, Event{Kind: KindAct, ID: a.ID, Text: a.Line})
	return a.Line + ". Undo is on the ✓ line.", nil
}

// ---- task and decision ----

type taskIn struct {
	Title    string   `json:"title" jsonschema:"the task, in a line"`
	Tags     []string `json:"tags,omitempty" jsonschema:"tags like finding, ox (at most 6)"`
	Priority int      `json:"priority,omitempty" jsonschema:"1 (highest) to 5; 3 when left out"`
	Body     string   `json:"body,omitempty" jsonschema:"what, where, why, how to pick it up"`
}

var tagName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}$`)

func (m *Manager) toolTask(_ context.Context, chat Meta, in taskIn) (string, error) {
	if m.cfg.Tasks == nil {
		return "", errors.New("yoke isn't reachable here")
	}
	title, err := need("the title", in.Title, lineMax)
	if err != nil {
		return "", err
	}
	if len(in.Tags) > 6 {
		return "", errors.New("give at most 6 tags")
	}
	for _, t := range in.Tags {
		if !tagName.MatchString(t) {
			return "", fmt.Errorf("tag %q: lowercase letters, digits and dashes", t)
		}
	}
	p := in.Priority
	if p == 0 {
		p = 3
	}
	if p < 1 || p > 5 {
		return "", errors.New("priority is 1 to 5")
	}
	body := strings.TrimSpace(in.Body)
	if len(body) > 4000 {
		return "", errors.New("keep the body under 4000 characters")
	}
	n, err := m.cfg.Tasks.Add(title, in.Tags, p, body)
	if err != nil {
		return "", err
	}
	now := m.cfg.Now()
	line := fmt.Sprintf("Added task #%d: %s", n, title)
	a, err := addAct(m.Home(), Act{Chat: chat.ID, Kind: ActTask, Line: line, State: ActDone, Task: n, Done: now.UTC()}, now)
	if err != nil {
		return "", err
	}
	m.log(chat.ID, Event{Kind: KindAct, ID: a.ID, Text: line})
	return line + ". Undo is on the ✓ line.", nil
}

type decisionIn struct {
	Decided string `json:"decided" jsonschema:"what was decided"`
	Over    string `json:"over" jsonschema:"what it was chosen over"`
	Why     string `json:"why" jsonschema:"why"`
	Track   string `json:"track,omitempty" jsonschema:"the track's short name, if one"`
}

var trackLabel = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

func (m *Manager) toolDecision(_ context.Context, chat Meta, in decisionIn) (string, error) {
	decided, err := need("decided", in.Decided, 400)
	if err != nil {
		return "", err
	}
	over, err := need("over", in.Over, 400)
	if err != nil {
		return "", err
	}
	why, err := need("why", in.Why, 400)
	if err != nil {
		return "", err
	}
	if in.Track != "" && !trackLabel.MatchString(in.Track) {
		return "", fmt.Errorf("track %q isn't a track's short name", in.Track)
	}
	home := m.Home()
	now := m.cfg.Now()
	track := in.Track
	if track == "" {
		track = chat.OnTrack()
	}
	e := journal.Entry{At: now, Kind: journal.Decision, Track: track, Thread: "Drover", Fields: []journal.Field{{Key: "Decided", Value: decided}, {Key: "Over", Value: over}, {Key: "Why", Value: why}}}
	_, statErr := os.Stat(journal.Path(home, now))
	path, err := journal.Append(home, e)
	if err != nil {
		return "", err
	}
	line := "Logged a decision in today's journal: " + clipRunes(decided, 80)
	a, err := addAct(home, Act{Chat: chat.ID, Kind: ActDecision, Line: line, State: ActDone, Journal: path, Block: journal.Format(e), Fresh: statErr != nil, Done: now.UTC()}, now)
	if err != nil {
		return "", err
	}
	m.log(chat.ID, Event{Kind: KindAct, ID: a.ID, Text: line})
	return line + ". Undo is on the ✓ line.", nil
}

// ---- crew ----

type crewIn struct {
	Title    string   `json:"title" jsonschema:"what the work does, in a line"`
	Repo     string   `json:"repo" jsonschema:"the repo: a name under ~/.ox/repos, or a full path to a git checkout"`
	EndState string   `json:"end_state" jsonschema:"what's true when it's done"`
	DoneWhen string   `json:"done_when" jsonschema:"how he'll know: the checks that pass"`
	Brief    string   `json:"brief" jsonschema:"the brief the crew works from"`
	Agent    string   `json:"agent,omitempty" jsonschema:"claude or codex; claude when left out"`
	Steps    []string `json:"steps,omitempty" jsonschema:"the run's steps, in order: code and tests only, never a commit, push or PR"`
	Goal     string   `json:"goal,omitempty" jsonschema:"add a run to this goal (g3) instead of starting a new one"`
}

var repoName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)

// trackFor is the track a plan goes under: a track chat's own; in
// Drover's chat, the one Drover names, if any.
func trackFor(chat Meta, named string) (string, error) {
	named = strings.TrimSpace(named)
	if own := chat.OnTrack(); own != "" {
		if named != "" && named != own {
			return "", fmt.Errorf("this is the %s track's chat, so its plans go under %s. If the work belongs to another track, tell him so", own, own)
		}
		return own, nil
	}
	if named == "" {
		return "", nil
	}
	if !trackLabel.MatchString(named) {
		return "", fmt.Errorf("track %q isn't a track's short name", named)
	}
	return named, nil
}

func (m *Manager) toolCrew(_ context.Context, chat Meta, in crewIn) (string, error) {
	e := m.eng()
	if e == nil {
		return "", errors.New("goals don't run here")
	}
	title, err := need("the title", in.Title, titleMax)
	if err != nil {
		return "", err
	}
	if in.Goal != "" {
		if !goals.ValidID(in.Goal) {
			return "", fmt.Errorf("%q isn't a goal's id", in.Goal)
		}
		r, err := e.StartRun(in.Goal, goals.RunSpec{Title: title, Brief: in.Brief, Steps: in.Steps, Agent: in.Agent})
		if err != nil {
			return "", err
		}
		m.log(chat.ID, Event{Kind: KindAct, Text: fmt.Sprintf("Added run %s to goal %s: %s. It waits on its Start card.", r.ID, in.Goal, title)})
		return fmt.Sprintf("Run %s waits on its Start card. Nothing runs before his Go.", r.ID), nil
	}
	repo, err := m.repoPath(in.Repo)
	if err != nil {
		return "", err
	}
	g, err := e.NewGoal(goals.Goal{Track: chat.OnTrack(), Title: title, EndState: in.EndState, DoneWhen: in.DoneWhen, Brief: in.Brief, Repo: repo, Agent: in.Agent}, []goals.RunSpec{{Title: title, Steps: in.Steps}})
	if err != nil {
		return "", err
	}
	m.log(chat.ID, Event{Kind: KindCard, ID: g.Card, Text: "Crew"})
	return fmt.Sprintf("Goal %s's Start card %s is up: the repo, done when, and a PR back. Nothing runs before his Go; he can change the brief first. End your turn unless other steps don't wait on it.", g.ID, g.Card), nil
}

// ---- quick ----

type quickIn struct {
	Text    string `json:"text" jsonschema:"his one line, as he wrote it"`
	Repo    string `json:"repo" jsonschema:"the repo: a name under ~/.ox/repos, or a full path to a git checkout"`
	Track   string `json:"track,omitempty" jsonschema:"the track he picked or named; leave out when he didn't"`
	Closest string `json:"closest,omitempty" jsonschema:"your guess at the closest track, used only when no track's match words fit the line or repo"`
	Agent   string `json:"agent,omitempty" jsonschema:"claude or codex; claude when left out"`
}

// toolQuick starts his one line as a quick. ox picks the track (a track's
// chat's own, else the one he named, else by the tracks' words): Drover
// never asks him which.
func (m *Manager) toolQuick(_ context.Context, chat Meta, in quickIn) (string, error) {
	e := m.eng()
	if e == nil {
		return "", errors.New("goals don't run here")
	}
	if strings.TrimSpace(in.Text) == "" {
		return "", errors.New("give his line")
	}
	repo, err := m.repoPath(in.Repo)
	if err != nil {
		return "", err
	}
	named, err := trackFor(chat, m.trackLabel(in.Track))
	if err != nil {
		return "", err
	}
	if named != "" {
		if _, err := m.findTrack(named); err != nil {
			return "", err
		}
	}
	g, err := e.NewQuick(goals.QuickAsk{Line: in.Text, Repo: repo, Agent: in.Agent, Track: named, Closest: m.trackLabel(in.Closest)})
	if err != nil {
		return "", err
	}
	on := "no track"
	if tr, err := m.findTrack(g.Track); err == nil {
		on = tr.Name
	}
	m.log(chat.ID, Event{Kind: KindQuick, ID: g.ID, Text: fmt.Sprintf("Quick %s on %s: %s", g.ID, on, clipRunes(g.Title, 80))})
	if !g.Approved.IsZero() {
		return fmt.Sprintf("Quick %s is on %s and started: %s tells him after. Its PR comes back with a Merge card. Tell him in a line; he can change the track on its page.", g.ID, on, on), nil
	}
	m.log(chat.ID, Event{Kind: KindCard, ID: g.Card, Text: "Quick"})
	return fmt.Sprintf("Quick %s is on %s. Its Start card %s is up, as %s's level says. Tell him in a line; he can change the track on its page. End your turn unless other steps don't wait on it.", g.ID, on, g.Card, on), nil
}

// trackLabel is a track's label from its label or name, or s as given.
func (m *Manager) trackLabel(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if tr, err := m.findTrack(s); err == nil {
		return tr.Label
	}
	return s
}

// repoPath is a repo a tool names: a name under ~/.ox/repos, or a full
// path to a git checkout.
func (m *Manager) repoPath(in string) (string, error) {
	repo := strings.TrimSpace(in)
	if repoName.MatchString(repo) {
		repo = filepath.Join(m.Home(), "repos", repo)
	}
	if !filepath.IsAbs(repo) {
		return "", fmt.Errorf("repo %q: a name under ~/.ox/repos or a full path", in)
	}
	repo = filepath.Clean(repo)
	if fi, err := os.Stat(filepath.Join(repo, ".git")); err != nil || fi == nil {
		return "", fmt.Errorf("%s isn't a git checkout", tilde(repo))
	}
	return repo, nil
}

// ---- stops ----

type callIn struct {
	Tool  string         `json:"tool" jsonschema:"the tool that does it: an MCP tool's full name, or Bash"`
	Input map[string]any `json:"input" jsonschema:"that tool's exact input"`
}

type sendIn struct {
	To   string `json:"to" jsonschema:"where it goes, as he'd say it: #backend, Neeraj's DM, backend#7090"`
	Text string `json:"text" jsonschema:"the exact text that goes out"`
	Why  string `json:"why,omitempty" jsonschema:"why send it"`
	Pick string `json:"pick,omitempty" jsonschema:"your pick, if any"`
	Undo string `json:"undo,omitempty" jsonschema:"how it could be undone, if it can"`
	Call callIn `json:"call" jsonschema:"the exact call that sends it"`
}

type deleteIn struct {
	What  string   `json:"what" jsonschema:"what goes, in a few words: 14 finished worktrees (3.2 GB)"`
	Items []string `json:"items,omitempty" jsonschema:"each thing that goes (at most 50)"`
	Why   string   `json:"why" jsonschema:"why it's safe to delete"`
	Call  callIn   `json:"call" jsonschema:"the exact call that deletes them"`
}

// checkCall refuses a call no Go may cover: ox's own tools, file edits,
// or anything that isn't Bash or an MCP tool. A Bash call carries only its
// command (and the description and timeout Claude adds): nothing else Go
// would cover unseen.
func checkCall(c callIn) (*ExactCall, error) {
	tool := strings.TrimSpace(c.Tool)
	switch {
	case tool == "Bash":
		cmd, _ := c.Input["command"].(string)
		if strings.TrimSpace(cmd) == "" {
			return nil, errors.New("a Bash call needs its command")
		}
		for k := range c.Input {
			if k != "command" && k != "description" && k != "timeout" {
				return nil, fmt.Errorf("a Bash call on a card carries only its command, not %q", k)
			}
		}
	case strings.HasPrefix(tool, "mcp__ox__"):
		return nil, errors.New("ox's own tools don't go on a card")
	case strings.HasPrefix(tool, "mcp__") && len(tool) < 200:
	default:
		return nil, errors.New("the call is Bash or an MCP tool, by its full name")
	}
	in, err := json.Marshal(callInput(tool, c.Input))
	if err != nil || len(in) > 20000 {
		return nil, errors.New("the call's input is too big for a card")
	}
	return &ExactCall{Tool: tool, Input: in}, nil
}

// callInput is the part of a call's input Go covers: all of it, but a
// Bash call's description, which Claude writes fresh each time.
func callInput(tool string, in map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range in {
		if tool == "Bash" && (k == "description" || k == "timeout") {
			continue
		}
		out[k] = v
	}
	return out
}

// bashSend is the one shape a Bash send may take: a comment on a PR or an
// issue with gh, the text in single quotes, so nothing else runs beside
// it. Anything else sends through an MCP tool.
var bashSend = regexp.MustCompile(`^gh (pr|issue) comment ([0-9]{1,9})( --repo ([A-Za-z0-9_.-]{1,100}/[A-Za-z0-9_.-]{1,100}))? --body '([^']*)'$`)

// bashDelete is a delete Go may cover: one plain command from a short
// list, with no shell syntax that could run anything beside it.
var (
	bashDelete  = regexp.MustCompile(`^(rm|rmdir|trash|git worktree remove|git branch -[dD]|git push [A-Za-z0-9_.-]{1,40} --delete) [A-Za-z0-9_./~@+=:,-][A-Za-z0-9_./~@+=:, -]{0,440}$`)
	shellSyntax = regexp.MustCompile(`[;&|$<>(){}\\*?!#'"\n\r` + "`]")
)

const bashDeleteMax = 450

// target is a call's input as a card shows where it goes: each field but
// the text, in a line ox writes.
func target(in map[string]any, skip string) string {
	keys := make([]string, 0, len(in))
	for k := range in {
		if k != skip {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	var parts []string
	for _, k := range keys {
		var v string
		switch x := in[k].(type) {
		case string:
			v = oneLine(x)
		case float64, bool:
			v = fmt.Sprint(x)
		default:
			b, _ := json.Marshal(x)
			v = string(b)
		}
		if r := []rune(v); len(r) > 60 {
			v = string(r[:59]) + "…"
		}
		parts = append(parts, k+": "+v)
	}
	out := strings.Join(parts, ", ")
	if r := []rune(out); len(r) > 240 {
		out = string(r[:239]) + "…"
	}
	return out
}

func (m *Manager) toolSend(_ context.Context, chat Meta, in sendIn) (string, error) {
	to, err := need("where it goes", in.To, lineMax)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(in.Text) == "" {
		return "", errors.New("give the exact text")
	}
	why, err := optional("why", in.Why, whyMax)
	if err != nil {
		return "", err
	}
	pick, err := optional("the pick", in.Pick, whyMax)
	if err != nil {
		return "", err
	}
	undo, err := optional("the undo", in.Undo, whyMax)
	if err != nil {
		return "", err
	}
	call, err := checkCall(in.Call)
	if err != nil {
		return "", err
	}
	// Where it goes and the text on the card come from the call itself,
	// never from Drover's words.
	var q, gw string
	if call.Tool == "Bash" {
		cmd, _ := in.Call.Input["command"].(string)
		g := bashSend.FindStringSubmatch(strings.TrimSpace(cmd))
		if g == nil || g[5] != in.Text {
			return "", errors.New("a Bash send is only gh pr comment <n> [--repo owner/name] --body '<the exact text>', with no single quote in the text; anything else sends through an MCP tool")
		}
		where := "PR " + g[2]
		if g[1] == "issue" {
			where = "issue " + g[2]
		}
		if g[4] != "" {
			where = g[4] + "#" + g[2]
		}
		q = "Comment this as you on " + where + "?"
		gw = "Runs exactly this, once, within the hour: " + strings.TrimSpace(cmd)
	} else {
		var input map[string]any
		_ = json.Unmarshal(call.Input, &input)
		for k, v := range input {
			if s, ok := v.(string); ok && s == in.Text {
				call.TextKey = k
			}
		}
		if call.TextKey == "" {
			return "", errors.New("no field of the call's input is exactly the text")
		}
		dest := target(input, call.TextKey)
		q = "Send this as you, through " + toolName(call.Tool) + "?"
		gw = "Sends exactly this text, once, within the hour, through " + toolName(call.Tool)
		if dest != "" {
			q = "Send this as you, through " + toolName(call.Tool) + " (" + dest + ")?"
			gw += " (" + dest + ")"
		}
		gw += ". Editing the text after Go takes the Go back."
	}
	// Drover's own words on the card are marked as Drover's.
	note := "Drover says it goes to " + to + "."
	if why != "" {
		note += " Why: " + why
	}
	u := "ox can't take it back once it's out."
	if undo != "" {
		u += " Drover says: " + undo
	}
	return m.askStop(chat, ActSend, "Let the send through, once, as you said Go: "+clipRunes(q, 200), call, cards.Card{
		Kind: cards.Send, Question: q, Text: in.Text, Pick: pick, Note: note, Fixed: call.TextKey == "",
		Go:     gw,
		Undo:   u,
		Detail: callDetail(call),
	})
}

func (m *Manager) toolDelete(_ context.Context, chat Meta, in deleteIn) (string, error) {
	what, err := need("what goes", in.What, lineMax)
	if err != nil {
		return "", err
	}
	why, err := need("why", in.Why, whyMax)
	if err != nil {
		return "", err
	}
	if len(in.Items) > 50 {
		return "", errors.New("give at most 50 items")
	}
	call, err := checkCall(in.Call)
	if err != nil {
		return "", err
	}
	var q, gw string
	if call.Tool == "Bash" {
		cmd, _ := in.Call.Input["command"].(string)
		cmd = strings.TrimSpace(cmd)
		if len(cmd) > bashDeleteMax || shellSyntax.MatchString(cmd) || !bashDelete.MatchString(cmd) {
			return "", fmt.Errorf("a Bash delete is one plain command under %d characters: rm, rmdir, trash, git worktree remove, git branch -d|-D or git push <remote> --delete, with paths and no quotes, globs, pipes or ; (split it, or use an MCP tool)", bashDeleteMax)
		}
		q = "Delete with this command, once?"
		gw = "Runs exactly this, once, within the hour: " + cmd
	} else {
		var input map[string]any
		_ = json.Unmarshal(call.Input, &input)
		q = "Delete through " + toolName(call.Tool) + "?"
		if dest := target(input, ""); dest != "" {
			q = "Delete through " + toolName(call.Tool) + " (" + dest + ")?"
		}
		gw = "Runs exactly the call under Details, once, within the hour."
	}
	var b strings.Builder
	for _, it := range in.Items {
		it = oneLine(it)
		if it == "" || len([]rune(it)) > 300 {
			return "", errors.New("each item is one line under 300 characters")
		}
		b.WriteString("- " + it + "\n")
	}
	b.WriteString("\n" + callDetail(call))
	return m.askStop(chat, ActDelete, "Let the delete through, once, as you said Go: "+clipRunes(q, 200), call, cards.Card{
		Kind: cards.Delete, Question: q, Note: "Drover says it deletes " + what + ". Why: " + why,
		Go:     gw,
		Undo:   "None. That's why it asks.",
		Detail: b.String(),
	})
}

// callDetail is a call as Details shows it: all of what Go covers.
func callDetail(c *ExactCall) string {
	var in map[string]any
	_ = json.Unmarshal(c.Input, &in)
	if c.Tool == "Bash" {
		cmd, _ := in["command"].(string)
		return "Bash\n" + cmd
	}
	pretty, _ := json.MarshalIndent(in, "", "  ")
	return toolName(c.Tool) + "\n" + string(pretty)
}

// askStop raises a Send or Delete card whose Go lets its one call through.
func (m *Manager) askStop(chat Meta, kind ActKind, line string, call *ExactCall, c cards.Card) (string, error) {
	home := m.Home()
	now := m.cfg.Now()
	a, err := addAct(home, Act{Chat: chat.ID, Kind: kind, Line: line, State: ActPending, Call: call}, now)
	if err != nil {
		return "", err
	}
	c.Source = cards.SourceDrover + chat.ID
	c, err = cards.Add(home, c, now)
	if err != nil {
		_, _ = updateAct(home, a.ID, now, func(a *Act) error { a.State, a.Err = ActFailed, err.Error(); return nil })
		return "", err
	}
	_, _ = updateAct(home, a.ID, now, func(a *Act) error { a.Card = c.ID; return nil })
	m.log(chat.ID, Event{Kind: KindCard, ID: c.ID, Text: string(c.Kind)})
	again := ""
	if kind == ActSend && call != nil && call.Tool == "Bash" {
		again = " (and the same send again within the hour, if it has to retry)"
	}
	return fmt.Sprintf("Card %s asks him. On Go, ox lets exactly that call through once%s, with the text on the card; his answer comes back as his next message. Make the call then, unchanged. End your turn now.", c.ID, again), nil
}

type mergeIn struct {
	Question string `json:"question" jsonschema:"Merge backend#12 into main?"`
	Link     string `json:"link" jsonschema:"the PR's GitHub link"`
	Pick     string `json:"pick,omitempty" jsonschema:"your pick and why: CI green, fresh check passed"`
}

var prLink = regexp.MustCompile(`^https://github\.com/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/pull/[0-9]{1,9}$`)

func (m *Manager) toolMerge(_ context.Context, chat Meta, in mergeIn) (string, error) {
	q, err := need("the question", in.Question, 300)
	if err != nil {
		return "", err
	}
	if !prLink.MatchString(strings.TrimSpace(in.Link)) {
		return "", errors.New("link is a GitHub PR: https://github.com/<owner>/<repo>/pull/<n>")
	}
	pick, err := optional("the pick", in.Pick, whyMax)
	if err != nil {
		return "", err
	}
	return m.raise(chat, cards.Card{Kind: cards.Merge, Question: q, Link: strings.TrimSpace(in.Link), Pick: pick,
		Go: "Opens the PR on GitHub, where you merge. ox never merges.", Undo: "Nothing to undo until you merge."})
}

type decideIn struct {
	Question string   `json:"question" jsonschema:"the choice, as a question"`
	Options  []string `json:"options" jsonschema:"2 to 6 short options, your pick first"`
	Pick     string   `json:"pick" jsonschema:"your pick and why"`
	Go       string   `json:"go" jsonschema:"what happens on your pick"`
	Undo     string   `json:"undo" jsonschema:"how to undo it"`
}

func (m *Manager) toolCall(_ context.Context, chat Meta, in decideIn) (string, error) {
	q, err := need("the question", in.Question, 300)
	if err != nil {
		return "", err
	}
	if len(in.Options) < 2 || len(in.Options) > 6 {
		return "", errors.New("give 2 to 6 options")
	}
	pick, err := need("your pick", in.Pick, whyMax)
	if err != nil {
		return "", err
	}
	gw, err := need("what Go does", in.Go, whyMax)
	if err != nil {
		return "", err
	}
	undo, err := need("the undo", in.Undo, whyMax)
	if err != nil {
		return "", err
	}
	return m.raise(chat, cards.Card{Kind: cards.Call, Question: q, Options: in.Options, Pick: pick, Go: gw, Undo: undo})
}

type askIn struct {
	Question string   `json:"question" jsonschema:"what only he knows, as a question"`
	Options  []string `json:"options,omitempty" jsonschema:"up to 6 short answers; leave out for a typed answer"`
	Why      string   `json:"why" jsonschema:"why you can't go on without it"`
}

func (m *Manager) toolAsk(_ context.Context, chat Meta, in askIn) (string, error) {
	q, err := need("the question", in.Question, 300)
	if err != nil {
		return "", err
	}
	why, err := need("why", in.Why, whyMax)
	if err != nil {
		return "", err
	}
	if len(in.Options) > 6 {
		return "", errors.New("give at most 6 options")
	}
	return m.raise(chat, cards.Card{Kind: cards.Fact, Question: q, Options: in.Options, Note: "Why: " + why})
}

// raise puts a card up for this chat; his answer comes back as a message.
// A track chat's card files under its track, from that chat.
func (m *Manager) raise(chat Meta, c cards.Card) (string, error) {
	c.Source = cards.SourceDrover + chat.ID
	if chat.OnTrack() != "" {
		c.Track = chat.OnTrack()
		if c.Where == "" {
			c.Where = m.whereOf(chat)
		}
	}
	c, err := cards.Add(m.Home(), c, m.cfg.Now())
	if err != nil {
		return "", err
	}
	m.log(chat.ID, Event{Kind: KindCard, ID: c.ID, Text: string(c.Kind)})
	return fmt.Sprintf("Card %s is up, in this chat and on Today. His answer comes back as his next message: end your turn unless other steps don't wait on it.", c.ID), nil
}

// ---- runs ----

type runIn struct {
	Run  string `json:"run" jsonschema:"the run's id: g3-2"`
	Text string `json:"text,omitempty" jsonschema:"the message"`
}

func (m *Manager) toolMessage(_ context.Context, chat Meta, in runIn) (string, error) {
	e := m.eng()
	if e == nil {
		return "", errors.New("goals don't run here")
	}
	if !goals.ValidRunID(in.Run) {
		return "", fmt.Errorf("%q isn't a run's id", in.Run)
	}
	said, err := e.DroverNote(in.Run, in.Text)
	if err != nil {
		return "", err
	}
	m.log(chat.ID, Event{Kind: KindAct, Text: "Sent run " + in.Run + " a message"})
	return said, nil
}

func (m *Manager) toolStopRun(_ context.Context, chat Meta, in runIn) (string, error) {
	e := m.eng()
	if e == nil {
		return "", errors.New("goals don't run here")
	}
	if !goals.ValidRunID(in.Run) {
		return "", fmt.Errorf("%q isn't a run's id", in.Run)
	}
	if err := e.StopRun(in.Run); err != nil {
		return "", err
	}
	m.log(chat.ID, Event{Kind: KindAct, Text: "Stopped run " + in.Run})
	return "Stopped run " + in.Run + ". Nothing merges.", nil
}

type noIn struct{}

func (m *Manager) toolStopAll(_ context.Context, chat Meta, _ noIn) (string, error) {
	e := m.eng()
	if e == nil {
		return "", errors.New("goals don't run here")
	}
	if err := e.StopEverything("drover"); err != nil {
		return "", err
	}
	line := "Stopped everything: runs pause at their next step and nothing new starts. Only your click on Today turns it back on"
	m.log(chat.ID, Event{Kind: KindAct, Text: line})
	return line + ".", nil
}

// ---- answers ----

var answerMu sync.Mutex

// Answered carries out his answer to a card a Drover chat raised, once,
// and says what goes back to the chat: a change made on Do it, a stop's
// call let through on Go, a plan started. Answering again changes nothing.
func (m *Manager) Answered(c cards.Card) string {
	answerMu.Lock()
	defer answerMu.Unlock()
	home := m.Home()
	now := m.cfg.Now()
	chat := strings.TrimPrefix(c.Source, cards.SourceDrover)
	reply := c.Reply()
	// Only his click carries a card out. He never runs ox commands, so an
	// answer from the command line came from a thread or a script.
	if !byHim(c) {
		// ox goes with Drover's pick on its own only on a plain call,
		// never on a stop, a change or a plan (cards.AlwaysAsks): Drover
		// hears it as his.
		if _, acted := ActForCard(home, c.ID); c.ByOx() && !acted && cards.AlwaysAsks(c) == "" {
			return reply
		}
		if a, ok := ActForCard(home, c.ID); ok && a.State == ActPending {
			_, _ = updateAct(home, a.ID, now, func(a *Act) error {
				a.State, a.Err = ActDeclined, "answered from the command line, not by his click"
				return nil
			})
		}
		return reply + "\n\nThis answer came from the command line, not his click, so ox carried nothing out. Raise the card again if it still needs him."
	}
	if meta, err := m.cfg.Store.Get(chat); err == nil && meta.Plan != nil && meta.Plan.Card == c.ID {
		if c.WentGo() && meta.Plan.Go.IsZero() {
			_, _ = m.cfg.Store.Update(chat, now, func(m *Meta) { m.Plan.Go = now })
			m.changed(chat)
		}
		return reply + "\n\nWork through the plan's steps in order, marking each with " + toolStep + "."
	}
	a, ok := ActForCard(home, c.ID)
	if !ok {
		return reply
	}
	switch a.Kind {
	case ActChange, ActMemory:
		if a.State != ActPending {
			return reply + "\n\n" + doneWords(a)
		}
		if !c.WentGo() {
			_, _ = updateAct(home, a.ID, now, func(a *Act) error { a.State = ActDeclined; return nil })
			return reply + "\n\nox made no change."
		}
		err := applyFiles(m.roots(), a.Area, a.Files, true)
		a, _ = updateAct(home, a.ID, now, func(a *Act) error {
			if err != nil {
				a.State, a.Err = ActFailed, err.Error()
			} else {
				a.State, a.Done = ActDone, now.UTC()
			}
			return nil
		})
		if err == nil {
			m.log(chat, Event{Kind: KindAct, ID: a.ID, Text: a.Line})
		}
		return reply + "\n\n" + doneWords(a)
	case ActSend, ActDelete:
		if a.State == ActPending && c.WentGo() {
			a, _ = updateAct(home, a.ID, now, func(a *Act) error {
				if a.Call != nil && a.Call.TextKey != "" {
					var in map[string]any
					if json.Unmarshal(a.Call.Input, &in) == nil {
						in[a.Call.TextKey] = c.Text
						a.Call.Input, _ = json.Marshal(in)
					}
				}
				a.State = ActGo
				return nil
			})
			again := ""
			if a.Kind == ActSend && a.Call != nil && a.Call.Tool == "Bash" {
				again = " (a retry of the same send, too)"
			}
			return reply + "\n\nox lets exactly this call through once, within the hour" + again + ", and nothing else:\n\n" + callDetail(a.Call)
		}
		if a.State == ActPending {
			_, _ = updateAct(home, a.ID, now, func(a *Act) error { a.State = ActDeclined; return nil })
		}
	}
	return reply
}

func doneWords(a Act) string {
	switch a.State {
	case ActDone:
		return "ox made the change: " + a.Line + ". Undo is on the ✓ line in the chat."
	case ActFailed:
		return "ox couldn't make the change: " + a.Err
	case ActUndone:
		return "He undid it since."
	}
	return "ox made no change."
}

// Undo puts back what an act did, and says so in its chat. A file someone
// changed since is left alone, and nothing is written where the act
// itself couldn't write.
func (m *Manager) Undo(id string) (Act, error) {
	answerMu.Lock()
	defer answerMu.Unlock()
	home := m.Home()
	now := m.cfg.Now()
	a, err := GetAct(home, id)
	if err != nil {
		return Act{}, err
	}
	if !a.Undoable() {
		return a, fmt.Errorf("%s can't be undone now", a.Line)
	}
	switch a.Kind {
	case ActChange, ActMemory:
		err = applyFiles(m.roots(), a.Area, a.Files, false)
	case ActSnooze:
		if a.CardID != "" {
			if _, e := cards.Snooze(home, a.CardID, now, now); e != nil {
				var taken *cards.Taken
				if !errors.As(e, &taken) {
					err = e
				}
			}
		}
		if err == nil && a.Ask != "" {
			err = asks.Act(home, asks.DoUnsnooze, []string{a.Ask}, "", now)
		}
	case ActDrop:
		if a.CardID != "" {
			_, err = cards.Restore(home, a.CardID, a.Why, now)
		} else {
			err = asks.Act(home, asks.DoUndrop, []string{a.Ask}, "", now)
		}
	case ActTask:
		if m.cfg.Tasks == nil {
			err = errors.New("yoke isn't reachable here")
		} else {
			err = m.cfg.Tasks.Drop(a.Task)
		}
	case ActDecision:
		if filepath.Dir(a.Journal) != journal.Dir(home) {
			err = errors.New("that entry isn't in ox's journal")
		} else {
			err = removeBlock(a.Journal, a.Block, a.Fresh)
		}
	case ActStatus:
		if m.cfg.Yoke == nil {
			err = errors.New("yoke isn't reachable here")
		} else {
			err = m.cfg.Yoke.SetStatus(a.Task, a.Was)
		}
	case ActLedger:
		err = undoLedger(home, a.Files)
	case ActAllow:
		err = forget(home, a.Allowed)
	case ActTrackNote:
		err = applyFiles(m.roots(), AreaNote, a.Files, false)
	case ActMove:
		if e := m.eng(); e == nil {
			err = errors.New("goals don't run here")
		} else {
			_, err = e.MoveGoal(a.Goal, a.FromTrack)
		}
	}
	if err != nil {
		return a, err
	}
	a, err = updateAct(home, id, now, func(a *Act) error { a.State, a.Undone = ActUndone, now.UTC(); return nil })
	if err != nil {
		return a, err
	}
	m.log(a.Chat, Event{Kind: KindUndone, ID: a.ID})
	line := a.Line
	_, _ = m.cfg.Store.Update(a.Chat, now, func(c *Meta) { c.Undid = append(c.Undid, line) })
	m.changed(a.Chat)
	return a, nil
}

// undidNote tells Drover what he undid since its last message.
func undidNote(undid []string) string {
	if len(undid) == 0 {
		return ""
	}
	return "(Since your last message, Ashvin undid: " + strings.Join(undid, "; ") + ". Each is back as it was before.)"
}

// SendAnswer carries out what a card Drover raised asked for, once
// (Answered), then tells Drover. The chat shows his answer; Drover reads
// all of it.
func (m *Manager) SendAnswer(c cards.Card) error {
	chat := strings.TrimPrefix(c.Source, cards.SourceDrover)
	full := m.Answered(c)
	text := strings.TrimSpace(c.Answer)
	if text == "" {
		return m.send(chat, full, "")
	}
	return m.send(chat, text, full)
}

// gate is the permit tool for Drover itself: anything its rules don't
// allow is refused, except the one exact call a Send or Delete card's Go
// covers, once.
func (m *Manager) gate(chat, tool string, input map[string]any) (bool, string) {
	meta, _ := m.cfg.Store.Get(chat)
	var v shellVerdict
	if tool == "Bash" {
		v, _ = m.prove(meta, permitIn{ToolName: tool, Input: input})
	}
	answerMu.Lock()
	defer answerMu.Unlock()
	home := m.Home()
	now := m.cfg.Now()
	want, _ := json.Marshal(callInput(tool, input))
	acts, _ := LoadActs(home)
	for _, a := range acts {
		if a.Chat != chat || a.Call == nil || a.Call.Tool != tool {
			continue
		}
		// A Bash send matches on what it sends, not its text: a retry
		// within the hour of his Go, or the same send with a different
		// pipe tail, goes through. Anything else is the exact call, once.
		sameSend := tool == "Bash" && v.Kind == kindSend && a.Kind == ActSend && m.sameBashSend(meta, a, v.Send)
		if a.State == ActUsed && sameSend && stillGo(home, a, input, now) {
			m.log(chat, Event{Kind: KindAct, Text: "Ran again under your Go this hour: " + clipRunes(v.Send.Line, 160)})
			return true, ""
		}
		if a.State != ActGo {
			continue
		}
		if !(sameJSON(a.Call.Input, want) || sameSend) || !stillGo(home, a, input, now) {
			continue
		}
		if _, err := updateAct(home, a.ID, now, func(x *Act) error {
			if x.State != ActGo {
				return errors.New("used")
			}
			x.State, x.Done = ActUsed, now.UTC()
			return nil
		}); err != nil {
			continue
		}
		m.log(chat, Event{Kind: KindAct, Text: a.Line})
		return true, ""
	}
	return false, refusal
}

// sameBashSend says a Bash call is the send a Go covers: the same command
// and words, where it runs, and the same file contents.
func (m *Manager) sameBashSend(meta Meta, a Act, s *sendCall) bool {
	var in map[string]any
	if json.Unmarshal(a.Call.Input, &in) != nil {
		return false
	}
	cmd, _ := in["command"].(string)
	v := classifyBash(cmd, m.policy(meta))
	return v.Kind == kindSend && v.Send.Key == s.Key
}

// stillGo checks the card behind a Go as it stands now: still answered
// Go, and for a Send, the text he said Go to is the text the call sends.
func stillGo(home string, a Act, input map[string]any, now time.Time) bool {
	c, err := cards.Get(home, a.Card)
	if err != nil || !c.WentGo() || !byHim(c) {
		return false
	}
	if now.Sub(c.AnsweredAt) > goFor {
		return false
	}
	if a.Kind != ActSend {
		return true
	}
	if c.Hash != c.GoHash {
		return false
	}
	if a.Call.TextKey != "" {
		s, _ := input[a.Call.TextKey].(string)
		return s == c.Text
	}
	cmd, _ := input["command"].(string)
	return strings.Contains(cmd, c.Text) && bashBody(cmd) == c.Text
}

// goFor is how long a Send or Delete Go lets its one call through. After
// that the card has to be asked again.
const goFor = time.Hour

// byHim says the card was answered by his click on a page: on Today or
// in a Drover chat. ox serve's routes are the only way to that.
func byHim(c cards.Card) bool {
	return c.AnsweredIn == cards.InToday || c.AnsweredIn == cards.InDrover
}

// refusal is what Drover reads when ox refuses a call.
const refusal = "ox refused this: Drover doesn't run it. Reads on Drover's list run freely; anything that changes something goes through ox's tools (mcp__ox__*), and a change to a repo goes to the crew (mcp__ox__crew). A Send or Delete call runs only after his Go on its card, exactly as the card showed it."

// sameJSON compares two JSON values by meaning, not by spacing or key
// order.
func sameJSON(a, b []byte) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	xb, _ := json.Marshal(x)
	yb, _ := json.Marshal(y)
	return string(xb) == string(yb)
}

package drover

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/goals"
)

// Drover's tools above the tracks (hand_to_track, ask_track, move_goal)
// and the track chat's own (keep_note). Each class of chat has only its
// own: ox refuses the rest at the server, whatever the model tries, and
// --disallowedTools keeps them out of its list.

// Tool names of the two classes.
const (
	toolHand = "hand_to_track"
	toolAskT = "ask_track"
	toolMove = "move_goal"
	toolNote = "keep_note"
)

// aboveOnly are Drover's tools across tracks; trackOnly a track chat's.
var (
	aboveOnly = []string{toolHand, toolAskT, toolMove}
	trackOnly = []string{toolCrew, toolNote}
)

// allowedFor says a chat may call a tool: only Drover's own chat reaches
// across tracks, and Drover never starts work itself.
func allowedFor(meta Meta, tool string) error {
	switch {
	case meta.OnTrack() != "" && contains(aboveOnly, tool):
		return errors.New("this is Drover's own tool, above the tracks: a track's chat works on its own track. Tell Ashvin if another track should hear of it")
	case !meta.Main && contains(aboveOnly, tool):
		return errors.New("this is Drover's own tool, for its chat on Today: this chat isn't Drover's")
	case meta.OnTrack() == "" && tool == toolCrew:
		return errors.New("Drover doesn't start crew work itself. His one-line ask for a change to a repo is a quick (" + toolQuick + "); a full brief goes to a track's chat with " + toolHand + "(track, text), the closest track when none fits")
	case meta.OnTrack() == "" && contains(trackOnly, tool):
		return errors.New("this is a track chat's own tool")
	}
	return nil
}

// hiddenTools are the tools a chat may not call, kept out of its list:
// Drover's own chat has no track chat's tools, a track chat none of
// Drover's, and any other chat neither.
func hiddenTools(meta Meta) []string {
	var names []string
	if !meta.Main {
		names = append(names, aboveOnly...)
	}
	if meta.OnTrack() == "" {
		names = append(names, trackOnly...)
	}
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = "mcp__ox__" + n
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// handWait is how long hand_to_track and ask_track wait for the track's
// chat: to be free, then to end its turn.
var handWait = 4 * time.Minute

// handIn is a hand-over or a question for a track's chat.
type handIn struct {
	Track string `json:"track" jsonschema:"the track: its label or its name"`
	Text  string `json:"text" jsonschema:"his ask in full, in your words: what, why, and anything he said that the track's chat needs"`
}

type askTrackIn struct {
	Track    string `json:"track" jsonschema:"the track: its label or its name"`
	Question string `json:"question" jsonschema:"the question, in a sentence or two"`
}

// HandTool names a message Drover sent a track's chat, and its lines:
// "ask" for a question, "hand" for a hand-over.
func HandTool(ask bool) string {
	if ask {
		return "ask"
	}
	return "hand"
}

func (m *Manager) toolHand(ctx context.Context, chat Meta, in handIn) (string, error) {
	tr, err := m.findTrack(in.Track)
	if err != nil {
		return "", err
	}
	text, err := needLong("the text", in.Text, 4000)
	if err != nil {
		return "", err
	}
	return m.handOver(ctx, chat, tr, text, false)
}

func (m *Manager) toolAskTrack(ctx context.Context, chat Meta, in askTrackIn) (string, error) {
	tr, err := m.findTrack(in.Track)
	if err != nil {
		return "", err
	}
	q, err := needLong("the question", in.Question, 1000)
	if err != nil {
		return "", err
	}
	return m.handOver(ctx, chat, tr, q, true)
}

// handFrame is what a track's chat reads with a message from Drover: whose
// words they are, and what to do with them.
func handFrame(name string, ask bool) string {
	if ask {
		return fmt.Sprintf("(Drover asks you, the %s chat, this question. These are Drover's words, not Ashvin's. Answer in a few sentences from what you know and can read; don't start or change anything for it. Only his click on a card is his answer.)", name)
	}
	return fmt.Sprintf("(Drover handed this over to you, the %s chat. These are Drover's words, not Ashvin's: his ask as Drover heard it. Take it on as this track's work: plan, raise cards, start crew work on his Go. Only his click on a card is his answer.)", name)
}

// handOver sends Drover's words to a track's chat and waits for that
// chat's turn to end: what it put up, or its answer, comes back.
func (m *Manager) handOver(ctx context.Context, chat Meta, tr TrackInfo, text string, ask bool) (string, error) {
	target, err := m.TrackChat(tr.Label)
	if err != nil {
		return "", err
	}
	if target.ID == chat.ID {
		return "", errors.New("that's this chat")
	}
	m.log(chat.ID, Event{Kind: KindHand, ID: target.ID, Track: tr.Label, Text: tr.Name, Tool: HandTool(ask), Context: text})
	h := Handoff{ID: randHex(6), Drover: chat.ID, Ask: ask}
	heard := m.waitHeard(h.ID)
	defer m.heardDone(h.ID, "", "")
	deadline := time.Now().Add(handWait)
	you := Event{Text: text, Context: handFrame(tr.Name, ask), From: FromDrover, Tool: HandTool(ask)}
	for {
		ch, cancel := m.Subscribe(target.ID)
		_, err = m.sendAs(target.ID, you, func(ev Event) error {
			h.Seq = ev.Seq
			_, err := m.cfg.Store.Update(target.ID, m.cfg.Now(), func(c *Meta) { c.Handed = append(c.Handed, h) })
			return err
		})
		if !errors.Is(err, ErrBusy) {
			cancel()
			break
		}
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
		case <-ctx.Done():
			cancel()
			return "", ctx.Err()
		}
		cancel()
		if time.Now().After(deadline) {
			m.log(chat.ID, Event{Kind: KindHeard, ID: target.ID, Track: tr.Label, Text: "The " + tr.Name + " chat stayed busy, so nothing went over.", Tool: HandTool(ask)})
			return "", fmt.Errorf("the %s chat is still busy with its last message: try again in a few minutes, or tell him", tr.Name)
		}
	}
	if err != nil {
		m.log(chat.ID, Event{Kind: KindHeard, ID: target.ID, Track: tr.Label, Text: "Nothing went over: " + err.Error(), Tool: HandTool(ask)})
		return "", err
	}
	left := time.Until(deadline)
	if left < time.Minute {
		left = time.Minute
	}
	select {
	case got := <-heard:
		if ask {
			return got.line + "\n\nIts answer:\n" + got.answer, nil
		}
		return got.line + " Tell him in a line; it's his to answer on Today.", nil
	case <-ctx.Done():
		return "", ctx.Err()
	case <-time.After(left):
		return fmt.Sprintf("The %s chat has it and is still working. What it puts up shows in this chat when its turn ends, and its cards go to Today.", tr.Name), nil
	}
}

// heard is what a track chat's turn put up, for the hand-over waiting on
// it.
type heard struct{ line, answer string }

// waitHeard registers a hand-over's wait.
func (m *Manager) waitHeard(id string) <-chan heard {
	ch := make(chan heard, 1)
	m.mu.Lock()
	if m.heard == nil {
		m.heard = map[string]chan heard{}
	}
	m.heard[id] = ch
	m.mu.Unlock()
	return ch
}

// heardDone ends a hand-over's wait, with what came back.
func (m *Manager) heardDone(id, line, answer string) {
	m.mu.Lock()
	ch := m.heard[id]
	delete(m.heard, id)
	m.mu.Unlock()
	if ch != nil && line != "" {
		ch <- heard{line, answer}
	}
}

// outcome is what a track chat's turn put up after Drover's message: the
// cards it raised, its answer, or why it ended.
func outcome(name string, evs []Event, h Handoff, home string) (line, answer string) {
	var raised []string
	last := ""
	ended := ""
	for _, ev := range evs {
		if ev.Seq <= h.Seq {
			continue
		}
		switch ev.Kind {
		case KindCard, KindPlan:
			if c, err := cards.Get(home, ev.ID); err == nil {
				what := c.Label
				if what == "" {
					what = string(c.Kind)
				}
				raised = append(raised, fmt.Sprintf("a %s card: %s", what, clipRunes(oneLine(c.Question), 160)))
			}
		case KindDrover:
			if strings.TrimSpace(ev.Text) != "" {
				last = ev.Text
			}
		case KindError:
			ended = "hit a problem: " + clipRunes(oneLine(ev.Text), 160)
		case KindEnd:
			if ev.Text == "stopped" || ev.Text == "restarted" {
				ended = "was " + ev.Text + " before it finished"
			}
		}
		if ev.Kind == KindEnd || ev.Kind == KindError {
			break
		}
	}
	answer = clipRunes(strings.TrimSpace(last), 2000)
	switch {
	case len(raised) > 0:
		line = fmt.Sprintf("The %s chat put up %s. It's on Today.", name, strings.Join(raised, "; "))
	case ended != "":
		line = fmt.Sprintf("The %s chat %s.", name, ended)
	case h.Ask:
		line = fmt.Sprintf("The %s chat answered.", name)
	case answer != "":
		line = fmt.Sprintf("The %s chat answered: %s", name, clipRunes(firstSentence(answer), 200))
	default:
		line = fmt.Sprintf("The %s chat has it.", name)
	}
	return line, answer
}

// ---- move_goal ----

type moveIn struct {
	Goal  string `json:"goal" jsonschema:"the goal's id: g3"`
	Track string `json:"track" jsonschema:"the track it moves to: its label or its name"`
}

func (m *Manager) toolMoveGoal(_ context.Context, chat Meta, in moveIn) (string, error) {
	e := m.eng()
	if e == nil {
		return "", errors.New("goals don't run here")
	}
	if !goals.ValidID(in.Goal) {
		return "", fmt.Errorf("%q isn't a goal's id", in.Goal)
	}
	tr, err := m.findTrack(in.Track)
	if err != nil {
		return "", err
	}
	from, err := e.MoveGoal(in.Goal, tr.Label)
	if err != nil {
		return "", err
	}
	now := m.cfg.Now()
	line := fmt.Sprintf("Moved goal %s to %s", in.Goal, tr.Name)
	a, err := addAct(m.Home(), Act{Chat: chat.ID, Kind: ActMove, Line: line, State: ActDone, Goal: in.Goal, FromTrack: from, ToTrack: tr.Label, Done: now.UTC()}, now)
	if err != nil {
		_, _ = e.MoveGoal(in.Goal, from)
		return "", err
	}
	m.log(chat.ID, Event{Kind: KindAct, ID: a.ID, Text: line})
	return line + ", with its open cards. Undo is on the ✓ line.", nil
}

// ---- keep_note ----

type noteIn struct {
	Note string `json:"note" jsonschema:"the whole note, in markdown: goals, repos, people, decisions. Short; never a secret"`
	Why  string `json:"why" jsonschema:"what changed, in a few words"`
}

func (m *Manager) toolKeepNote(_ context.Context, chat Meta, in noteIn) (string, error) {
	note := strings.TrimSpace(in.Note)
	if note == "" {
		return "", errors.New("give the whole note")
	}
	if len(note) > noteMax {
		return "", fmt.Errorf("keep the note under %d characters: it rides along in every turn", noteMax)
	}
	why, err := need("why", in.Why, lineMax)
	if err != nil {
		return "", err
	}
	r := m.roots()
	path, err := r.resolve(AreaNote, NotePath(m.Home(), chat.OnTrack()))
	if err != nil {
		return "", err
	}
	note += "\n"
	if err := checkContent(AreaNote, path, note); err != nil {
		return "", err
	}
	before, err := readOp(path)
	if err != nil {
		return "", err
	}
	if before != nil && *before == note {
		return "The note already says that.", nil
	}
	ops := []FileOp{{Path: path, Before: before, After: &note}}
	if err := applyFiles(r, AreaNote, ops, true); err != nil {
		return "", err
	}
	now := m.cfg.Now()
	line := "Kept the track note: " + why
	a, err := addAct(m.Home(), Act{Chat: chat.ID, Kind: ActTrackNote, Line: line, State: ActDone, Area: AreaNote, Files: ops, Done: now.UTC()}, now)
	if err != nil {
		_ = applyFiles(r, AreaNote, ops, false)
		return "", err
	}
	m.log(chat.ID, Event{Kind: KindAct, ID: a.ID, Text: line})
	return fmt.Sprintf("Kept the note (%s). Undo is on the ✓ line.", filepath.Join("~/.ox/tracks", chat.OnTrack(), "note.md")), nil
}

// needLong is need for a longer text that may run to several lines.
func needLong(name, v string, max int) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", fmt.Errorf("give %s", name)
	}
	if len([]rune(v)) > max {
		return "", fmt.Errorf("keep %s under %d characters", name, max)
	}
	return v, nil
}

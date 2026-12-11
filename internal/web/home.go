// Package web is ox serve: Today in a browser. Cards come first: the one
// that's his move laid out in full (the question, Drover's pick, what Go
// does, the undo, a Send's exact text), every other card one row with its
// kind, its track and its main button. Runs follow, one line each. The side
// list is the tracks, as a filter; the Drover chat is docked on the right.
// Everything comes from data ox already keeps (the cards, the PR cache, the
// desktop app's thread files, crew runs), so nothing on the page is model
// text claiming a state.
package web

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ashvinbhat/ox/internal/asks"
	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/desktop"
	"github.com/ashvinbhat/ox/internal/drover"
	"github.com/ashvinbhat/ox/internal/engine"
	"github.com/ashvinbhat/ox/internal/goals"
	"github.com/ashvinbhat/ox/internal/levels"
	"github.com/ashvinbhat/ox/internal/needs"
	"github.com/ashvinbhat/ox/internal/tracks"
	"github.com/ashvinbhat/ox/internal/usage"
)

// Inputs is what Today is built from. ox serve fills it from ~/.ox and the
// desktop app on every load; tests pass fixtures.
type Inputs struct {
	Cards       []cards.Card // every card, each with the track it shows under
	Tracks      []Track      // tracks.yaml, in its order
	Threads     []Thread
	PRs         []asks.PR // his open PRs, cached
	Crew        []CrewRun
	Problems    []string // ox's background jobs that keep failing
	Connections []Connection
	Chats       []drover.Summary
	Drover      bool // chats run here
	// Goals are the engine's goals and their runs, and Off its off
	// switch; Live the runs with a turn at work now. Engine says the
	// engine runs here, so its buttons do something.
	Goals  []goals.Goal
	Off    goals.Off
	Live   map[string]engine.Live
	Engine bool
	// Levels are his hours, his rules and the day's cards; Acts what
	// Drover did on its own, for the evening note.
	Levels levels.State
	Acts   []drover.Act
	// Usage is what the agent CLIs printed about his plans: each window's
	// latest reading and what runs and chats cost each day.
	Usage usage.File
}

// Track is a workstream from tracks.yaml.
type Track struct {
	Label, Name, Goal string
	Level             tracks.Level
}

// Thread is a desktop thread as Today sees it.
type Thread struct {
	ID         string
	Title      string
	Track      string
	State      desktop.State
	Recap      string
	Next       string // a parked thread's first step back
	LastActive time.Time
	Started    time.Time
	PRs        []PRLink
	// Ask is its question while it waits on him. Aside says he dropped or
	// snoozed that question, or a merged PR settled it; Forked that he
	// carried it on in ox, whose chat stands for it.
	Ask    string
	Aside  bool
	Forked bool
}

// PRLink is a PR's short ref and its GitHub URL.
type PRLink struct{ Ref, URL string }

// CrewRun is a crew run: one agent on one brief in its own worktree.
type CrewRun struct {
	ID, Goal, Agent, Repo, Branch, State, Track string
	Summary                                     string // its report's summary, once it ends
	Started, Ended                              time.Time
	DoneWhen                                    []string
}

// Connection is something ox reaches, and whether it works.
type Connection struct {
	Name, What, State, Detail, Fix string // State: working, broken, off
}

// Today is the page's content: cards first, then runs.
type Today struct {
	Track     string `json:"track,omitempty"` // the filter: a track's label, or ""
	TrackName string `json:"trackName,omitempty"`
	TrackGoal string `json:"trackGoal,omitempty"`
	Move      *CardView
	Also      []CardView
	// Quiet are threads that ended on words no card stands for: under the
	// cards, out of the count.
	Quiet    []QuietRow `json:"quiet,omitempty"`
	Runs     []Run
	Finished []Run
	Problems []string
	Count    int `json:"count"` // what needs him (needs.Of), the Move included
	// Off is the off switch when it's on; Engine says Stop everything
	// works here.
	Off    *offView `json:"off,omitempty"`
	Engine bool     `json:"engine,omitempty"`
	// Goals are the goals the side list shows under their tracks.
	Goals []SideGoal `json:"goals,omitempty"`
	// Evening is the evening note, from the end of his hours until he
	// says Got it or the next morning is under way.
	Evening *eveningView `json:"evening,omitempty"`
	// Start is the Start box, where Drover runs: one line that hands new
	// work to Drover on the track filtered, or the one he picks.
	Start *startView `json:"start,omitempty"`
	// Capacity is the quiet line on how much of his plans is used, on
	// Today unfiltered: never a card, never in the count.
	Capacity *capView `json:"capacity,omitempty"`
}

// startView is the Start box: its words, and the tracks to pick from when
// no track is filtered.
type startView struct {
	Track       string  `json:"track,omitempty"`
	Placeholder string  `json:"placeholder"`
	Picks       []Track `json:"picks,omitempty"`
}

// startOf lays out the Start box for the track filtered ("" for none).
func startOf(t Today, ts []Track) *startView {
	if t.Track != "" {
		return &startView{Track: t.Track, Placeholder: "Start something in " + t.TrackName + "…"}
	}
	return &startView{Placeholder: "Start something…", Picks: ts}
}

// CardView is a card as the page draws it: on top in full, or a row that
// opens to the same full card. A chat waiting on him (a permission card in a
// chat) is a row too, opening its chat.
type CardView struct {
	ID        string   `json:"id"`
	Kind      string   `json:"kind"`
	Tone      string   `json:"tone"`
	Track     string   `json:"track,omitempty"`
	TrackName string   `json:"trackName,omitempty"`
	Question  string   `json:"question"`
	Pick      string   `json:"pick,omitempty"`
	Go        string   `json:"go,omitempty"`
	Undo      string   `json:"undo,omitempty"`
	Note      string   `json:"note,omitempty"`
	Where     string   `json:"where,omitempty"`
	Text      string   `json:"text,omitempty"`
	Hash      string   `json:"hash,omitempty"`
	Options   []string `json:"options,omitempty"`
	Free      bool     `json:"free,omitempty"`    // answered in his words
	Snooze    string   `json:"snooze,omitempty"`  // "Not now", "Not yet", or "" for none
	Dismiss   bool     `json:"dismiss,omitempty"` // Dismiss puts it away until its source moves
	Edit      bool     `json:"edit,omitempty"`    // a Send's text can be changed
	Link      string   `json:"link,omitempty"`    // its PR on GitHub
	Open      string   `json:"open,omitempty"`    // its thread's or chat's page here
	Behind    int      `json:"behind,omitempty"`
	TakenBack string   `json:"takenBack,omitempty"`
	Unneeded  bool     `json:"unneeded,omitempty"`
	// Brief is the brief a goal's Start card holds; BriefGoal the goal
	// whose brief he can still change, before his Go.
	Brief     string `json:"brief,omitempty"`
	BriefGoal string `json:"briefGoal,omitempty"`
	// Full is the question in full under its headline; App the Mac app a
	// Do card's step is done in.
	Full string `json:"full,omitempty"`
	App  string `json:"app,omitempty"`
	// Label names what the card is in his words ("Needs your OK", "Plan")
	// over its kind; Detail is the exact change, or a failure's command and
	// what it said, folded under Details;
	// Steps a plan's steps; Facts what a goal's Start card says it does;
	// PlanChat the chat whose plan Change the plan goes to.
	Label    string       `json:"label,omitempty"`
	Detail   string       `json:"detail,omitempty"`
	Steps    []cards.Step `json:"steps,omitempty"`
	Facts    []Fact       `json:"facts,omitempty"`
	PlanChat string       `json:"planChat,omitempty"`
	// GoesIn is how long until a card on a "Goes ahead" track goes with
	// Goes, its first button, in milliseconds as the page was drawn: the
	// page counts down from it, so a skewed browser clock can't mislead.
	GoesIn int64  `json:"goesIn,omitempty"`
	Goes   string `json:"goes,omitempty"`
	// Day marks one of the day's cards (morning, friday, trust); Items and
	// Folded are what it lists, FoldLine the fold's words.
	Day      string       `json:"day,omitempty"`
	Items    []cards.Item `json:"items,omitempty"`
	Folded   []cards.Item `json:"folded,omitempty"`
	FoldLine string       `json:"foldLine,omitempty"`
	// Always says why this card asks at every level: no "Didn't need to
	// ask me" on it.
	Always   string `json:"always,omitempty"`
	Reminded bool   `json:"reminded,omitempty"`
	// Main is the row's button: answer, read it, open on GitHub.
	Main Action `json:"main"`
	// Chat marks a chat waiting on him, not a card: Open is its one action.
	Chat bool `json:"chat,omitempty"`
	// Waited is the age in words. It's left out of the page's version, so
	// a minute passing doesn't push a refresh.
	Waited string    `json:"-"`
	Since  time.Time `json:"-"`
	Thread string    `json:"-"`
	// FromChat is the track's chat that raised it: "the Onboarding chat".
	FromChat string `json:"fromChat,omitempty"`
	goal     string
}

// QuietRow is a thread that ended on words with no card: no stop kind, or
// a pointer at a card already open. Reply opens the thread; Not needed
// sets its question aside until it moves.
type QuietRow struct {
	ID        string `json:"id"` // the thread's
	Title     string `json:"title"`
	Track     string `json:"track,omitempty"`
	TrackName string `json:"trackName,omitempty"`
	EndedOn   string `json:"endedOn"`
	Open      string `json:"open"`
	// Card is the open card its words point at: the row links there.
	Card   string `json:"card,omitempty"`
	Waited string `json:"-"`
}

// CardURL is where a pointer row goes: its card on Today.
func (q QuietRow) CardURL() string { return "/#card-" + q.Card }

// Fact is one line of what a card says it does.
type Fact struct {
	K string `json:"k"`
	V string `json:"v"`
}

// Chip is the card's chip: its label, else its kind.
func (v CardView) Chip() string {
	if v.Label != "" {
		return v.Label
	}
	return v.Kind
}

// Action is something he can do from a row: follow a link (a GitHub page in
// a new tab, or a page here), answer the card with an option, or open the
// card in full (Read it, Answer).
type Action struct {
	Label  string `json:"label"`
	URL    string `json:"url,omitempty"`
	NewTab bool   `json:"newTab,omitempty"`
	Answer string `json:"answer,omitempty"` // an option to answer with
	Expand bool   `json:"expand,omitempty"` // open the full card
}

// Run is one thing at work: a desktop thread, a chat, a crew run or a PR.
// Open goes to its page here, or to the PR on GitHub.
type Run struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Track     string    `json:"track,omitempty"`
	TrackName string    `json:"trackName,omitempty"`
	State     string    `json:"state"`
	Dot       string    `json:"dot"` // working, waiting, quiet, review, parked, done
	Open      Action    `json:"open"`
	At        time.Time `json:"-"`
}

// Chip colours, as CSS classes.
const (
	toneLavender = "lavender"
	tonePeach    = "peach"
	toneSky      = "sky"
	toneMint     = "mint"
	toneRose     = "rose"
	toneGrey     = "grey"
	toneSand     = "sand"
)

// tones are each kind's chip colour, as the card board draws them.
var tones = map[string]string{
	"Start": toneLavender, "Call": tonePeach, "Send": toneRose, "Fact": toneSky,
	"Merge": toneMint, "Delete": toneRose, "Do": toneSand, "Allow": tonePeach, "Chat": toneLavender,
}

// Dots for runs.
const (
	dotWorking = "working"
	dotWaiting = "waiting"
	dotQuiet   = "quiet"
	dotReview  = "review"
	dotParked  = "parked"
	dotDone    = "done"
)

// statusMax keeps a run's state to a line.
const statusMax = 90

// BuildToday lays out Today, filtered to one track when track names one:
// the first card in full, the rest one row each, then what's running and,
// folded, what finished today. Chats waiting on him (a permission card)
// come after the cards.
func BuildToday(in Inputs, track string, now time.Time) Today {
	names := trackNames(in.Tracks)
	t := Today{Problems: in.Problems, Engine: in.Engine, Off: offOf(in.Off, now)}
	if _, ok := names[track]; ok {
		t.Track, t.TrackName = track, names[track]
		for _, tr := range in.Tracks {
			if tr.Label == track {
				t.TrackGoal = tr.Goal
			}
		}
	}
	if in.Drover {
		t.Start = startOf(t, in.Tracks)
	}
	keep := func(label string) bool { return t.Track == "" || label == t.Track }
	l := needsOf(in, now)
	var views []CardView
	for _, c := range l.Cards() {
		if keep(c.Track) {
			v := cardView(c, in.Cards, names, now)
			goalCard(&v, c.Source, in.Goals)
			views = append(views, v)
		}
	}
	h := in.Levels.HoursOr()
	topFirst(views, in.Levels.Day(h.Day(now)).Top)
	if t.Track == "" {
		t.Evening = eveningOf(in, now)
		t.Capacity = capacityOf(in, now)
	}
	tracksOf := threadTracks(in.Threads)
	summaries := map[string]drover.Summary{}
	for _, c := range in.Chats {
		summaries[c.ID] = c
	}
	for _, it := range l.Items {
		if it.Chat != nil && keep(tracksOf[it.Chat.Thread]) {
			views = append(views, chatView(summaries[it.Chat.ID], tracksOf[it.Chat.Thread], names, now))
		}
	}
	for i, v := range views {
		if i == 0 {
			v := v
			t.Move = &v
			continue
		}
		t.Also = append(t.Also, v)
	}
	for _, q := range l.Quiet {
		if keep(q.Track) {
			t.Quiet = append(t.Quiet, quietRow(q, names, now))
		}
	}
	t.Count = len(views)
	runs, finished := buildRuns(in, l, names, now)
	t.Goals = sideGoals(in.Goals)
	for _, r := range runs {
		if keep(r.Track) {
			t.Runs = append(t.Runs, r)
		}
	}
	for _, r := range finished {
		if keep(r.Track) {
			t.Finished = append(t.Finished, r)
		}
	}
	return t
}

// needsOf is the one needs list (needs.Of) for Today's inputs: every
// card, the chats waiting on his Allow, the threads waiting on him.
func needsOf(in Inputs, now time.Time) needs.List {
	var chats []needs.Chat
	forked := map[string]bool{}
	for _, c := range in.Chats {
		if c.Thread != "" {
			forked[c.Thread] = true
		}
		if c.State == drover.StatePermit {
			chats = append(chats, needs.Chat{ID: c.ID, Thread: c.Thread, Title: c.Title, Question: c.Card, Since: c.Updated})
		}
	}
	var threads []needs.Thread
	for _, t := range in.Threads {
		if t.State == desktop.StateNeedsYou {
			threads = append(threads, needs.Thread{ID: t.ID, Title: t.Title, Track: t.Track, Ask: t.Ask, Since: t.LastActive,
				Aside: t.Aside, Forked: t.Forked || forked[t.ID]})
		}
	}
	return needs.Of(in.Cards, chats, threads, now)
}

// quietRow lays out a thread that ended on words with no card.
func quietRow(q needs.Quiet, names map[string]string, now time.Time) QuietRow {
	r := QuietRow{ID: q.ID, Title: orDefault(q.Title, "A thread"), EndedOn: orDefault(clip(q.Ask, 160), "nothing it said"), Open: threadURL(q.ID),
		Card: q.Card, Waited: waited(now.Sub(q.Since))}
	if names[q.Track] != "" {
		r.Track, r.TrackName = q.Track, names[q.Track]
	}
	return r
}

func trackNames(ts []Track) map[string]string {
	out := map[string]string{}
	for _, t := range ts {
		out[t.Label] = t.Name
	}
	return out
}

func threadTracks(threads []Thread) map[string]string {
	out := map[string]string{}
	for _, t := range threads {
		out[t.ID] = t.Track
	}
	return out
}

// cardView lays a card out for the page, with its buttons.
func cardView(c cards.Card, all []cards.Card, names map[string]string, now time.Time) CardView {
	v := CardView{ID: c.ID, Kind: string(c.Kind), Tone: tones[string(c.Kind)], Track: c.Track, TrackName: names[c.Track],
		Question: c.Question, Pick: c.Pick, Go: c.Go, Undo: c.Undo, Note: c.Note, Where: c.Where, Text: c.Text, Hash: c.Hash,
		Options: c.Options, Free: c.Free(), Link: web(c.Link), Open: orDefault(threadURL(c.Thread), engineURL(c.Source)), Behind: cards.WaitingBehind(all, c),
		TakenBack: c.TakenBack, Unneeded: !c.Unneeded.IsZero(), Waited: waited(now.Sub(c.Created)), Since: c.Created, Thread: c.Thread,
		Label: c.Label, Detail: c.Detail, Steps: c.Steps, Items: c.Items, Folded: c.Folded, FoldLine: c.FoldLine, Full: c.Full, App: c.App,
		Always: cards.AlwaysAsks(c), Reminded: !c.Reminded.IsZero(), Dismiss: c.Dismissable(), goal: c.Goal}
	if !c.GoesAt.IsZero() && c.State == cards.Open && len(c.Options) > 0 {
		v.GoesIn, v.Goes = max(c.GoesAt.Sub(now).Milliseconds(), 1), c.Options[0]
	}
	if d, ok := strings.CutPrefix(c.Source, cards.SourceDay); ok {
		v.Day, _, _ = strings.Cut(d, "-")
	}
	if chat, ok := strings.CutPrefix(c.Source, cards.SourceDrover); ok {
		v.Open = orDefault(v.Open, "/chats/"+chat)
		v.FromChat = fromChat(c)
		if c.Label == drover.PlanLabel {
			v.PlanChat = chat
		}
	}
	if v.TrackName == "" {
		v.Track = ""
	}
	if v.Tone == "" {
		v.Tone = toneGrey
	}
	switch c.Kind {
	case cards.Merge:
		v.Snooze = "Not yet"
		if v.Link != "" {
			v.Main = Action{Label: labelGitHub, URL: v.Link, NewTab: true}
		} else if v.Open != "" {
			v.Main = Action{Label: labelOpen, URL: v.Open}
		}
	case cards.Send:
		v.Snooze, v.Edit = "Not now", !c.Fixed
		v.Main = Action{Label: "Read it", Expand: true}
	case cards.Delete:
		v.Snooze = "Not now"
		v.Main = Action{Label: "Read it", Expand: true}
	case cards.Do:
		v.Snooze = "Not now"
		v.Main = Action{Label: "Read it", Expand: true}
		if v.Link != "" {
			v.Main = Action{Label: labelOpen, URL: v.Link, NewTab: true}
		}
	case cards.Start:
		v.Snooze = "Not now"
		v.Main = Action{Label: c.Options[0], Answer: c.Options[0]}
	default:
		v.Main = Action{Label: "Answer", Expand: true}
	}
	if v.Main.Label == "" {
		v.Main = Action{Label: "Read it", Expand: true}
	}
	return v
}

// topFirst puts the cards a reminder raised first, then those on his top
// 3 goals for today, in his order, keeping the rest as they were.
func topFirst(views []CardView, top []string) {
	order := func(v CardView) int {
		switch {
		case v.Day == "morning" || v.Day == "friday":
			return -1 // the day's own question leads: its answer orders the rest
		case v.Reminded:
			return 0
		case v.goal != "" && slices.Contains(top, v.goal):
			return 1 + slices.Index(top, v.goal)
		}
		return 10
	}
	sort.SliceStable(views, func(i, j int) bool { return order(views[i]) < order(views[j]) })
}

// eveningView is the evening note as Today draws it.
type eveningView struct {
	Day      string            `json:"day"`
	When     string            `json:"when"`
	Lines    []levels.Line     `json:"lines"`
	Names    map[string]string `json:"-"`
	Restarts int               `json:"restarts,omitempty"`
}

// TrackName is a line's track's name.
func (e eveningView) TrackName(label string) string { return e.Names[label] }

// eveningOf is the note to show now: the last evening's, from the end of
// his hours until he says Got it or the next morning is under way, and
// only when ox did something.
func eveningOf(in Inputs, now time.Time) *eveningView {
	h := in.Levels.HoursOr()
	day := now
	if now.Before(h.EndOn(now)) {
		day = now.Add(-24 * time.Hour)
		if !now.Before(h.StartOn(now).Add(engine.MorningFor)) {
			return nil
		}
	}
	if !in.Levels.Day(h.Day(day)).Seen.IsZero() {
		return nil
	}
	e := levels.BuildEvening(day, h, in.Cards, in.Acts, in.Goals)
	if e.Empty() {
		return nil
	}
	for i := range e.Lines {
		if !in.Drover && strings.HasPrefix(e.Lines[i].Undo, "/drover/") {
			e.Lines[i].Undo = "" // Drover's Undo runs where chats do
		}
	}
	return &eveningView{Day: e.Day, When: h.Local(e.At).Format("15:04"), Lines: e.Lines, Restarts: e.Restarts, Names: trackNames(in.Tracks)}
}

// chatView is a chat waiting on his permission: a row whose one action
// opens the chat.
func chatView(c drover.Summary, track string, names map[string]string, now time.Time) CardView {
	open := openChat(c.Meta)
	v := CardView{ID: chatPrefix + c.ID, Kind: "Allow", Tone: tonePeach, Question: sentence(c.Card), Where: c.Title, Open: open.URL,
		Main: open, Chat: true, Waited: waited(now.Sub(c.Updated)), Since: c.Updated, Thread: c.Thread}
	if v.Question == "" {
		v.Question = "Drover asks before running something"
	}
	if names[track] != "" {
		v.Track, v.TrackName = track, names[track]
	}
	return v
}

// buildRuns lists what's running: desktop threads at work, waiting on his
// card (quiet once its question was set aside), quiet, parked or with a PR
// in review; chats at work or answered today;
// crew runs; his open PRs no thread owns. Finished is what ended today.
//
// A thread the needs list holds (its card, or a quiet row) has no run row:
// it shows once. No row says it's his turn: what needs him is above.
func buildRuns(in Inputs, l needs.List, names map[string]string, now time.Time) (runs, finished []Run) {
	chats := map[string]drover.Summary{}
	for _, c := range in.Chats {
		if _, newer := chats[c.Thread]; c.Thread != "" && c.Next == "" && !newer {
			chats[c.Thread] = c
		}
	}
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	owned, held, snoozed := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, c := range l.Cards() {
		if c.Thread != "" {
			held[c.Thread] = true
		}
	}
	for _, q := range l.Quiet {
		held[q.ID] = true
	}
	for _, c := range in.Cards {
		if c.State == cards.Open && c.Thread != "" && c.Snoozed.After(now) {
			snoozed[c.Thread] = true
		}
	}
	for _, t := range in.Threads {
		for _, p := range t.PRs {
			owned[p.Ref] = true
		}
		r := Run{ID: "thread:" + t.ID, Title: t.Title, Track: t.Track, TrackName: names[t.Track], At: t.LastActive,
			Open: Action{Label: labelOpen, URL: threadURL(t.ID)}}
		if r.Open.URL == "" {
			continue
		}
		if c, ok := chats[t.ID]; ok {
			if c.State == drover.StatePermit {
				continue // its Allow is above
			}
			r.State, r.Dot = chatState(c)
			r.At = c.Updated
			if c.State == drover.StateClosed {
				if !c.Closed.Before(today) {
					finished = append(finished, r)
				}
				continue
			}
			runs = append(runs, r)
			continue
		}
		switch t.State {
		case desktop.StateWorking:
			r.State, r.Dot = orDefault(clip(t.Recap, statusMax), "working on it"), dotWorking
		case desktop.StateNeedsYou:
			if held[t.ID] {
				continue // its card or quiet row stands for it
			}
			r.State, r.Dot = "its question was set aside", dotQuiet
			if snoozed[t.ID] {
				r.State = "its card is snoozed"
			}
		case desktop.StateStuck:
			r.State, r.Dot = "went quiet mid-turn", dotQuiet
		case desktop.StateParked:
			r.State, r.Dot = "parked by you", dotParked
			if t.Next != "" {
				r.State = clip("parked: next, "+t.Next, statusMax)
			}
		case desktop.StateInReview:
			r.State, r.Dot = "PR in review", dotReview
		case desktop.StateDone:
			if !t.LastActive.Before(today) {
				r.State, r.Dot = orDefault(clip(t.Recap, statusMax), "done"), dotDone
				finished = append(finished, r)
			}
			continue
		default:
			continue
		}
		runs = append(runs, r)
	}
	for _, c := range in.Chats {
		if c.Thread != "" || c.Main {
			continue
		}
		if tr := c.OnTrack(); tr != "" {
			// A track's chat is docked on its page: it shows here only
			// while it works, so its track's line has a working dot.
			if names[tr] != "" && c.State == drover.StateWorking {
				runs = append(runs, Run{ID: chatPrefix + c.ID, Title: "The " + names[tr] + " chat", Track: tr, TrackName: names[tr], At: c.Updated,
					Open: Action{Label: labelOpen, URL: trackURL(tr)}, State: "working", Dot: dotWorking})
			}
			continue
		}
		r := Run{ID: chatPrefix + c.ID, Title: c.Title, At: c.Updated, Open: openChat(c.Meta)}
		switch {
		case c.State == drover.StateWorking || c.Queued != "":
			r.State, r.Dot = "Drover is working", dotWorking
			runs = append(runs, r)
		case c.State == drover.StateClosed && !c.Closed.Before(today):
			r.State, r.Dot = "chat closed", dotDone
			finished = append(finished, r)
		case c.State == drover.StateYours && !c.Updated.Before(today):
			r.State, r.Dot = "Drover answered", dotQuiet
			if c.Failed {
				r.State = "Drover hit a problem"
			}
			runs = append(runs, r)
		}
	}
	mine := goalCrew(in.Goals)
	for _, c := range in.Crew {
		if mine[c.ID] {
			continue // its goal's row stands for it
		}
		r := Run{ID: "run:" + c.ID, Title: c.Goal, Track: c.Track, TrackName: names[c.Track], At: c.Started,
			Open: Action{Label: labelOpen, URL: runURL(c.ID)}}
		switch c.State {
		case "running":
			r.State, r.Dot = c.Agent+" run, working", dotWorking
			runs = append(runs, r)
		default:
			if !c.Ended.Before(today) {
				r.State, r.Dot = c.Agent+" run, "+c.State, dotDone
				finished = append(finished, r)
			}
		}
	}
	gr, gf := goalRuns(in, names, now)
	runs, finished = append(runs, gr...), append(finished, gf...)
	for _, p := range in.PRs {
		if owned[p.Ref()] || !isWeb(p.URL) {
			continue
		}
		state := prState(p)
		if state == "" {
			state = "open"
		}
		runs = append(runs, Run{ID: "pr:" + p.Ref(), Title: p.Ref() + ": " + p.Title, State: state, Dot: dotReview, At: p.UpdatedAt,
			Open: Action{Label: labelGitHub, URL: p.URL, NewTab: true}})
	}
	order := map[string]int{dotWaiting: 0, dotWorking: 1, dotQuiet: 2, dotReview: 3, dotParked: 4}
	sort.SliceStable(runs, func(i, j int) bool {
		if a, b := order[runs[i].Dot], order[runs[j].Dot]; a != b {
			return a < b
		}
		return runs[i].At.After(runs[j].At)
	})
	sort.SliceStable(finished, func(i, j int) bool { return finished[i].At.After(finished[j].At) })
	return runs, finished
}

// chatState is a thread's chat in ox as a run's state.
func chatState(c drover.Summary) (state, dot string) {
	switch {
	case c.State == drover.StatePermit:
		return "waiting on you to allow a step", dotWaiting
	case c.State == drover.StateWorking || c.Queued != "":
		return "continued in ox, working", dotWorking
	case c.State == drover.StateClosed:
		return "continued in ox, closed", dotDone
	}
	return "continued in ox", dotQuiet
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

func prState(p asks.PR) string {
	var parts []string
	if p.Draft {
		parts = append(parts, "draft")
	}
	switch p.Checks {
	case asks.ChecksPassing:
		parts = append(parts, "CI passing")
	case asks.ChecksFailing:
		parts = append(parts, "CI failing")
	case asks.ChecksPending:
		parts = append(parts, "CI running")
	}
	switch p.Review {
	case "APPROVED":
		parts = append(parts, "approved")
	case "CHANGES_REQUESTED":
		parts = append(parts, "changes requested")
	case "REVIEW_REQUIRED":
		parts = append(parts, "waiting on review")
	}
	if p.Mergeable == "CONFLICTING" {
		parts = append(parts, "merge conflict")
	}
	return strings.Join(parts, ", ")
}

// Action labels.
const (
	labelOpen   = "Open"
	labelGitHub = "Open on GitHub"
)

// chatPrefix marks a chat's id, apart from the cards'.
const chatPrefix = "chat:"

// chatPath is a Drover chat's page on this server.
var chatPath = regexp.MustCompile(`^/chats/[a-z0-9-]{1,64}(/past/[0-9]{8}-[0-9]{6})?$`)

// openChat opens a chat's page, or the thread's page for the chat that
// continues one now. An earlier copy a fresh one took over from opens on
// its own page.
func openChat(m drover.Meta) Action {
	if u := threadURL(m.Thread); u != "" && m.Next == "" {
		return Action{Label: labelOpen, URL: u}
	}
	return Action{Label: labelOpen, URL: "/chats/" + m.ID}
}

func cutChat(id string) (string, bool) { return strings.CutPrefix(id, chatPrefix) }

func waited(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return units(int(d.Minutes()), "min") + " ago"
	case d < 48*time.Hour:
		return units(int(d.Hours()), "hour") + " ago"
	}
	return units(int(d.Hours()/24), "day") + " ago"
}

func units(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

// sentence trims s and capitalises its first letter.
func sentence(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	return string(unicode.ToUpper(r)) + s[n:]
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n-1])) + "…"
}

// isWeb keeps links to https pages; a thread id or anything else isn't one.
func isWeb(u string) bool { return strings.HasPrefix(u, "https://") }

func web(u string) string {
	if isWeb(u) {
		return u
	}
	return ""
}

// threadID is a desktop thread's id.
var threadID = regexp.MustCompile(`^local_[A-Za-z0-9-]{1,64}$`)

// threadPath is where a desktop thread opens: its page in ox.
const threadPath = "/thread/"

// threadURL is a desktop thread's page in ox, or "" for anything that isn't
// a thread id. Every link to a thread goes through it: nothing in ox sends
// him to the desktop app.
func threadURL(id string) string {
	if !threadID.MatchString(id) {
		return ""
	}
	return threadPath + id
}

// runID is a crew run's id.
var runID = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

// runURL is a crew run's page here.
func runURL(id string) string {
	if !runID.MatchString(id) {
		return ""
	}
	return "/runs/" + id
}

// pagePath is every page of ox's own a link may go to: Today, a track,
// either at a card, the archive, levels, connections, a run's page and a
// goal's.
var pagePath = regexp.MustCompile(`^/((\?track=[A-Za-z0-9%._~+-]{1,120})?(#card-c[0-9]{1,9})?|archive(\?track=[A-Za-z0-9%._~+-]{1,120})?|levels|connections|runs/[A-Za-z0-9-]{1,64}|goals/g[0-9]{1,9})$`)

// isLink says whether a URL is one ox links to: an https page, a chat's,
// a thread's or a run's page here, or Today, a track, the archive, levels
// or connections.
func isLink(u string) bool {
	if isWeb(u) || chatPath.MatchString(u) || pagePath.MatchString(u) {
		return true
	}
	id, ok := strings.CutPrefix(u, threadPath)
	return ok && threadID.MatchString(id)
}

// short is a hash as the page shows it.
func short(hash string) string { return cards.Short(hash) }

// cardFull is a card in full, with where an answer from it is given and
// whether the page has the Drover dock to ask about it.
type cardFull struct {
	V     CardView
	Where string
	Dock  bool
}

func cardIn(v CardView, where string, dock bool) cardFull {
	return cardFull{V: v, Where: where, Dock: dock}
}

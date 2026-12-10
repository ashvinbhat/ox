package web

import (
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/asks"
	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/desktop"
)

var now = time.Date(2026, 12, 2, 16, 0, 0, 0, time.Local)

const sendText = "The QA explore loop is on in prod from today."

// fixture is Today with a card of every kind, one waiting behind another on
// its goal, one answered and one snoozed; the threads behind them; runs at
// work and finished; and four tracks, one with nothing in it.
func fixture() Inputs {
	open := func(c cards.Card) cards.Card {
		c.State = cards.Open
		if c.Goal == "" && c.Thread != "" {
			c.Goal = "thread:" + c.Thread
		}
		return c
	}
	return Inputs{
		Tracks: []Track{
			{Label: "onboarding", Name: "Onboarding", Goal: "LinkedIn pages connect on the first try"},
			{Label: "oncall", Name: "On-call"},
			{Label: "reviews", Name: "Reviews"},
			{Label: "delight", Name: "Delight"},
		},
		Cards: []cards.Card{
			open(cards.Card{ID: "c1", Kind: cards.Call, Track: "onboarding", Question: "Show each LinkedIn page's role, or only the highest?",
				Pick: "Each page: exact, and the screen already lists pages.", Go: "The run writes the fix for each page.", Undo: "Answer again before the PR is up.",
				Options: []string{"Go: each page", "Highest only"}, Source: "thread:local_call", Thread: "local_call", Where: "LinkedIn page roles", Created: now.Add(-10 * time.Minute)}),
			open(cards.Card{ID: "c2", Kind: cards.Send, Track: "oncall", Question: "Post this in #on-call, as you?", Text: sendText, Hash: cards.HashOf(sendText),
				Options: []string{"Send"}, Go: "Posts exactly this text, once.", Undo: "Delete the post.", Source: "thread:local_send", Thread: "local_send",
				Where: "QA loop", Created: now.Add(-3 * time.Hour)}),
			open(cards.Card{ID: "c3", Kind: cards.Merge, Track: "oncall", Question: "Merge dars#843 into main?", Link: "https://github.com/CBX1/dars/pull/843",
				Pick: "Merge: approved, CI green, no conflicts.", Go: "Opens the PR on GitHub, where you merge. ox never merges.", Source: "ask:merge:dars#843",
				Goal: "pr:dars#843", Created: now.Add(-time.Hour)}),
			open(cards.Card{ID: "c4", Kind: cards.Start, Track: "reviews", Question: "Re-review backend#7090: 4 new commits", Link: "https://github.com/CBX1/backend/pull/7090",
				Options: []string{"Start"}, Source: "ask:review:backend#7090", Goal: "pr:backend#7090", Created: now.Add(-9 * 24 * time.Hour)}),
			open(cards.Card{ID: "c5", Kind: cards.Fact, Question: "Which Google account gets the durability deck?", Source: "cli", Created: now.Add(-2 * time.Hour)}),
			open(cards.Card{ID: "c6", Kind: cards.Call, Track: "onboarding", Question: "And the ad account's role too?", Options: []string{"Yes", "No"},
				Source: "thread:local_call", Thread: "local_call", Created: now.Add(-5 * time.Minute)}),
			{ID: "c7", Kind: cards.Call, Track: "onboarding", Question: "Ship the page roles behind a flag?", Options: []string{"Yes", "No"}, Source: "cli",
				State: cards.Answered, Answer: "Yes", AnsweredIn: cards.InToday, AnsweredAt: now.Add(-time.Hour), Created: now.Add(-2 * time.Hour), Updated: now.Add(-time.Hour)},
			open(cards.Card{ID: "c8", Kind: cards.Delete, Question: "Delete 14 finished worktrees?", Options: []string{"Delete"}, Source: "cli",
				Snoozed: now.Add(time.Hour), Created: now.Add(-4 * time.Hour)}),
		},
		Threads: []Thread{
			{ID: "local_call", Title: "LinkedIn page roles", Track: "onboarding", State: desktop.StateNeedsYou, LastActive: now.Add(-10 * time.Minute)},
			{ID: "local_send", Title: "QA loop", Track: "oncall", State: desktop.StateNeedsYou, LastActive: now.Add(-3 * time.Hour)},
			{ID: "local_work", Title: "Fix frontend CI", Track: "onboarding", State: desktop.StateWorking, Recap: "fixing a failing spec", LastActive: now.Add(-time.Minute)},
			{ID: "local_stuck", Title: "QA alert triage", Track: "oncall", State: desktop.StateStuck, LastActive: now.Add(-2 * time.Hour)},
			{ID: "local_park", Title: "ox tracks", State: desktop.StateParked, Next: "rebase on main", LastActive: now.Add(-5 * time.Hour)},
			{ID: "local_review", Title: "Docker research", State: desktop.StateInReview, LastActive: now.Add(-time.Hour),
				PRs: []PRLink{{Ref: "ox#70", URL: "https://github.com/ashvinbhat/ox/pull/70"}}},
			{ID: "local_done", Title: "Durable agents flag", State: desktop.StateDone, Recap: "flag on in QA", LastActive: now.Add(-2 * time.Hour)},
			{ID: "local_yday", Title: "Yesterday's thread", State: desktop.StateDone, LastActive: now.Add(-20 * time.Hour)},
		},
		PRs: []asks.PR{
			{Repo: "ashvinbhat/ox", Number: 70, Title: "Docker research", URL: "https://github.com/ashvinbhat/ox/pull/70", Mine: true},
			{Repo: "CBX1/backend", Number: 7300, Title: "Segment export", URL: "https://github.com/CBX1/backend/pull/7300", Checks: asks.ChecksFailing, Review: "CHANGES_REQUESTED", Mine: true},
		},
		Crew: []CrewRun{
			{ID: "r1", Goal: "Persona rename 500", Agent: "claude", Repo: "backend", State: "running", Track: "oncall", Started: now.Add(-30 * time.Minute)},
			{ID: "r2", Goal: "Worktree sweep", Agent: "claude", Repo: "ox", State: "done", Started: now.Add(-3 * time.Hour), Ended: now.Add(-2 * time.Hour), Summary: "Swept 14."},
		},
	}
}

func cardIDs(t Today) []string {
	var out []string
	for _, v := range t.cards() {
		out = append(out, v.ID)
	}
	return out
}

// The card on top is the oldest a thread, Drover or he raised; reviews,
// merges and housekeeping come after. A card behind another on its goal,
// one answered and one snoozed aren't on Today.
func TestTodayPutsOneCardOnTop(t *testing.T) {
	td := BuildToday(fixture(), "", now)
	if got, want := cardIDs(td), []string{"c2", "c5", "c1", "c4", "c3"}; !slices.Equal(got, want) {
		t.Fatalf("cards = %v, want %v", got, want)
	}
	if td.Move.Text != sendText || td.Move.Hash != cards.HashOf(sendText) || td.Count != 5 {
		t.Errorf("the Send on top doesn't carry its exact text and hash: %+v", td.Move)
	}
	for _, v := range td.Also {
		if v.ID == "c1" && v.Behind != 1 {
			t.Errorf("c1 says %d cards wait behind it, want 1", v.Behind)
		}
		if v.ID == "c5" && (v.Track != "" || v.TrackName != "") {
			t.Errorf("a card on no track got a chip: %+v", v)
		}
	}
}

// Each row's main button: a Send or a Delete opens to read first, a Merge
// opens GitHub and never answers, a Start starts, a Call or Fact opens to
// answer.
func TestEachKindHasItsMainButton(t *testing.T) {
	td := BuildToday(fixture(), "", now)
	got := map[string]Action{}
	snooze := map[string]string{}
	for _, v := range td.cards() {
		got[v.ID] = v.Main
		snooze[v.ID] = v.Snooze
	}
	want := map[string]Action{
		"c2": {Label: "Read it", Expand: true},
		"c3": {Label: "Open on GitHub", URL: "https://github.com/CBX1/dars/pull/843", NewTab: true},
		"c4": {Label: "Start", Answer: "Start"},
		"c5": {Label: "Answer", Expand: true},
		"c1": {Label: "Answer", Expand: true},
	}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("%s main = %+v, want %+v", id, got[id], w)
		}
	}
	if snooze["c3"] != "Not yet" || snooze["c2"] != "Not now" || snooze["c1"] != "" {
		t.Errorf("snoozes = %v", snooze)
	}
}

// A track filters Today: its cards and its runs. A track with nothing in it
// says so.
func TestATrackFiltersToday(t *testing.T) {
	td := BuildToday(fixture(), "oncall", now)
	if got := cardIDs(td); !slices.Equal(got, []string{"c2", "c3"}) || td.TrackName != "On-call" {
		t.Errorf("On-call cards = %v (%q)", got, td.TrackName)
	}
	for _, r := range td.Runs {
		if r.Track != "oncall" {
			t.Errorf("run %s on %q shows under On-call", r.ID, r.Track)
		}
	}
	if len(td.Runs) != 2 {
		t.Errorf("On-call runs = %+v, want the quiet one and the crew run: its card stands for the thread waiting", td.Runs)
	}
	if empty := BuildToday(fixture(), "delight", now); empty.Move != nil || len(empty.Runs) != 0 {
		t.Errorf("Delight = %+v, want nothing", empty)
	}
	if all := BuildToday(fixture(), "no-such", now); all.Track != "" || all.Count != 5 {
		t.Errorf("an unknown track filters: %+v", all)
	}
	s, _ := newServer(fixture())
	page := get(t, s.Handler(), "/?track=delight").Body.String()
	for _, want := range []string{"<h1>Delight</h1>", "Nothing waits on you in Delight.", "Nothing is running in Delight.", `href="/">All of Today</a>`} {
		if !strings.Contains(page, want) {
			t.Errorf("an empty track's page is missing %q", want)
		}
	}
}

// Runs: threads at work, quiet, parked or in review, crew runs, and his
// PRs no thread holds; what finished today is folded. A thread waiting on
// his card isn't a run too: the card is there once.
func TestRunsAndWhatFinishedToday(t *testing.T) {
	td := BuildToday(fixture(), "", now)
	var runs, done []string
	for _, r := range td.Runs {
		runs = append(runs, r.ID+"="+r.Dot)
	}
	for _, r := range td.Finished {
		done = append(done, r.ID)
	}
	wantRuns := []string{"thread:local_work=working", "run:r1=working",
		"thread:local_stuck=quiet", "thread:local_review=review", "pr:backend#7300=review", "thread:local_park=parked"}
	if !slices.Equal(runs, wantRuns) {
		t.Errorf("runs = %v\nwant %v", runs, wantRuns)
	}
	if !slices.Equal(done, []string{"thread:local_done", "run:r2"}) {
		t.Errorf("finished today = %v", done)
	}
	for _, r := range append(td.Runs, td.Finished...) {
		if !isLink(r.Open.URL) {
			t.Errorf("run %s opens %q", r.ID, r.Open.URL)
		}
	}
}

// A thread whose question he set aside has no card and no quiet row: its
// run says so. One that ended on plain words is a quiet row, not a run,
// and out of the count; one an open card stands for is that card alone.
func TestASetAsideQuestionIsntWaitingOnACard(t *testing.T) {
	in := fixture()
	in.Threads = append(in.Threads,
		Thread{ID: "local_dropped", Title: "Talk deck", State: desktop.StateNeedsYou, Aside: true, LastActive: now.Add(-time.Hour)},
		Thread{ID: "local_plain", Title: "Tech talk", State: desktop.StateNeedsYou, Ask: "What do you want to work on?", LastActive: now.Add(-time.Hour)})
	td := BuildToday(in, "", now)
	got := map[string]string{}
	for _, r := range td.Runs {
		got[r.ID] = r.State + "=" + r.Dot
	}
	if got["thread:local_dropped"] != "its question was set aside="+dotQuiet {
		t.Errorf("set-aside run = %q", got["thread:local_dropped"])
	}
	if s, ok := got["thread:local_call"]; ok {
		t.Errorf("a thread its open card stands for is a run too: %q", s)
	}
	if s, ok := got["thread:local_plain"]; ok {
		t.Errorf("a quiet thread is a run too: %q", s)
	}
	if len(td.Quiet) != 1 || td.Quiet[0].ID != "local_plain" || td.Quiet[0].EndedOn != "What do you want to work on?" || td.Count != 5 {
		t.Errorf("quiet = %+v, count %d", td.Quiet, td.Count)
	}
}

func TestTodayPageInOrder(t *testing.T) {
	s, _ := newServer(withChats(fixture()))
	rec := get(t, s.Handler(), "/")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / = %d", rec.Code)
	}
	body := rec.Body.String()
	order := []string{
		`<aside class="rail" id="rail" aria-label="Today and tracks">`, `<span class="rl-text">Today</span><span class="count" aria-label="6 waiting on you">6</span>`,
		"TRACKS", `<span class="rl-text">Onboarding</span><span class="count" aria-label="1 waiting on you">1</span>`, `<span class="rl-text">Delight</span></a>`,
		"+ New track", `<a href="/archive">Archive</a><a href="/levels">Levels</a><a href="/connections">Connections</a>`,
		"<h1>Today</h1>", "6 waiting on you",
		"YOUR MOVE", `<span class="chip rose">Send</span><span class="chip grey">On-call</span>`,
		`<blockquote class="quote exact">` + sendText + `</blockquote>`,
		"ALSO WAITING ON YOU · 5", `<span class="chip peach">Allow</span>`,
		"RUNS · ", `<b class="rrow-title">Fix frontend CI</b>`, "finished today",
	}
	at := 0
	for _, want := range order {
		i := strings.Index(body[at:], want)
		if i < 0 {
			t.Fatalf("page is missing %q after byte %d", want, at)
		}
		at += i + len(want)
	}
	for _, gone := range []string{"Stop everything", "TOP 3", "claude://", "/act", `id="dock"`} {
		if strings.Contains(body, gone) {
			t.Errorf("Today shows %q", gone)
		}
	}
	c := newChatServer(t, fixture())
	withDock := get(t, c.s.Handler(), "/").Body.String()
	at = strings.Index(withDock, "RUNS · ")
	for _, want := range []string{`<aside class="card dock" id="dock" aria-label="Drover"`, "across every track", `id="dock-box"`} {
		i := strings.Index(withDock[max(at, 0):], want)
		if at < 0 || i < 0 {
			t.Fatalf("with chats running, Today is missing %q after the runs", want)
		}
		at += i + len(want)
	}
}

// The full card: Drover's pick, what Go does, the undo, a Send's exact text
// with its hash, and the buttons, the pick first.
func TestTheCardOnTopIsLaidOutInFull(t *testing.T) {
	in := fixture()
	s, _ := newServer(in)
	body := get(t, s.Handler(), "/?track=onboarding").Body.String()
	move := element(body, strings.Index(body, `<section class="card move"`), "section")
	for _, want := range []string{
		`<span class="chip peach">Call</span><span class="chip grey">Onboarding</span>`,
		`<b class="move-q">Show each LinkedIn page&#39;s role, or only the highest?</b>`,
		`<dt>Drover's pick</dt><dd>Each page: exact, and the screen already lists pages.</dd>`,
		`<dt>Go does</dt><dd>The run writes the fix for each page.</dd>`, `<dt>Undo</dt><dd>Answer again before the PR is up.</dd>`,
		`<dt>From</dt><dd>LinkedIn page roles · <a href="/thread/local_call">Open it</a></dd>`,
		"1 more card on this goal waits behind this one.",
		`<button type="button" class="btn sm primary" data-answer="Go: each page">Go: each page</button><button type="button" class="btn sm soft" data-answer="Highest only">Highest only</button>`,
		`<summary class="btn sm more-btn" aria-label="More for this card">⋯</summary>`, `data-card-do="unneeded">Didn't need to ask me</button>`, `data-card-do="snooze">Snooze for a day</button>`,
	} {
		if !strings.Contains(move, want) {
			t.Errorf("the top card is missing %s:\n%s", want, move)
		}
	}
	send := get(t, s.Handler(), "/?track=oncall").Body.String()
	for _, want := range []string{`data-hash="` + cards.HashOf(sendText) + `"`, "sha " + cards.Short(cards.HashOf(sendText)), `data-card-do="edit">Edit</button>`, `data-card-do="snooze">Not now</button>`} {
		if !strings.Contains(send, want) {
			t.Errorf("the Send card is missing %s", want)
		}
	}
}

func TestCardTextIsEscaped(t *testing.T) {
	s, _ := newServer(Inputs{Cards: []cards.Card{{ID: "c1", Kind: cards.Send, Question: `<script>alert("x")</script> ok?`, Text: "<b>t</b>",
		Hash: cards.HashOf("<b>t</b>"), Options: []string{"Send"}, Source: "cli", State: cards.Open, Created: now}}})
	body := get(t, s.Handler(), "/").Body.String()
	if strings.Contains(body, "<script>alert") || strings.Contains(body, "<b>t</b>") {
		t.Error("card text reached the page unescaped")
	}
}

func TestEmptyToday(t *testing.T) {
	s, _ := newServer(Inputs{Problems: []string{"PR state is 2h old: gh auth login"}})
	body := get(t, s.Handler(), "/").Body.String()
	for _, want := range []string{"Nothing waits on you.", "Nothing is running.", `<p class="note">PR state is 2h old: gh auth login</p>`, "No tracks yet. Add one below."} {
		if !strings.Contains(body, want) {
			t.Errorf("an empty Today is missing %q", want)
		}
	}
	if strings.Contains(body, "ALSO WAITING ON YOU") {
		t.Error("an empty Today lists no rows")
	}
}

// element is the element that opens at start, through its matching close
// tag, counting nested elements of the same name.
func element(body string, start int, tag string) string {
	if start < 0 {
		return ""
	}
	open, end := regexp.MustCompile(`<`+tag+`[\s>]`), "</"+tag+">"
	depth, at := 0, start
	for {
		o := open.FindStringIndex(body[at:])
		c := strings.Index(body[at:], end)
		if c < 0 {
			return body[start:]
		}
		if o != nil && o[0] < c {
			depth++
			at += o[1]
			continue
		}
		depth--
		at += c + len(end)
		if depth == 0 {
			return body[start:at]
		}
	}
}

package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/goals"
	"github.com/ashvinbhat/ox/internal/levels"
	"github.com/ashvinbhat/ox/internal/notify"
	"github.com/ashvinbhat/ox/internal/tracks"
)

var ist = func() *time.Location {
	l, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		panic(err)
	}
	return l
}()

// ist7 is a clock time on Monday 7 Dec 2026, IST.
func ist7(clock string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", "2026-12-07 "+clock, ist)
	if err != nil {
		panic(err)
	}
	return t
}

// clock is the engine's clock, moved by the test.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

// pinged keeps what the engine told him.
type pinged struct {
	mu  sync.Mutex
	got []notify.Ping
}

func (p *pinged) Notify(x notify.Ping) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.got = append(p.got, x)
	return nil
}

func (p *pinged) take() []notify.Ping {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.got
	p.got = nil
	return out
}

// dayRig is an engine with no goals' agents: levels, the day and pings
// over an ox home with these tracks, on a clock the test moves.
type dayRig struct {
	t     *testing.T
	home  string
	clock *clock
	pings *pinged
	eng   *Engine
}

const levelTracks = `tracks:
  - name: Reviews
    match: [review]
  - name: Bugs
    level: ahead
    match: [bug]
  - name: Delight
    level: after
    match: [delight]
`

func newDayRig(t *testing.T, start time.Time) *dayRig {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	r := &dayRig{t: t, home: t.TempDir(), clock: &clock{t: start}, pings: &pinged{}}
	if err := os.WriteFile(filepath.Join(r.home, "tracks.yaml"), []byte(levelTracks), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	r.eng = New(ctx, Config{Home: r.home, Now: r.clock.now, Notify: r.pings})
	return r
}

func (r *dayRig) at(t time.Time) { r.clock.set(t); r.eng.Tick() }

func (r *dayRig) add(c cards.Card) cards.Card {
	r.t.Helper()
	if c.Source == "" && c.Thread == "" {
		c.Source = cards.SourceCLI
	}
	if c.Kind == "" {
		c.Kind = cards.Call
	}
	if c.Options == nil && c.Kind != cards.Send {
		c.Options = []string{"Do it", "Wait"}
	}
	out, err := cards.Add(r.home, c, r.clock.now())
	if err != nil {
		r.t.Fatal(err)
	}
	return out
}

func (r *dayRig) card(id string) cards.Card {
	r.t.Helper()
	c, err := cards.Get(r.home, id)
	if err != nil {
		r.t.Fatal(err)
	}
	return c
}

// Sends as him, merges, deletes, prod and money ask at every level: on a
// track that tells him after, on one that goes ahead, and under a rule he
// made, they wait for his answer. A plain call on the same track goes.
func TestStopsAlwaysAskAtEveryLevelInTheEngine(t *testing.T) {
	r := newDayRig(t, ist7("10:00"))
	var stops []cards.Card
	for _, track := range []string{"delight", "bugs", "reviews"} {
		stops = append(stops,
			r.add(cards.Card{Kind: cards.Send, Track: track, Question: "Post the fix note on " + track + "?", Text: "Fixed.", Thread: "local_s" + track}),
			r.add(cards.Card{Kind: cards.Merge, Track: track, Question: "Merge it?", Link: "https://github.com/o/r/pull/1", Options: []string{}}),
			r.add(cards.Card{Kind: cards.Delete, Track: track, Question: "Delete the branch?", Options: []string{"Delete", "Keep"}}),
			r.add(cards.Card{Track: track, Question: "Restart the worker on prod?"}),
			r.add(cards.Card{Track: track, Question: "Top up the credits?", Always: "money"}),
		)
	}
	// A rule written by hand that names a Send's kind still can't move it.
	send := stops[5]
	if err := levels.Change(r.home, r.clock.now(), func(s *levels.State) error {
		s.Rules = append(s.Rules, levels.Rule{ID: "r1", Track: "reviews", Topic: levels.TopicOf(stops[10]), Kind: cards.Send, Card: "c99"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	plain := r.add(cards.Card{Track: "delight", Question: "Re-run the flaky spec?"})
	for _, at := range []string{"10:00", "10:20", "11:00"} {
		r.at(ist7(at))
	}
	for _, c := range stops {
		got := r.card(c.ID)
		if got.State != cards.Open || !got.GoesAt.IsZero() {
			t.Errorf("%s %q on %s: %s, goes at %v; want open, waiting for him", got.Kind, got.Question, got.Track, got.State, got.GoesAt)
		}
	}
	_ = send
	if got := r.card(plain.ID); !got.ByOx() || got.Answer != "Do it" || got.AnsweredIn != cards.InAfter {
		t.Errorf("the plain call on a tells-you-after track = %+v", got)
	}
}

// Goes ahead: a card on such a track counts down 15 minutes inside his
// hours, then goes with Drover's pick; Stop cancels it for good. Outside
// his hours it doesn't count down at all.
func TestGoesAheadWaits15MinutesAndStopCancels(t *testing.T) {
	r := newDayRig(t, ist7("10:00"))
	going := r.add(cards.Card{Track: "bugs", Question: "Re-run the persona spec?"})
	stopped := r.add(cards.Card{Track: "bugs", Question: "Retry the flaky import?"})
	r.at(ist7("10:00"))
	for _, c := range []cards.Card{going, stopped} {
		if got := r.card(c.ID); !got.GoesAt.Equal(ist7("10:15")) {
			t.Fatalf("%s goes at %v, want 10:15", c.ID, got.GoesAt)
		}
	}
	if _, err := cards.StopAhead(r.home, stopped.ID, ist7("10:05")); err != nil {
		t.Fatal(err)
	}
	r.at(ist7("10:14"))
	if got := r.card(going.ID); got.State != cards.Open {
		t.Fatalf("it went at 10:14: %+v", got)
	}
	r.at(ist7("10:15"))
	if got := r.card(going.ID); got.State != cards.Answered || got.AnsweredIn != cards.InAhead || got.Answer != "Do it" {
		t.Errorf("at 10:15 = %+v", got)
	}
	r.at(ist7("12:00"))
	if got := r.card(stopped.ID); got.State != cards.Open || !got.GoesAt.IsZero() {
		t.Errorf("the card he stopped = %+v", got)
	}

	late := r.add(cards.Card{Track: "bugs", Question: "Re-run the nightly?"})
	r.at(ist7("23:00"))
	if got := r.card(late.ID); !got.GoesAt.IsZero() {
		t.Errorf("a countdown started outside his hours: %v", got.GoesAt)
	}
	r.at(ist7("08:30").Add(24 * time.Hour))
	if got := r.card(late.ID); !got.GoesAt.Equal(ist7("08:45").Add(24 * time.Hour)) {
		t.Errorf("next morning it goes at %v, want 08:45", got.GoesAt)
	}
}

// A card Today hasn't filed yet, as right after ox serve starts, keeps
// the countdown it had and starts none: its level isn't known yet.
func TestAnUnfiledCardKeepsItsCountdown(t *testing.T) {
	r := newDayRig(t, ist7("10:00"))
	c := r.add(cards.Card{Question: "Re-run the persona spec?"})
	filed := false
	r.eng.cfg.TrackOf = func(x cards.Card) (string, bool) {
		if !filed {
			return "", false
		}
		return "bugs", true
	}
	r.at(ist7("10:00"))
	if got := r.card(c.ID); !got.GoesAt.IsZero() {
		t.Fatalf("an unfiled card counts down: %v", got.GoesAt)
	}
	filed = true
	r.at(ist7("10:01"))
	if got := r.card(c.ID); !got.GoesAt.Equal(ist7("10:16")) {
		t.Fatalf("filed under Bugs it goes at %v, want 10:16", got.GoesAt)
	}
	filed = false
	r.at(ist7("10:05"))
	if got := r.card(c.ID); !got.GoesAt.Equal(ist7("10:16")) {
		t.Errorf("a restart moved its countdown to %v", got.GoesAt)
	}
}

// "Didn't need to ask me" stops that kind on its track: the next card like
// it goes with Drover's pick, counted on the rule; Undo that brings the
// cards back.
func TestDidntNeedStopsThatKindAndUndoThatRestores(t *testing.T) {
	r := newDayRig(t, ist7("10:00"))
	said := r.add(cards.Card{Track: "reviews", Question: "Snooze the backend#7090 review?"})
	rule, err := levels.AddRule(r.home, said, "reviews", "Reviews", r.clock.now())
	if err != nil {
		t.Fatal(err)
	}
	next := r.add(cards.Card{Track: "reviews", Question: "Snooze the backend#7533 review?"})
	other := r.add(cards.Card{Track: "bugs", Question: "Snooze the backend#7533 review?"})
	r.at(ist7("10:01"))
	if got := r.card(next.ID); got.AnsweredIn != cards.InRule || got.Rule != rule.ID {
		t.Errorf("the next one = %+v, want answered by the rule", got)
	}
	if got := r.card(said.ID); got.State != cards.Open {
		t.Errorf("the card he said it on = %s, want still waiting for him", got.State)
	}
	if got := r.card(other.ID); got.AnsweredIn == cards.InRule {
		t.Error("the rule answered a card on another track")
	}
	st, _ := levels.Load(r.home)
	if st.Rules[0].Skipped != 1 {
		t.Errorf("skipped = %d", st.Rules[0].Skipped)
	}
	if _, err := levels.UndoRule(r.home, rule.ID, r.clock.now()); err != nil {
		t.Fatal(err)
	}
	again := r.add(cards.Card{Track: "reviews", Question: "Snooze the backend#8000 review?"})
	r.at(ist7("10:02"))
	if got := r.card(again.ID); got.State != cards.Open {
		t.Errorf("after Undo that: %+v", got)
	}
}

// Nothing pings outside his hours; a card waits on Today and pings when
// his hours start. Cards from before ox serve started don't ping at all.
func TestNothingPingsOutsideHours(t *testing.T) {
	before := ist7("22:00")
	r := newDayRig(t, ist7("23:00"))
	_, _ = cards.Add(r.home, cards.Card{Kind: cards.Call, Question: "Old one?", Options: []string{"Yes"}, Source: cards.SourceCLI}, before)
	c := r.add(cards.Card{Question: "Which name?"})
	for _, at := range []time.Time{ist7("23:01"), ist7("23:59"), ist7("03:00").Add(24 * time.Hour), ist7("08:29").Add(24 * time.Hour)} {
		r.at(at)
		if got := r.pings.take(); len(got) != 0 {
			t.Fatalf("pinged at %s: %+v", at.Format("15:04"), got)
		}
	}
	r.at(ist7("08:30").Add(24 * time.Hour))
	got := r.pings.take()
	if len(got) != 1 || got[0].Card != c.ID {
		t.Fatalf("at 08:30 = %+v, want one ping for %s", got, c.ID)
	}
	r.at(ist7("08:31").Add(24 * time.Hour))
	if got := r.pings.take(); len(got) != 0 {
		t.Errorf("pinged twice: %+v", got)
	}
}

// A reminder comes only after 3 hours, only inside his hours, and only if
// something new happened on the card since its last ping; it raises the
// card on Today.
func TestReminderNeeds3HoursAndNews(t *testing.T) {
	r := newDayRig(t, ist7("09:00"))
	c := r.add(cards.Card{Question: "Ship the page roles?", Goal: "goal:g1"})
	r.at(ist7("09:00"))
	if got := r.pings.take(); len(got) != 1 {
		t.Fatalf("first ping = %+v", got)
	}
	news := func(at string) {
		r.clock.set(ist7(at))
		r.add(cards.Card{Question: "And the logs at " + at + "?", Goal: "goal:g1"})
		r.pings.take() // the new card's own ping
	}
	news("09:30")
	r.at(ist7("09:31"))
	if got := r.pings.take(); len(got) != 0 {
		t.Fatalf("a reminder within 3 hours: %+v", got)
	}
	r.at(ist7("12:00"))
	got := r.pings.take()
	if len(got) != 1 || !got[0].Reminder || got[0].Card != c.ID {
		t.Fatalf("3 hours on, with news = %+v, want the reminder", got)
	}
	if r.card(c.ID).Reminded.IsZero() {
		t.Error("the reminder didn't raise the card")
	}
	r.at(ist7("15:00"))
	if got := r.pings.take(); len(got) != 0 {
		t.Fatalf("a reminder with no news: %+v", got)
	}
	news("15:10")
	r.at(ist7("15:11"))
	if got := r.pings.take(); len(got) != 1 || !got[0].Reminder {
		t.Fatalf("3 hours on with news again = %+v", got)
	}

	late := newDayRig(t, ist7("19:00"))
	lc := late.add(cards.Card{Question: "Ship the page roles?", Goal: "goal:g1"})
	late.at(ist7("19:00"))
	late.pings.take()
	late.clock.set(ist7("19:30"))
	late.add(cards.Card{Question: "And the logs?", Goal: "goal:g1"})
	late.at(ist7("23:00"))
	if got := late.pings.take(); len(got) != 0 {
		t.Errorf("a reminder outside his hours: %+v", got)
	}
	if late.card(lc.ID).Reminded.IsZero() == false {
		t.Error("reminded outside his hours")
	}
}

// answerAt answers a card on track as he does on Today, at t.
func (r *dayRig) answerAt(q, track, answer string, t time.Time) {
	r.t.Helper()
	r.clock.set(t)
	c := r.add(cards.Card{Track: track, Question: q})
	if _, err := cards.Answer(r.home, c.ID, answer, "", cards.InToday, t); err != nil {
		r.t.Fatal(err)
	}
}

// Earned trust suggests a lower level only past its threshold (12 answers
// in 2 weeks, 11 of every 12 Drover's pick), inside his hours, once; his
// Yes sets the level in tracks.yaml.
func TestTrustSuggestionOnlyPastThreshold(t *testing.T) {
	r := newDayRig(t, ist7("10:00"))
	for i := range 11 {
		r.answerAt("Re-review it?", "reviews", "Do it", ist7("10:00").Add(-time.Duration(i+1)*24*time.Hour))
	}
	r.at(ist7("10:00"))
	trustCard := func() *cards.Card {
		all, _ := cards.Load(r.home)
		for _, c := range all {
			if c.Source == cards.SourceDay+"trust-reviews" {
				return &c
			}
		}
		return nil
	}
	if c := trustCard(); c != nil {
		t.Fatalf("11 answers raised %q", c.Question)
	}
	r.answerAt("Re-review that one?", "reviews", "Wait", ist7("10:30"))
	r.at(ist7("23:30"))
	if c := trustCard(); c != nil {
		t.Fatal("a trust card came outside his hours")
	}
	r.at(ist7("09:00").Add(24 * time.Hour))
	c := trustCard()
	if c == nil {
		t.Fatal("11 of 12 raised no card")
	}
	if c.Question != "Let Reviews go ahead unless you stop it?" || !strings.Contains(c.Note, "You picked the same 11 times out of 12. The one miss:") {
		t.Errorf("the card = %q / %q", c.Question, c.Note)
	}
	r.at(ist7("09:30").Add(24 * time.Hour))
	if all, _ := cards.Load(r.home); countSource(all, cards.SourceDay+"trust-reviews") != 1 {
		t.Error("a second trust card")
	}
	if _, err := cards.Answer(r.home, c.ID, "Yes", "", cards.InToday, r.clock.now()); err != nil {
		t.Fatal(err)
	}
	r.at(ist7("09:31").Add(24 * time.Hour))
	ts, _ := tracks.Load(r.home)
	if ts[0].LevelOf() != tracks.Ahead {
		t.Errorf("after his Yes, Reviews = %q", ts[0].LevelOf())
	}
}

func countSource(all []cards.Card, src string) int {
	n := 0
	for _, c := range all {
		if c.Source == src {
			n++
		}
	}
	return n
}

// The day: the morning card at the start of his hours with the goals to
// pick, once; the evening note pinged at their end, the morning card gone;
// Friday at 17:00 the parked goals to close. Closing keeps the goal and
// its cards for Reopen.
func TestTheDaysCards(t *testing.T) {
	r := newDayRig(t, ist7("07:00"))
	friday := time.Date(2026, 12, 11, 0, 0, 0, 0, ist)
	if err := goals.Change(r.home, func(f *goals.File) error {
		f.Goals = append(f.Goals,
			goals.Goal{ID: "g1", Track: "reviews", Title: "Connect pages", State: goals.Active, Card: "c1"},
			goals.Goal{ID: "g2", Track: "bugs", Title: "Server build split", State: goals.Parked, Approved: ist7("07:00").Add(-40 * 24 * time.Hour),
				Parked: ist7("07:00").Add(-38 * 24 * time.Hour), Updated: ist7("07:00").Add(-38 * 24 * time.Hour)})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	start := r.add(cards.Card{Kind: cards.Start, Question: "Start: Connect pages?", Goal: "goal:g1", Options: []string{"Start"}, Track: "reviews"})
	parkedCard := r.add(cards.Card{Question: "Keep the split?", Goal: "goal:g2", Track: "reviews"})
	r.at(ist7("07:30"))
	st, _ := levels.Load(r.home)
	if st.Day("2026-12-07").Morning != "" {
		t.Fatal("a morning card before his hours")
	}
	r.at(ist7("08:30"))
	st, _ = levels.Load(r.home)
	morning := st.Day("2026-12-07").Morning
	if morning == "" {
		t.Fatal("no morning card at 08:30")
	}
	m := r.card(morning)
	if m.Items[0].Ref != "goal:g1" || m.Question != "Make this your top goal today?" {
		t.Errorf("the morning card = %+v", m)
	}
	if _, err := cards.Answer(r.home, morning, "Go", "", cards.InToday, ist7("08:40")); err != nil {
		t.Fatal(err)
	}
	r.at(ist7("08:41"))
	st, _ = levels.Load(r.home)
	if top := st.Day("2026-12-07").Top; len(top) != 1 || top[0] != "goal:g1" {
		t.Errorf("top = %v", top)
	}
	r.at(ist7("09:00"))
	if all, _ := cards.Load(r.home); countSource(all, cards.SourceDay+"morning-2026-12-07") != 1 {
		t.Error("a second morning card")
	}

	r.add(cards.Card{Track: "delight", Question: "Re-run the spec?"})
	r.at(ist7("15:00"))
	r.pings.take()
	r.at(ist7("22:30"))
	got := r.pings.take()
	if len(got) != 1 || got[0].Title != "What I did without asking today" {
		t.Fatalf("evening pings = %+v", got)
	}
	_ = start

	r.at(friday.Add(16*time.Hour + 59*time.Minute))
	if all, _ := cards.Load(r.home); countSource(all, cards.SourceDay+"friday-2026-w50") != 0 {
		t.Fatal("the Friday card came before 17:00")
	}
	r.at(friday.Add(17 * time.Hour))
	st, _ = levels.Load(r.home)
	fid := st.Fridays["2026-w50"]
	if fid == "" {
		t.Fatal("no Friday card at 17:00")
	}
	fc := r.card(fid)
	if fc.Question != "Close these parked goals?" || len(fc.Items) != 1 || fc.Items[0].Ref != "goal:g2" || fc.Options[0] != "Close 1" {
		t.Fatalf("the Friday card = %+v", fc)
	}
	if _, err := cards.Answer(r.home, fid, "Close 1", "", cards.InToday, r.clock.now()); err != nil {
		t.Fatal(err)
	}
	r.at(friday.Add(17*time.Hour + time.Minute))
	f, _ := goals.Load(r.home)
	if g := f.Goal("g2"); g.State != goals.Closed || len(g.ClosedCards) != 1 {
		t.Fatalf("after Close 1: %+v", g)
	}
	if c := r.card(parkedCard.ID); c.State != cards.Withdrawn {
		t.Errorf("the closed goal's card = %s", c.State)
	}
	if err := r.eng.Reopen("g2"); err != nil {
		t.Fatal(err)
	}
	f, _ = goals.Load(r.home)
	if g := f.Goal("g2"); g.State != goals.Parked {
		t.Errorf("after Reopen: %s", g.State)
	}
	if c := r.card(parkedCard.ID); c.State != cards.Open {
		t.Errorf("after Reopen its card = %s", c.State)
	}
	r.at(friday.Add(3 * 24 * time.Hour).Add(9 * time.Hour))
	if c := r.card(fid); c.State == cards.Open {
		t.Error("last week's Friday card is still open")
	}
}

// Tells you after on a goal's Start card: ox starts it and lists it; his
// Undo stops what started.
func TestTellsYouAfterStartsAndUndoStops(t *testing.T) {
	r := newRig(t, []turn{{stream: stepsDone, edit: "README.md", sleep: 30}})
	if err := os.WriteFile(filepath.Join(r.home, "tracks.yaml"), []byte("tracks:\n  - name: ox\n    level: after\n    match: [ox]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	g := r.goal()
	f := r.until("the run starts on its own", r.state(g.ID+"-1", goals.Working))
	start := r.card(g.Card)
	if !start.ByOx() || start.AnsweredIn != cards.InAfter {
		t.Fatalf("the Start card = %+v", start)
	}
	if f.Goal(g.ID).Approved.IsZero() {
		t.Fatal("the goal isn't approved")
	}
	e := levels.BuildEvening(time.Now(), levels.DefaultHours, []cards.Card{start}, nil, f.Goals)
	if !e.Empty() && e.Lines[0].Undo != "/cards/"+start.ID+"/undo" {
		t.Errorf("the evening line = %+v", e.Lines)
	}
	if err := r.eng.UndoAuto(start); err != nil {
		t.Fatal(err)
	}
	f = r.until("the goal stops", func(f goals.File) bool { return f.Goal(g.ID).State == goals.Stopped })
	if r.card(g.Card).Undone.IsZero() {
		t.Error("the card isn't marked undone")
	}
	if err := r.eng.UndoAuto(r.card(g.Card)); err == nil {
		t.Error("undid twice")
	}
}

// A card Drover moved to a track that goes ahead or tells him after still
// waits for his answer: a move never lets ox answer what he'd be asked.
// A card raised there goes, as the track's level says.
func TestAMovedCardWaitsForHim(t *testing.T) {
	r := newDayRig(t, ist7("10:00"))
	moved := r.add(cards.Card{Track: "reviews", Goal: goals.Key("g3"), Question: "Start the login fix?"})
	ahead := r.add(cards.Card{Track: "reviews", Goal: goals.Key("g4"), Question: "Start the signup fix?"})
	r.at(ist7("10:00"))
	if _, err := cards.Retrack(r.home, goals.Key("g3"), "delight", r.clock.now()); err != nil {
		t.Fatal(err)
	}
	if _, err := cards.Retrack(r.home, goals.Key("g4"), "bugs", r.clock.now()); err != nil {
		t.Fatal(err)
	}
	plain := r.add(cards.Card{Track: "delight", Question: "Re-run the flaky spec?"})
	for _, at := range []string{"10:01", "10:20", "11:00"} {
		r.at(ist7(at))
	}
	for _, c := range []cards.Card{moved, ahead} {
		if got := r.card(c.ID); got.State != cards.Open || !got.GoesAt.IsZero() || got.Stopped.IsZero() {
			t.Errorf("moved card %q on %s: %s, goes at %v; want open, waiting for him", got.Question, got.Track, got.State, got.GoesAt)
		}
	}
	if got := r.card(plain.ID); !got.ByOx() {
		t.Errorf("the card raised on the tells-you-after track = %+v", got)
	}
}

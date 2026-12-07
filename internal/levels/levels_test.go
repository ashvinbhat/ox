package levels

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/drover"
	"github.com/ashvinbhat/ox/internal/goals"
	"github.com/ashvinbhat/ox/internal/tracks"
)

var ist = func() *time.Location {
	l, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		panic(err)
	}
	return l
}()

// at is a time on Monday 7 Dec 2026, IST.
func at(clock string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", "2026-12-07 "+clock, ist)
	if err != nil {
		panic(err)
	}
	return t
}

// His hours default to 8:30 to 22:30 IST, both ends counted to the minute;
// hours he sets are checked.
func TestHours(t *testing.T) {
	h := State{}.HoursOr()
	for clock, in := range map[string]bool{"08:29": false, "08:30": true, "13:00": true, "22:30": true, "22:31": false, "03:00": false} {
		if h.In(at(clock)) != in {
			t.Errorf("%s in hours = %v, want %v", clock, !in, in)
		}
	}
	if h.Words() != "8:30 to 22:30 IST, every day" {
		t.Errorf("words = %q", h.Words())
	}
	if !h.EndOn(at("10:00")).Equal(at("22:30")) || !h.StartOn(at("23:00")).Equal(at("08:30")) {
		t.Errorf("ends = %v %v", h.StartOn(at("23:00")), h.EndOn(at("10:00")))
	}
	if h.Week(at("10:00")) != "2026-w50" || h.Day(at("23:59")) != "2026-12-07" {
		t.Errorf("week %s, day %s", h.Week(at("10:00")), h.Day(at("23:59")))
	}
	for _, bad := range []Hours{{Start: "8", End: "22:30"}, {Start: "22:00", End: "08:00"}, {Start: "09:00", End: "09:30"}, {Start: "09:00", End: "18:00", Zone: "Mars/Base"}} {
		if err := bad.Check(); err == nil {
			t.Errorf("Check took %+v", bad)
		}
	}
	home := t.TempDir()
	got, err := SetHours(home, Hours{Start: "9:00", End: "21:15"}, at("10:00"))
	if err != nil || got != (Hours{Start: "09:00", End: "21:15", Zone: "Asia/Kolkata"}) {
		t.Fatalf("SetHours = %+v, %v", got, err)
	}
	st, _ := Load(home)
	if st.HoursOr() != got {
		t.Errorf("hours read back = %+v", st.HoursOr())
	}
}

func call(id, track, q string, opts ...string) cards.Card {
	if len(opts) == 0 {
		opts = []string{"Yes", "No"}
	}
	return cards.Card{ID: id, Kind: cards.Call, Track: track, Question: q, Options: opts, State: cards.Open, Noted: opts[0]}
}

// "Didn't need to ask me" makes a rule for that kind of card on its track:
// one like it (other numbers, other names in quotes) matches, on that
// track only, never the card he said it on; a card that always asks makes
// none and matches none. Undo takes it back.
func TestRulesStopThatKindOnThatTrack(t *testing.T) {
	home := t.TempDir()
	said := call("c1", "reviews", `Snooze the backend#7090 review for "Neeraj"?`)
	r, err := AddRule(home, said, "reviews", "Reviews", at("10:00"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.Now, "Drover's pick") {
		t.Errorf("now = %q", r.Now)
	}
	if again, err := AddRule(home, said, "reviews", "Reviews", at("10:01")); err != nil || again.ID != r.ID {
		t.Errorf("the same rule twice = %+v, %v", again, err)
	}
	st, _ := Load(home)
	like := call("c2", "reviews", `Snooze the backend#7533 review for "Sanchit"?`)
	if m := Match(st.Rules, like, "reviews"); m == nil || m.ID != r.ID {
		t.Errorf("a card like it didn't match: %+v", m)
	}
	if Match(st.Rules, like, "oncall") != nil {
		t.Error("the rule matched on another track")
	}
	if Match(st.Rules, said, "reviews") != nil {
		t.Error("the rule matched the card he said it on")
	}
	if Match(st.Rules, call("c3", "reviews", "Merge it?"), "reviews") != nil {
		t.Error("the rule matched another kind of question")
	}
	send := cards.Card{ID: "c4", Kind: cards.Send, Track: "reviews", Question: `Snooze the backend#7090 review for "Neeraj"?`, Text: "x", Options: []string{"Send"}}
	if _, err := AddRule(home, send, "reviews", "Reviews", at("10:02")); err == nil {
		t.Error("a Send made a rule")
	}
	byHand := append(append([]Rule{}, st.Rules...), Rule{ID: "r9", Track: "reviews", Topic: TopicOf(send), Card: "c99"})
	if Match(byHand, send, "reviews") != nil {
		t.Error("a rule matched a Send")
	}
	if _, err := AddRule(home, call("c5", "", "Rename it?"), "", "", at("10:03")); err == nil {
		t.Error("a card with no track made a rule")
	}
	if err := UndoRuleFor(home, "c1", at("11:00")); err != nil {
		t.Fatal(err)
	}
	st, _ = Load(home)
	if Match(st.Rules, like, "reviews") != nil {
		t.Error("the rule still matches after Undo that")
	}
}

// answered is a card he (or ox) answered on track at t.
func answered(id, track, noted, answer, where string, t time.Time) cards.Card {
	c := call(id, track, "Re-run spec "+id+"?", noted, "other")
	c.State, c.Answer, c.AnsweredIn, c.AnsweredAt = cards.Answered, answer, where, t
	return c
}

// Earned trust suggests the next level down only past its threshold: 12
// answers or more in 2 weeks, at least 11 of every 12 what Drover would
// have picked. The miss is said in plain words.
func TestTrustFiresOnlyPastThreshold(t *testing.T) {
	now := at("12:00")
	var all []cards.Card
	for i := range 11 {
		all = append(all, answered(fmt.Sprintf("c%d", i), "reviews", "Re-run", "Re-run", cards.InToday, now.Add(-time.Duration(i+1)*24*time.Hour)))
	}
	tl := Count(all, "reviews", time.Time{}, now)
	if _, ok := Next(tracks.Asks, tl); ok || tl.Total != 11 {
		t.Errorf("11 answers suggested a level: %+v", tl)
	}
	all = append(all, answered("c11", "reviews", "Re-run", "other", cards.InToday, now.Add(-time.Hour)))
	tl = Count(all, "reviews", time.Time{}, now)
	if l, ok := Next(tracks.Asks, tl); !ok || l != tracks.Ahead || tl.Agreed != 11 || tl.Total != 12 {
		t.Fatalf("11 of 12 = %+v → %q %v, want ahead", tl, l, ok)
	}
	if l, ok := Next(tracks.Ahead, tl); !ok || l != tracks.After {
		t.Errorf("from ahead = %q %v, want after", l, ok)
	}
	if _, ok := Next(tracks.After, tl); ok {
		t.Error("tells you after went lower")
	}
	c := Ask("reviews", "Reviews", tracks.Ahead, tl)
	if !strings.Contains(c.Note, "You picked the same 11 times out of 12. The one miss: on") || c.Source != cards.SourceDay+"trust-reviews" {
		t.Errorf("the card = %+v", c)
	}
	all = append(all, answered("c12", "reviews", "Re-run", "other", cards.InToday, now.Add(-time.Hour)))
	if _, ok := Next(tracks.Asks, Count(all, "reviews", time.Time{}, now)); ok {
		t.Error("11 of 13 suggested a level")
	}
	old := answered("c13", "reviews", "Re-run", "Re-run", cards.InToday, now.Add(-15*24*time.Hour))
	if tl := Count(append(all[:11:11], old), "reviews", time.Time{}, now); tl.Total != 11 {
		t.Errorf("an answer from 15 days ago counted: %+v", tl)
	}
	if tl := Count(all, "reviews", now.Add(-47*time.Hour), now); tl.Total != 3 {
		t.Errorf("counting since his last answer = %+v, want the 3 after it", tl)
	}
	if tl := Count(all, "oncall", time.Time{}, now); tl.Total != 0 {
		t.Errorf("another track's answers counted: %+v", tl)
	}
}

// The morning picks the goals one answer unblocks first, then the ones at
// work; what it didn't pick is folded with why.
func TestMorningTop(t *testing.T) {
	now := at("08:30")
	gs := []goals.Goal{
		{ID: "g1", Title: "Quiet one", State: goals.Active, Approved: now},
		{ID: "g2", Title: "At work", State: goals.Active, Approved: now, Runs: []goals.Run{{ID: "g2-1", N: 1, Title: "Fix", State: goals.Working}}},
		{ID: "g3", Title: "Needs an answer", State: goals.Active, Approved: now},
		{ID: "g4", Title: "Checking", State: goals.Active, Approved: now, Runs: []goals.Run{{ID: "g4-1", N: 1, State: goals.Checking}}},
		{ID: "g5", Title: "Parked", State: goals.Parked},
	}
	all := []cards.Card{{ID: "c1", Kind: cards.Call, State: cards.Open, Goal: "goal:g3", Question: "Which?", Options: []string{"A"}}}
	top, rest := Top(gs, all, nil, now)
	var refs []string
	for _, it := range top {
		refs = append(refs, it.Ref)
	}
	if strings.Join(refs, ",") != "goal:g3,goal:g4,goal:g2" || len(rest) != 1 || rest[0].Ref != "goal:g1" || !strings.HasPrefix(rest[0].Line, "ranked lower") {
		t.Fatalf("top %v, rest %+v", refs, rest)
	}
	c := MorningCard("2026-12-07", top, rest)
	if c.Question != "Make these your top 3 today?" || c.FoldLine != "Not picked: 1 goal, and why" || c.Options[0] != "Go" {
		t.Errorf("card = %+v", c)
	}
}

// Friday offers to close goals parked a week or more and untouched since;
// one he touched lately is kept, unticked.
func TestFridayParked(t *testing.T) {
	h := DefaultHours
	now := time.Date(2026, 12, 11, 17, 0, 0, 0, ist)
	gs := []goals.Goal{
		{ID: "g1", Title: "Old", State: goals.Parked, Parked: now.Add(-38 * 24 * time.Hour), Updated: now.Add(-38 * 24 * time.Hour)},
		{ID: "g2", Title: "Touched", State: goals.Parked, Parked: now.Add(-9 * 24 * time.Hour), Updated: time.Date(2026, 12, 8, 12, 0, 0, 0, ist)},
		{ID: "g3", Title: "Fresh", State: goals.Parked, Parked: now.Add(-2 * 24 * time.Hour), Updated: now.Add(-2 * 24 * time.Hour)},
		{ID: "g4", Title: "Active", State: goals.Active},
	}
	close, keep := Parked(gs, nil, h, now)
	if len(close) != 1 || close[0].Ref != "goal:g1" || close[0].Line != "parked 38 days" {
		t.Fatalf("close = %+v", close)
	}
	if len(keep) != 2 || !strings.Contains(keep[0].Line, "you touched it Tuesday") {
		t.Fatalf("keep = %+v", keep)
	}
	c := FridayCard(h.Week(now), close, keep)
	if c.Options[0] != "Close 1" || c.Options[1] != "Keep all" {
		t.Errorf("options = %v", c.Options)
	}
}

// The evening note lists what ox did without asking that day, each with
// its Undo: Drover's just-does-it acts, a Tells-you-after answer, a
// Goes-ahead one, a rule's, a card closed because its PR merged; and the
// quiet runs the engine restarted, as a count. Sends, merges and deletes
// never reach it: ox never answers them.
func TestTellsYouAfterShowsInTheEveningNote(t *testing.T) {
	h := DefaultHours
	day := at("22:30")
	by := func(id, where string, t time.Time) cards.Card {
		c := answered(id, "delight", "Snooze it", "Snooze it", where, t)
		return c
	}
	undone := by("c4", cards.InAfter, at("13:00"))
	undone.Undone = at("14:00")
	merged := call("c5", "oncall", "Re-review backend#7101?")
	merged.State, merged.Auto, merged.Why, merged.Updated = cards.Withdrawn, true, "its PR merged", at("15:00")
	// Undone after the day's end, from the note he was reading: it stays
	// on that note, marked undone.
	late := call("c9", "delight", "Snooze the post?")
	late.Undone, late.OxAt, late.Noted = at("23:00"), at("18:00"), "Snooze"
	all := []cards.Card{
		by("c1", cards.InAfter, at("10:00")),
		by("c2", cards.InAhead, at("11:00")),
		by("c3", cards.InRule, at("12:00")),
		undone,
		merged,
		by("c6", cards.InAfter, at("22:40")), // after the day's end: tomorrow's note
		by("c7", cards.InAfter, at("08:00").Add(-24*time.Hour)),             // yesterday
		answered("c8", "delight", "Yes", "Yes", cards.InToday, at("12:00")), // his own answer
		late,
	}
	acts := []drover.Act{
		{ID: "a1", Kind: drover.ActMemory, State: drover.ActDone, Line: "Saved a memory", Done: at("09:00")},
		{ID: "a2", Kind: drover.ActSend, State: drover.ActUsed, Line: "Sent a comment", Done: at("09:30")},
	}
	gs := []goals.Goal{{ID: "g1", Runs: []goals.Run{{Log: []goals.Line{{At: at("16:00"), Text: "quiet 20m: restarted at step 2"}, {At: at("16:30"), Text: "step 2 done"}}}}}}
	e := BuildEvening(day, h, all, acts, gs)
	var got []string
	for _, l := range e.Lines {
		got = append(got, l.ID+":"+l.Undo)
	}
	want := "a1:/drover/acts/a1/undo,c1:/cards/c1/undo,c2:/cards/c2/undo,c3:/cards/c3/undo,c4:,c5:/cards/c5/keep,c9:"
	if strings.Join(got, ",") != want {
		t.Fatalf("lines = %v\nwant %s", got, want)
	}
	if !e.Lines[4].Undone || e.Restarts != 1 || e.Day != "2026-12-07" {
		t.Errorf("undone %v, restarts %d, day %s", e.Lines[4].Undone, e.Restarts, e.Day)
	}
	if !strings.Contains(e.Lines[2].Text, "after its 15-minute wait") || !strings.Contains(e.Lines[3].Text, "didn't need to ask") {
		t.Errorf("words = %q, %q", e.Lines[2].Text, e.Lines[3].Text)
	}
	start := cards.Card{Kind: cards.Start, Question: "Start the goal: Sample?", Answer: "Start", AnsweredIn: cards.InAfter}
	snooze := cards.Card{Kind: cards.Call, Question: "Re-review it?", Answer: "Later", AnsweredIn: cards.InRule}
	if got := autoWords(start); got != "Start the goal: Sample, on the track's level" {
		t.Errorf("start words = %q", got)
	}
	if got := autoWords(snooze); got != "Later: Re-review it, as you said ox didn't need to ask" {
		t.Errorf("rule words = %q", got)
	}
	if got := autoWords(late); got != "Snooze the post" {
		t.Errorf("undone words = %q", got)
	}
	if !strings.Contains(Never, "sends as you, merges, deletes, prod") {
		t.Errorf("never = %q", Never)
	}
}

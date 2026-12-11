package cards

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// What always asks, at every level: sends as him, merges, deletes, what
// only he knows, prod, money, a question with no buttons, Drover's own
// plan or settings, the day's cards and a run that broke. ox answering
// any of them on its own is refused by the store, whatever asked for it.
func TestStopsAlwaysAskAtEveryLevel(t *testing.T) {
	home := t.TempDir()
	always := []Card{
		{Kind: Send, Question: "Post this?", Text: "hi", Thread: "local_s"},
		{Kind: Delete, Question: "Delete the branch?", Options: []string{"Delete it", "Keep it"}},
		{Kind: Fact, Question: "Which org is the QA one?", Options: []string{"o1", "o2"}},
		{Kind: Call, Question: "Restart the worker?", Options: []string{"Restart", "Wait"}, Always: "prod"},
		{Kind: Call, Question: "Rerun the suite?", Options: []string{"Rerun", "Wait"}, Always: "money"},
		{Kind: Call, Question: "Backfill the ad sets on prod?", Options: []string{"Backfill", "Wait"}},
		{Kind: Call, Question: "Roll the fix to production now?", Options: []string{"Roll it", "Wait"}},
		{Kind: Start, Question: "Upgrade the plan for more seats?", Options: []string{"Start"}},
		{Kind: Call, Question: "Spend $40 on more credits?", Options: []string{"Yes", "No"}},
		{Kind: Call, Question: "Which name?"},
		{Kind: Start, Question: "Go with this plan?", Options: []string{"Go"}, Label: "Plan"},
		{Kind: Call, Question: "Make these your top 3 today?", Options: []string{"Go"}, Source: SourceDay + "morning-2026-12-07"},
		{Kind: Call, Question: "The run broke twice: look?", Options: []string{"Look"}, Source: SourceEngine + "g1-1"},
		{Kind: Start, Question: "Start the goal: keep the role?", Options: []string{"Start", "Change the brief first"}, Label: BriefLabel, Source: SourceEngine + "g4-2"},
	}
	for _, c := range always {
		if c.Thread == "" && c.Source == "" {
			c.Source = SourceCLI
		}
		c = mustAdd(t, home, c, now)
		if AlwaysAsks(c) == "" {
			t.Errorf("%s %q doesn't always ask", c.Kind, c.Question)
		}
		for _, where := range []string{InAhead, InAfter, InRule} {
			if _, err := GoWithPick(home, c.ID, where, "r1", now.Add(time.Hour)); !errors.Is(err, ErrAlwaysAsks) {
				t.Errorf("ox answered %s %q %s: %v", c.Kind, c.Question, where, err)
			}
		}
		if _, err := GoAhead(home, c.ID, now.Add(15*time.Minute), now); !errors.Is(err, ErrAlwaysAsks) {
			t.Errorf("%q counts down: %v", c.Question, err)
		}
		if got := mustGet(t, home, c.ID); got.State != Open {
			t.Errorf("%q = %s, want open", c.Question, got.State)
		}
	}
	if why := AlwaysAsks(Card{Kind: Start, Question: "Start the quick: keep the role?", Options: []string{"Start"}, Source: SourceEngine + "g4-1"}); why != "" {
		t.Errorf("a run's plain Start card always asks: %s", why)
	}
	plain := mustAdd(t, home, Card{Kind: Call, Question: "Re-run the flaky spec?", Options: []string{"Re-run it", "Leave it"}, Source: SourceCLI}, now)
	if why := AlwaysAsks(plain); why != "" {
		t.Fatalf("a plain Call always asks: %s", why)
	}
	c, err := GoWithPick(home, plain.ID, InAfter, "", now)
	if err != nil || c.Answer != "Re-run it" || !c.ByOx() {
		t.Fatalf("GoWithPick = %+v, %v", c, err)
	}
}

// Only ox answers on its own: an answer given from a page or the CLI that
// claims to be ox's is refused.
func TestOnlyOxAnswersOnItsOwn(t *testing.T) {
	home := t.TempDir()
	c := mustAdd(t, home, Card{Kind: Call, Question: "Re-run?", Options: []string{"Yes", "No"}, Source: SourceCLI}, now)
	for _, where := range []string{InAhead, InAfter, InRule} {
		if _, err := Answer(home, c.ID, "Yes", "", where, now); err == nil {
			t.Errorf("Answer took where %q", where)
		}
	}
	if _, err := GoWithPick(home, c.ID, InToday, "", now); err == nil {
		t.Error("GoWithPick took an answer from Today")
	}
}

// Goes ahead: the card goes with Drover's pick once its 15 minutes are
// up, not before; Stop cancels it, and it waits for his answer.
func TestGoesAheadWaitsAndStopCancels(t *testing.T) {
	home := t.TempDir()
	add := func(q string) Card {
		return mustAdd(t, home, Card{Kind: Call, Question: q, Options: []string{"Go", "Wait"}, Source: SourceCLI}, now)
	}
	going, stopped := add("Re-run the spec?"), add("Snooze the review?")
	for _, c := range []Card{going, stopped} {
		if _, err := GoAhead(home, c.ID, now.Add(15*time.Minute), now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := GoWithPick(home, going.ID, InAhead, "", now.Add(14*time.Minute)); err == nil {
		t.Fatal("it went before its 15 minutes were up")
	}
	if _, err := GoWithPick(home, going.ID, InAhead, "", now.Add(time.Minute)); err == nil {
		t.Fatal("it went after a minute")
	}
	if _, err := StopAhead(home, stopped.ID, now.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := GoWithPick(home, stopped.ID, InAhead, "", now.Add(time.Hour)); err == nil {
		t.Fatal("a card he stopped went anyway")
	}
	if _, err := GoAhead(home, stopped.ID, now.Add(2*time.Hour), now.Add(time.Hour)); !errors.Is(err, ErrAlwaysAsks) {
		t.Fatalf("a card he stopped counted down again: %v", err)
	}
	c, err := GoWithPick(home, going.ID, InAhead, "", now.Add(15*time.Minute))
	if err != nil || c.Answer != "Go" || c.AnsweredIn != InAhead {
		t.Fatalf("at 15 minutes = %+v, %v", c, err)
	}
	if s := mustGet(t, home, stopped.ID); s.State != Open || s.Stopped.IsZero() || !s.GoesAt.IsZero() {
		t.Errorf("the stopped card = %+v", s)
	}
}

// Undo of ox's own answer puts the card back for his answer, saying so,
// and it never counts down again; it's undone once.
func TestReopenUndoesOxsAnswer(t *testing.T) {
	home := t.TempDir()
	c := mustAdd(t, home, Card{Kind: Call, Question: "Snooze it?", Options: []string{"Snooze", "Keep"}, Source: SourceCLI}, now)
	if _, err := GoWithPick(home, c.ID, InAfter, "", now); err != nil {
		t.Fatal(err)
	}
	c, err := Reopen(home, c.ID, "You undid it.", false, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if c.State != Open || c.Undone.IsZero() || !c.OxAt.Equal(now) || c.Stopped.IsZero() || c.Answer != "" || c.TakenBack != "You undid it." {
		t.Fatalf("after Reopen: %+v", c)
	}
	if _, err := GoWithPick(home, c.ID, InAfter, "", now.Add(2*time.Hour)); err != nil {
		t.Fatalf("a Tells-you-after card he undid goes again only by its level, and stays undoable: %v", err)
	}
	if _, err := Reopen(home, c.ID, "x", false, now.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := Reopen(home, c.ID, "x", false, now.Add(3*time.Hour)); err == nil {
		t.Error("reopened an open card")
	}
}

// The morning card's list keeps its count: a reorder or a swap with one
// not picked. Friday's takes any of its goals but at least one, and its
// Close button counts them.
func TestSetItems(t *testing.T) {
	home := t.TempDir()
	items := []Item{{Ref: "goal:g1", Title: "One"}, {Ref: "goal:g2", Title: "Two"}}
	rest := []Item{{Ref: "goal:g3", Title: "Three"}}
	m := mustAdd(t, home, Card{Kind: Call, Question: "Make these your top 2 today?", Items: items, Folded: rest, Options: []string{"Go"}, Source: SourceDay + "morning-2026-12-07"}, now)
	if _, err := SetItems(home, m.ID, []string{"goal:g3"}, now); err == nil {
		t.Error("the morning card took one goal for two")
	}
	if _, err := SetItems(home, m.ID, []string{"goal:g1", "goal:g1"}, now); err == nil {
		t.Error("the morning card took a goal twice")
	}
	if _, err := SetItems(home, m.ID, []string{"goal:g1", "goal:g9"}, now); err == nil {
		t.Error("the morning card took a goal it doesn't list")
	}
	c, err := SetItems(home, m.ID, []string{"goal:g3", "goal:g1"}, now)
	if err != nil || c.Items[0].Ref != "goal:g3" || c.Items[1].Ref != "goal:g1" || len(c.Folded) != 1 || c.Folded[0].Ref != "goal:g2" {
		t.Fatalf("swap = %+v %+v, %v", c.Items, c.Folded, err)
	}
	f := mustAdd(t, home, Card{Kind: Call, Question: "Close these parked goals?", Items: items, Folded: rest, Options: []string{"Close 2", "Keep all"}, Source: SourceDay + "friday-2026-w49"}, now)
	c, err = SetItems(home, f.ID, []string{"goal:g1", "goal:g2", "goal:g3"}, now)
	if err != nil || len(c.Items) != 3 || c.Options[0] != "Close 3" {
		t.Fatalf("friday = %+v, %v", c, err)
	}
	if _, err := SetItems(home, f.ID, nil, now); err == nil {
		t.Error("friday took none to close")
	}
}

// Keep puts back a card ox closed when its PR merged, and Sync leaves it
// open after that.
func TestKeepAfterOxClosedIt(t *testing.T) {
	home := t.TempDir()
	c := mustAdd(t, home, Card{Kind: Call, Question: "Re-review it?", Options: []string{"Start"}, Thread: "local_k"}, now)
	ended := func(x Card) string { return "its PR merged" }
	if err := Sync(home, Sources{Ended: ended}, now); err != nil {
		t.Fatal(err)
	}
	if got := mustGet(t, home, c.ID); got.State != Withdrawn || !got.Auto {
		t.Fatalf("after Sync: %+v", got)
	}
	if _, err := Keep(home, c.ID, now); err != nil {
		t.Fatal(err)
	}
	if err := Sync(home, Sources{Ended: ended}, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := mustGet(t, home, c.ID); got.State != Open || got.Kept.IsZero() {
		t.Errorf("Sync closed a card he kept: %+v", got)
	}
}

// A card notes Drover's pick when it's raised, before he answers.
func TestCardNotesDroversPick(t *testing.T) {
	home := t.TempDir()
	c := mustAdd(t, home, Card{Kind: Call, Question: "Which?", Options: []string{"This", "That"}, Source: SourceCLI}, now)
	if c.Noted != "This" {
		t.Errorf("noted = %q", c.Noted)
	}
	c, _ = Answer(home, c.ID, "That", "", InToday, now)
	if c.Noted != "This" || c.Answer != "That" {
		t.Errorf("after his answer: noted %q, answer %q", c.Noted, c.Answer)
	}
	if !strings.Contains(c.Reply(), "That") {
		t.Errorf("reply = %q", c.Reply())
	}
}

func mustGet(t *testing.T, home, id string) Card {
	t.Helper()
	c, err := Get(home, id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// Retrack moves a goal's open cards to another track, and each waits for
// his answer there: no countdown, stopped, whatever that track's level.
func TestRetrackedCardsWaitForHim(t *testing.T) {
	home := t.TempDir()
	c := mustAdd(t, home, Card{Kind: Start, Question: "Start the login fix?", Goal: "goal:g3", Track: "reviews", Options: []string{"Go"}}, now)
	if _, err := GoAhead(home, c.ID, now.Add(15*time.Minute), now); err != nil {
		t.Fatal(err)
	}
	other := mustAdd(t, home, Card{Kind: Fact, Question: "Which deck?", Goal: "goal:g4", Track: "reviews"}, now)
	ids, err := Retrack(home, "goal:g3", "delight", now.Add(time.Minute))
	if err != nil || len(ids) != 1 || ids[0] != c.ID {
		t.Fatalf("moved %v, %v", ids, err)
	}
	got := mustGet(t, home, c.ID)
	if got.Track != "delight" || got.Stopped.IsZero() || !got.GoesAt.IsZero() {
		t.Errorf("moved card = %+v", got)
	}
	if o := mustGet(t, home, other.ID); o.Track != "reviews" || !o.Stopped.IsZero() {
		t.Errorf("another goal's card moved: %+v", o)
	}
}

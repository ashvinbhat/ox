package web

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/drover"
	"github.com/ashvinbhat/ox/internal/goals"
	"github.com/ashvinbhat/ox/internal/levels"
	"github.com/ashvinbhat/ox/internal/tracks"
)

var ist = func() *time.Location {
	l, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		panic(err)
	}
	return l
}()

// dayNow is a Friday at 23:00 IST: after his hours, so the evening note
// shows, the week's Friday card waits, and the morning's is still open.
var dayNow = time.Date(2026, 12, 4, 23, 0, 0, 0, ist)

// dayFixture is Today with every piece levels and the day add: a card
// counting down, the morning's top 3, Friday's parked goals, a trust
// suggestion, ox's own answers in the evening note, a rule, a closed goal.
func dayFixture() Inputs {
	in := fixture()
	item := func(ref, title, line, track string) cards.Item {
		return cards.Item{Ref: ref, Title: title, Line: line, Track: track}
	}
	in.Cards = append(in.Cards,
		cards.Card{ID: "c20", Kind: cards.Call, State: cards.Open, Question: "Make these your top 3 today?", Source: cards.SourceDay + "morning-2026-12-04",
			Items:    []cards.Item{item("goal:g1", "Connect pages from chat", "a card waits on you", "Onboarding"), item("goal:g2", "Failure alerts", "its check runs now", "On-call"), item("goal:g3", "Decisions first", "working", "Reviews")},
			Folded:   []cards.Item{item("goal:g4", "Tidy the logs", "queued", "On-call")},
			FoldLine: "Not picked: 1 goal, and why", Options: []string{"Go"}, Created: dayNow.Add(-14 * time.Hour)},
		cards.Card{ID: "c21", Kind: cards.Call, State: cards.Open, Question: "Close these parked goals?", Source: cards.SourceDay + "friday-2026-w49",
			Items:   []cards.Item{item("goal:g5", "Server build split", "parked 38 days · branches kept", "On-call")},
			Folded:  []cards.Item{item("goal:g6", "Research citations", "parked 9 days · you touched it Tuesday", "Onboarding")},
			Options: []string{"Close 1", "Keep all"}, Created: dayNow.Add(-6 * time.Hour)},
		cards.Card{ID: "c22", Kind: cards.Call, State: cards.Open, Track: "reviews", Question: "Let Reviews go ahead unless you stop it?", Source: cards.SourceDay + "trust-reviews",
			Note: "You picked the same 11 times out of 12.", Options: []string{"Yes", "Not yet"}, Created: dayNow.Add(-time.Hour)},
		cards.Card{ID: "c23", Kind: cards.Call, State: cards.Open, Track: "delight", Question: "Re-run the flaky persona spec?", Options: []string{"Re-run it", "Leave it"},
			GoesAt: dayNow.Add(10 * time.Minute), Source: cards.SourceCLI, Created: dayNow.Add(-5 * time.Minute)},
		cards.Card{ID: "c24", Kind: cards.Call, State: cards.Answered, Track: "delight", Question: "Snooze the persona review?", Options: []string{"Snooze it", "Keep it"},
			Answer: "Snooze it", AnsweredIn: cards.InAfter, AnsweredAt: dayNow.Add(-2 * time.Hour), Source: cards.SourceCLI, Created: dayNow.Add(-3 * time.Hour)},
		cards.Card{ID: "c25", Kind: cards.Start, State: cards.Withdrawn, Auto: true, Track: "oncall", Question: "Re-review backend#7101?", Why: "its PR merged",
			Options: []string{"Start"}, Source: cards.SourceCLI, Created: dayNow.Add(-5 * time.Hour), Updated: dayNow.Add(-4 * time.Hour)},
	)
	in.Acts = []drover.Act{{ID: "a1", Kind: drover.ActMemory, State: drover.ActDone, Line: "Saved a memory: the QA org id", Done: dayNow.Add(-3 * time.Hour)}}
	in.Levels = levels.State{Rules: []levels.Rule{{ID: "r1", Track: "reviews", Topic: "Call: snooze the … review?", Kind: cards.Call, Question: "Snooze the backend#7090 review?",
		Card: "c9", Now: "ox goes with Drover's pick on this kind of card", Made: dayNow.Add(-48 * time.Hour), Skipped: 2}}}
	in.Goals = append(in.Goals, goals.Goal{ID: "g9", Track: "oncall", Title: "Server build split", State: goals.Closed, Why: "you closed it in the Friday review", Updated: dayNow.Add(-time.Hour)})
	in.Engine = true
	return in
}

// The day's cards lead Today, ahead of a card a reminder raised: the
// morning's answer orders the rest.
func TestTheDaysCardsLeadToday(t *testing.T) {
	in := dayFixture()
	in.Cards = append(in.Cards, cards.Card{ID: "c26", Kind: cards.Call, State: cards.Open, Track: "delight", Question: "Retry the import?",
		Options: []string{"Retry", "Leave it"}, Source: cards.SourceCLI, Created: dayNow.Add(-time.Hour), Reminded: dayNow.Add(-time.Minute)})
	td := BuildToday(in, "", dayNow)
	if td.Move == nil || td.Move.ID != "c20" || len(td.Also) < 2 || td.Also[0].ID != "c21" || td.Also[1].ID != "c26" {
		var got []string
		for _, v := range td.Also {
			got = append(got, v.ID)
		}
		t.Fatalf("move %v, then %v; want c20, then c21, c26", td.Move, got)
	}
}

// No dead ends in what levels and the day add: the Levels page, the day's
// cards, the countdown, the evening note and the archive's Reopen.
func TestNoDeadEndsInLevelsAndTheDay(t *testing.T) {
	s, _ := newServer(dayFixture())
	s.Now = func() time.Time { return dayNow }
	h := s.Handler()
	for path, wants := range map[string][]string{
		"/": {`data-card-do="stop">Stop</button>`, `<span class="crow-goes" data-goes="`, `data-items-mode="reorder"`, `data-items-mode="swap"`, `data-item-do="in"`,
			`data-item-check value="goal:g5" checked>`, `data-item-check value="goal:g6">`, "What I did without asking today",
			`data-post="/cards/c24/undo">Undo</button>`, `data-post="/cards/c25/keep">Undo</button>`, "Saved a memory: the QA org id</span></li>",
			"Never on this list: sends as you, merges, deletes, prod.", `data-post="/day/2026-12-04/seen">Got it</button>`},
		"/levels":  {"Let Reviews go ahead unless you stop it?", `data-answer="Yes"`, `data-post="/levels/rules/r1/undo">Undo that</button>`, "Now: ox goes with Drover&#39;s pick", "· 1 THIS WEEK"},
		"/archive": {`data-goal-do="reopen" data-goal="g9">Reopen</button>`, "ox answered “Snooze it”, on a track that tells you after"},
	} {
		rec := get(t, h, path)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d", path, rec.Code)
		}
		page := rec.Body.String()
		for _, want := range wants {
			if !strings.Contains(page, want) {
				t.Errorf("%s is missing %s", path, want)
			}
		}
		deadEnds(t, s, path, page)
	}
}

// A card that always asks has no "Didn't need to ask me": that kind can't
// stop, at any level.
func TestAlwaysAsksHasNoDidntNeed(t *testing.T) {
	s, _ := newServer(fixture())
	page := get(t, s.Handler(), "/").Body.String()
	send := element(page, strings.Index(page, `id="card-c2"`), "li")
	if send == "" {
		send = element(page, strings.Index(page, `id="card-c2"`), "section")
	}
	if strings.Contains(send, `data-card-do="unneeded"`) {
		t.Errorf("the Send card offers Didn't need to ask me:\n%s", send)
	}
	call := element(page, strings.Index(page, `id="card-c1"`), "section")
	if call == "" {
		call = element(page, strings.Index(page, `id="card-c1"`), "li")
	}
	if !strings.Contains(call, `data-card-do="unneeded"`) {
		t.Errorf("the Call card lost Didn't need to ask me:\n%s", call)
	}
}

// levelsHome is an ox home with tracks.yaml, comments and all.
func levelsHome(t *testing.T) (*Server, string) {
	t.Helper()
	s, home := storeServer(t, fixture())
	yaml := "# my tracks\ntracks:\n  - name: Onboarding # the big one\n    match: [linkedin]\n  - name: Reviews\n    match: [review]\n"
	if err := os.WriteFile(filepath.Join(home, "tracks.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	s.Now = func() time.Time { return dayNow }
	return s, home
}

// Setting a track's level writes tracks.yaml, keeping his comments; a
// level that isn't one is refused.
func TestSetLevelFromTheLevelsPage(t *testing.T) {
	s, home := levelsHome(t)
	if rec := postJSON(t, s, "/levels/tracks/reviews", map[string]string{"level": "after"}); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Reviews: Tells you after.") {
		t.Fatalf("set the level = %d %s", rec.Code, rec.Body)
	}
	ts, err := tracks.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	if ts[1].LevelOf() != tracks.After || ts[0].LevelOf() != tracks.Asks {
		t.Errorf("levels = %q %q, want asks then after", ts[0].LevelOf(), ts[1].LevelOf())
	}
	b, _ := os.ReadFile(filepath.Join(home, "tracks.yaml"))
	if !strings.Contains(string(b), "# my tracks") || !strings.Contains(string(b), "# the big one") {
		t.Errorf("his comments went:\n%s", b)
	}
	if rec := postJSON(t, s, "/levels/tracks/reviews", map[string]string{"level": "yolo"}); rec.Code != http.StatusBadRequest {
		t.Errorf("a made-up level = %d, want 400", rec.Code)
	}
	if rec := postJSON(t, s, "/levels/tracks/nope", map[string]string{"level": "ahead"}); rec.Code != http.StatusBadRequest {
		t.Errorf("a missing track = %d, want 400", rec.Code)
	}
}

// His hours change from the Levels page; a time that isn't one is refused.
func TestSetHoursFromTheLevelsPage(t *testing.T) {
	s, home := levelsHome(t)
	if rec := postJSON(t, s, "/levels/hours", map[string]string{"start": "09:00", "end": "21:00"}); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "9:00 to 21:00 IST") {
		t.Fatalf("set hours = %d %s", rec.Code, rec.Body)
	}
	st, _ := levels.Load(home)
	if h := st.HoursOr(); h.Start != "09:00" || h.End != "21:00" || h.Zone != "Asia/Kolkata" {
		t.Errorf("hours = %+v", h)
	}
	if rec := postJSON(t, s, "/levels/hours", map[string]string{"start": "25:00", "end": "21:00"}); rec.Code != http.StatusBadRequest {
		t.Errorf("hour 25 = %d, want 400", rec.Code)
	}
}

// "Didn't need to ask me" makes a rule for that kind on the card's track,
// shown on Levels; "Undo that" takes it back. A card that always asks
// makes none.
func TestDidntNeedMakesARuleAndUndoThatTakesItBack(t *testing.T) {
	s, home := levelsHome(t)
	call := addCard(t, home, cards.Card{Kind: cards.Call, Track: "reviews", Question: "Snooze the backend#7090 review?", Options: []string{"Snooze it", "Keep it"}})
	rec := postJSON(t, s, "/cards/"+call.ID+"/unneeded", map[string]bool{"on": true})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "From now on") {
		t.Fatalf("unneeded = %d %s", rec.Code, rec.Body)
	}
	st, _ := levels.Load(home)
	if len(st.Rules) != 1 || st.Rules[0].Track != "reviews" || st.Rules[0].Card != call.ID {
		t.Fatalf("rules = %+v", st.Rules)
	}
	if mustCard(t, home, call.ID).State != cards.Open {
		t.Error("the card he said it on stopped waiting for him")
	}
	s.Load = func(time.Time) Inputs {
		in := fromStore(home, fixture())(dayNow)
		in.Levels, _ = levels.Load(home)
		return in
	}
	s.refreshNow(dayNow)
	page := get(t, s.Handler(), "/levels").Body.String()
	if !strings.Contains(page, `data-post="/levels/rules/`+st.Rules[0].ID+`/undo">Undo that</button>`) {
		t.Errorf("Levels doesn't list the rule with Undo that")
	}
	if rec := postJSON(t, s, "/levels/rules/"+st.Rules[0].ID+"/undo", nil); rec.Code != http.StatusOK {
		t.Fatalf("undo that = %d %s", rec.Code, rec.Body)
	}
	st, _ = levels.Load(home)
	if len(st.Rules) != 0 || !mustCard(t, home, call.ID).Unneeded.IsZero() {
		t.Errorf("after Undo that: rules %+v, card unneeded %v", st.Rules, mustCard(t, home, call.ID).Unneeded)
	}
	send := addCard(t, home, cards.Card{Kind: cards.Send, Track: "reviews", Question: "Post this?", Text: "hi", Hash: cards.HashOf("hi"), Options: []string{"Send"}})
	rec = postJSON(t, s, "/cards/"+send.ID+"/unneeded", map[string]bool{"on": true})
	if !strings.Contains(rec.Body.String(), "No rule: this kind always asks") {
		t.Errorf("a Send made a rule: %s", rec.Body)
	}
	if st, _ := levels.Load(home); len(st.Rules) != 0 {
		t.Errorf("rules = %+v, want none for a Send", st.Rules)
	}
}

// Stop on a countdown keeps the card for his answer; Undo on ox's own
// answer brings the card back; Keep puts back a card ox closed when its
// PR merged; the morning's list changes before Go.
func TestCardActionsForLevelsAndTheDay(t *testing.T) {
	s, home := levelsHome(t)
	ahead := addCard(t, home, cards.Card{Kind: cards.Call, Track: "reviews", Question: "Re-run it?", Options: []string{"Re-run", "Leave"}})
	if _, err := cards.GoAhead(home, ahead.ID, dayNow.Add(levels.Ahead), dayNow); err != nil {
		t.Fatal(err)
	}
	if rec := postJSON(t, s, "/cards/"+ahead.ID+"/stop", nil); rec.Code != http.StatusOK {
		t.Fatalf("stop = %d %s", rec.Code, rec.Body)
	}
	if c := mustCard(t, home, ahead.ID); !c.GoesAt.IsZero() || c.Stopped.IsZero() || c.State != cards.Open {
		t.Errorf("after Stop: %+v", c)
	}
	if _, err := cards.GoWithPick(home, ahead.ID, cards.InAhead, "", dayNow.Add(time.Hour)); err == nil {
		t.Error("ox went with a card he stopped")
	}

	after := addCard(t, home, cards.Card{Kind: cards.Call, Track: "reviews", Question: "Snooze it?", Options: []string{"Snooze", "Keep"}})
	if _, err := cards.GoWithPick(home, after.ID, cards.InAfter, "", dayNow); err != nil {
		t.Fatal(err)
	}
	if rec := postJSON(t, s, "/cards/"+after.ID+"/undo", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "back for your answer") {
		t.Fatalf("undo = %d %s", rec.Code, rec.Body)
	}
	if c := mustCard(t, home, after.ID); c.State != cards.Open || c.Undone.IsZero() || c.Answer != "" {
		t.Errorf("after Undo: %+v", c)
	}
	if rec := postJSON(t, s, "/cards/"+after.ID+"/undo", nil); rec.Code == http.StatusOK {
		t.Error("undid twice")
	}

	merged := addCard(t, home, cards.Card{Kind: cards.Call, Track: "reviews", Question: "Re-review backend#7101?", Options: []string{"Start"}, Thread: "local_m"})
	ended := func(c cards.Card) string {
		if c.ID == merged.ID {
			return "its PR merged"
		}
		return ""
	}
	if err := cards.Sync(home, cards.Sources{Ended: ended}, dayNow); err != nil {
		t.Fatal(err)
	}
	if rec := postJSON(t, s, "/cards/"+merged.ID+"/keep", nil); rec.Code != http.StatusOK {
		t.Fatalf("keep = %d %s", rec.Code, rec.Body)
	}
	if c := mustCard(t, home, merged.ID); c.State != cards.Open || c.Kept.IsZero() {
		t.Errorf("after Keep: %+v", c)
	}

	morning := addCard(t, home, levels.MorningCard("2026-12-04",
		[]cards.Item{{Ref: "goal:g1", Title: "One"}, {Ref: "goal:g2", Title: "Two"}, {Ref: "goal:g3", Title: "Three"}},
		[]cards.Item{{Ref: "goal:g4", Title: "Four"}}))
	if rec := postJSON(t, s, "/cards/"+morning.ID+"/items", map[string][]string{"refs": {"goal:g2", "goal:g1", "goal:g4"}}); rec.Code != http.StatusOK {
		t.Fatalf("items = %d %s", rec.Code, rec.Body)
	}
	c := mustCard(t, home, morning.ID)
	if got := []string{c.Items[0].Ref, c.Items[1].Ref, c.Items[2].Ref}; strings.Join(got, ",") != "goal:g2,goal:g1,goal:g4" || len(c.Folded) != 1 || c.Folded[0].Ref != "goal:g3" {
		t.Errorf("after the swap: items %+v, folded %+v", c.Items, c.Folded)
	}
	if rec := postJSON(t, s, "/cards/"+morning.ID+"/items", map[string][]string{"refs": {"goal:g2"}}); rec.Code != http.StatusBadRequest {
		t.Errorf("a top 1 on a top-3 card = %d, want 400", rec.Code)
	}
}

// Got it folds the evening note away.
func TestGotItFoldsTheEveningNote(t *testing.T) {
	s, home := levelsHome(t)
	in := dayFixture()
	s.Load = func(time.Time) Inputs {
		in.Levels, _ = levels.Load(home)
		return in
	}
	if page := get(t, s.Handler(), "/").Body.String(); !strings.Contains(page, `id="evening"`) {
		t.Fatal("no evening note")
	}
	if rec := postJSON(t, s, "/day/2026-12-04/seen", nil); rec.Code != http.StatusOK {
		t.Fatalf("got it = %d %s", rec.Code, rec.Body)
	}
	if page := get(t, s.Handler(), "/").Body.String(); strings.Contains(page, `id="evening"`) {
		t.Error("the evening note stayed after Got it")
	}
	if rec := postJSON(t, s, "/day/nope/seen", nil); rec.Code != http.StatusNotFound {
		t.Errorf("a made-up day = %d, want 404", rec.Code)
	}
}

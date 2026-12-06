package web

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/crew"
	"github.com/ashvinbhat/ox/internal/engine"
	"github.com/ashvinbhat/ox/internal/goals"
)

const seedBrief = "Make the sync keep every page a member can see.\nRead sync.go first; the loop drops pages after the first."

// seedGoals writes two goals into home through an engine that never ticks:
// g1 approved, its first run on step 2 waiting on his card, its second
// queued after it, its third in review with a Merge card behind the first;
// g2 new, its Start card holding the brief.
func seedGoals(t *testing.T, home string) *engine.Engine {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	eng := engine.New(ctx, engine.Config{Home: home, Fly: stubFly{}})
	repo := t.TempDir()
	g1, err := eng.NewGoal(goals.Goal{Track: "onboarding", Title: "Every LinkedIn page syncs", EndState: "A member sees every page they admin.",
		DoneWhen: "The sync test covers two pages and passes.", Brief: seedBrief, Repo: repo},
		[]goals.RunSpec{{Title: "Fix the page loop", Steps: []string{"Find where pages drop", "Fix the loop", "Add a test"}},
			{Title: "Show the role per page", After: true}, {Title: "Tidy the sync logs"}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := cards.Answer(home, g1.Card, "Start", "", cards.InToday, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.Answered(c); err != nil {
		t.Fatal(err)
	}
	ask, err := cards.Add(home, cards.Card{Kind: cards.Call, Question: "Keep pages he only follows?", Options: []string{"Keep them", "Drop them"},
		Goal: g1.Key(), Track: "onboarding", Source: cards.SourceEngine + "g1-1"}, time.Now().Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	merge, err := cards.Add(home, cards.Card{Kind: cards.Merge, Question: "Merge scratch#7 into main?", Link: "https://github.com/example/scratch/pull/7",
		Go: "Opens the PR on GitHub, where you merge. ox never merges.", Goal: g1.Key(), Track: "onboarding", Source: cards.SourceEngine + "g1-3"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := goals.Change(home, func(f *goals.File) error {
		g := f.Goal(g1.ID)
		r := &g.Runs[0]
		r.State, r.Step, r.Results, r.Crew, r.Go, r.Started = goals.Waiting, 1, []string{"The sync keeps only the first page it sees."}, "x-g1-1", now, now.Add(-20*time.Minute)
		r.Card, r.Wait, r.Does = ask.ID, "Keep pages he only follows?", "ask"
		r.Logf(now.Add(-20*time.Minute), "started on Claude")
		r.Logf(now.Add(-8*time.Minute), "restarted: quiet for 10 minutes (1 of 2)")
		r.Answers = []goals.Answer{{Card: "c0", Question: "Page roles from the API or the cache?", Answer: "The API", Step: 0, At: now.Add(-15 * time.Minute)}}
		r3 := &g.Runs[2]
		r3.State, r3.Step, r3.PR, r3.Card, r3.Go = goals.Review, 1, "https://github.com/example/scratch/pull/7", merge.ID, now
		r3.Checks = []goals.Check{{Agent: "codex", Passed: true, Summary: "go test passes.", Started: now.Add(-3 * time.Minute), Ended: now.Add(-2 * time.Minute)}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.NewGoal(goals.Goal{Title: "Crew runs on Codex", EndState: "A run can work on Codex.", DoneWhen: "A Codex run opens a PR.",
		Brief: "Add the Codex adapter. Never an API key.", Repo: repo, Agent: "codex"}, nil); err != nil {
		t.Fatal(err)
	}
	return eng
}

// stubFly opens a chat for a run he flies, and lands it.
type stubFly struct{}

func (stubFly) Fly(engine.FlyRun) (string, error) { return "c-fly", nil }
func (stubFly) Land(string) (string, error)       { return "", nil }

// goalServer is Today over a temp ox home with the seeded goals and their
// engine.
func goalServer(t *testing.T) (*Server, string) {
	t.Helper()
	s, home := storeServer(t, fixture())
	s.Now = time.Now
	s.Engine = seedGoals(t, home)
	return s, home
}

// A goal's page shows its end state, done-when and brief, its one open
// card with how many wait behind it, its runs with their states, and what
// he can do: add a run, park it, stop it, stop everything.
func TestGoalPageShowsItsOneCardAndItsRuns(t *testing.T) {
	s, _ := goalServer(t)
	rec := get(t, s.Handler(), "/goals/g1")
	if rec.Code != http.StatusOK {
		t.Fatalf("/goals/g1 = %d %s", rec.Code, rec.Body)
	}
	page := rec.Body.String()
	text := visible(page)
	for _, want := range []string{"Every LinkedIn page syncs", "A member sees every page they admin.", "The sync test covers two pages and passes.",
		"Make the sync keep every page a member can see.", "Keep pages he only follows?", "1 more waits behind it",
		"Fix the page loop", "Show the role per page", "Tidy the sync logs", "Add a run", "Park the goal", "Stop it", "Stop everything"} {
		if !strings.Contains(text, want) {
			t.Errorf("the goal page lacks %q", want)
		}
	}
	for _, want := range []string{`href="/runs/g1-1"`, `href="/runs/g1-2"`, `href="/runs/g1-3"`, `data-post="/goals/g1/runs"`, `data-goal-do="park" data-goal="g1"`,
		`data-goal-do="stop" data-goal="g1"`, `data-engine-do="stop" data-where="goal"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the goal page lacks %s", want)
		}
	}
	if strings.Contains(text, "Merge scratch#7") {
		t.Error("the card waiting behind the goal's open one shows as its own")
	}
	if rec := get(t, s.Handler(), "/goals/g9"); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "Today lists the ones going: /") {
		t.Errorf("a missing goal = %d %q", rec.Code, rec.Body)
	}
}

// A run's page says what it does and which run of the goal it is, its
// steps (done with what they found, the card he answered, now, next), the
// card it waits on, Message it and Stop it, and the engine's log folded.
func TestRunPageShowsItsStepsAndTheEnginesLog(t *testing.T) {
	s, _ := goalServer(t)
	rec := get(t, s.Handler(), "/runs/g1-1")
	if rec.Code != http.StatusOK {
		t.Fatalf("/runs/g1-1 = %d %s", rec.Code, rec.Body)
	}
	page := rec.Body.String()
	text := visible(page)
	for _, want := range []string{"Fix the page loop", "Run 1 of 3", "Find where pages drop", "The sync keeps only the first page it sees.",
		"Page roles from the API or the cache?", "The API", "Fix the loop", "Add a test", "Keep pages he only follows?",
		"Message it", "Stop it", "Stop everything", "restarted: quiet for 10 minutes (1 of 2)"} {
		if !strings.Contains(text, want) {
			t.Errorf("the run page lacks %q", want)
		}
	}
	for _, want := range []string{`href="/goals/g1"`, `data-post="/runs/g1-1/message"`, `data-run-do="stop" data-run="g1-1"`, `data-engine-do="stop" data-where="run"`,
		`<details class="fold" id="run-log">`} {
		if !strings.Contains(page, want) {
			t.Errorf("the run page lacks %s", want)
		}
	}
	review := visible(get(t, s.Handler(), "/runs/g1-3").Body.String())
	for _, want := range []string{"Run 3 of 3", "Passed: go test passes.", "Codex", "Its PR is up. Merge it on GitHub."} {
		if !strings.Contains(review, want) {
			t.Errorf("the run in review lacks %q", want)
		}
	}
}

// A new goal's Start card on Today holds its brief and Change the brief;
// a change shows on the card before his Go.
func TestAGoalsStartCardHoldsItsBriefAndChangesIt(t *testing.T) {
	s, _ := goalServer(t)
	h := s.Handler()
	page := get(t, h, "/").Body.String()
	for _, want := range []string{"Start the goal: Crew runs on Codex?", "Add the Codex adapter. Never an API key.", `data-card-do="brief" data-goal="g2"`} {
		if !strings.Contains(page, want) {
			t.Errorf("Today lacks %s", want)
		}
	}
	rec := postJSON(t, s, "/goals/g2/brief", map[string]any{"brief": "Add the Codex adapter on his ChatGPT sign-in only."})
	if rec.Code != http.StatusOK {
		t.Fatalf("brief = %d %s", rec.Code, rec.Body)
	}
	if page := get(t, h, "/").Body.String(); !strings.Contains(page, "Add the Codex adapter on his ChatGPT sign-in only.") {
		t.Error("Today's Start card doesn't show the new brief")
	}
	if rec := postJSON(t, s, "/goals/g1/brief", map[string]any{"brief": "too late"}); rec.Code != http.StatusBadRequest {
		t.Errorf("changing an approved goal's brief = %d, want refused", rec.Code)
	}
}

// Stop everything on Today turns the off switch on: Today says so with
// Turn back on and no Stop everything, a goal's page too; his click turns
// it back off.
func TestStopEverythingShowsOnTodayUntilHeTurnsItBackOn(t *testing.T) {
	s, home := goalServer(t)
	h := s.Handler()
	if page := get(t, h, "/").Body.String(); !strings.Contains(page, `data-engine-do="stop" data-where="today"`) {
		t.Fatal("Today has no Stop everything")
	}
	if rec := postJSON(t, s, "/engine/stop", map[string]any{"where": "today"}); rec.Code != http.StatusOK {
		t.Fatalf("stop = %d %s", rec.Code, rec.Body)
	}
	f, _ := goals.Load(home)
	if !f.Off.On || f.Off.By != "today" {
		t.Fatalf("off = %+v, want on from Today", f.Off)
	}
	for _, path := range []string{"/", "/goals/g1", "/runs/g1-1"} {
		page := get(t, h, path).Body.String()
		if !strings.Contains(visible(page), "Everything is stopped") || !strings.Contains(page, `data-engine-do="on"`) || strings.Contains(page, `data-engine-do="stop"`) {
			t.Errorf("%s doesn't show the off switch on with Turn back on alone", path)
		}
	}
	if rec := postJSON(t, s, "/engine/on", nil); rec.Code != http.StatusOK {
		t.Fatalf("on = %d %s", rec.Code, rec.Body)
	}
	if f, _ := goals.Load(home); f.Off.On {
		t.Error("his click didn't turn it back on")
	}
	if page := get(t, h, "/").Body.String(); strings.Contains(visible(page), "Everything is stopped") {
		t.Error("Today still says everything is stopped")
	}
}

// Add a run, Park, Message: each goes through the engine and says what
// it did.
func TestGoalAndRunButtonsGoThroughTheEngine(t *testing.T) {
	s, home := goalServer(t)
	rec := postJSON(t, s, "/goals/g1/runs", map[string]any{"title": "Document the sync", "steps": "- Read sync.go\n- Write the doc", "agent": "codex", "after": true})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Run 4 added") {
		t.Fatalf("add a run = %d %s", rec.Code, rec.Body)
	}
	g, _ := goals.Get(home, "g1")
	if r := g.Runs[3]; r.Title != "Document the sync" || r.Agent != "codex" || !r.After || len(r.Steps) != 2 || r.Steps[1] != "Write the doc" {
		t.Errorf("the run added = %+v", r)
	}
	if rec := postJSON(t, s, "/runs/g1-1/message", map[string]any{"text": "Keep them, and say so in the PR."}); rec.Code != http.StatusOK {
		t.Fatalf("message = %d %s", rec.Code, rec.Body)
	}
	rec = postJSON(t, s, "/runs/g1-1/fly", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"url":"/chats/c-fly"`) {
		t.Fatalf("fly = %d %s", rec.Code, rec.Body)
	}
	page := get(t, s.Handler(), "/runs/g1-1").Body.String()
	if !strings.Contains(page, `data-run-do="autopilot" data-run="g1-1"`) || !strings.Contains(page, `href="/chats/c-fly"`) || strings.Contains(page, `data-post="/runs/g1-1/message"`) {
		t.Error("a flown run's page doesn't hand him its chat and Autopilot alone")
	}
	if rec := postJSON(t, s, "/runs/g1-1/autopilot", nil); rec.Code != http.StatusOK {
		t.Fatalf("autopilot = %d %s", rec.Code, rec.Body)
	}
	if g, _ := goals.Get(home, "g1"); g.Runs[0].Mode != goals.Autopilot || g.Runs[0].Chat != "" {
		t.Errorf("after Autopilot the run = %+v", g.Runs[0])
	}
	if rec := postJSON(t, s, "/goals/g1/park", nil); rec.Code != http.StatusOK {
		t.Fatalf("park = %d %s", rec.Code, rec.Body)
	}
	if g, _ := goals.Get(home, "g1"); g.State != goals.Parked {
		t.Errorf("goal = %s, want parked", g.State)
	}
	if rec := postJSON(t, s, "/goals/g1/explode", nil); rec.Code != http.StatusNotFound {
		t.Errorf("an unknown action = %d", rec.Code)
	}
	if rec := postJSON(t, s, "/runs/g7-1/stop", nil); rec.Code != http.StatusNotFound {
		t.Errorf("stopping a missing run = %d", rec.Code)
	}
}

// An engine card answered on Today goes to the engine: his answer to a
// run's question is the run's to carry on.
func TestAnEngineCardsAnswerGoesToTheEngine(t *testing.T) {
	s, home := goalServer(t)
	g, _ := goals.Get(home, "g1")
	id := g.Runs[0].Card
	rec := postJSON(t, s, "/cards/"+id+"/answer", map[string]any{"answer": "Keep them", "where": "today"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "ox carries it on.") {
		t.Fatalf("answer = %d %s", rec.Code, rec.Body)
	}
	g, _ = goals.Get(home, "g1")
	if r := g.Runs[0]; r.Card != "" || len(r.Answers) != 2 || r.Answers[1].Answer != "Keep them" {
		t.Errorf("the run after his answer = %+v", r)
	}
}

// Today lists a goal's runs under it and the side list a line per open
// goal under its track; ⌘K finds goals and their runs.
func TestGoalsShowOnTodayTheSideListAndJump(t *testing.T) {
	s, _ := goalServer(t)
	h := s.Handler()
	page := get(t, h, "/").Body.String()
	for _, want := range []string{`href="/goals/g1"`, `href="/goals/g2"`} {
		if !strings.Contains(page, want) {
			t.Errorf("Today or its side list lacks %s", want)
		}
	}
	side := get(t, h, "/side").Body.String()
	if !strings.Contains(side, "Every LinkedIn page syncs") || !strings.Contains(side, "Crew runs on Codex") {
		t.Errorf("the side list lacks the goals:\n%s", side)
	}
	jump := get(t, h, "/jump?q=page+loop").Body.String()
	if !strings.Contains(jump, "/runs/g1-1") {
		t.Errorf("⌘K doesn't find the run: %s", jump)
	}
	jump = get(t, h, "/jump?q=linkedin+page").Body.String()
	if !strings.Contains(jump, "/goals/g1") {
		t.Errorf("⌘K doesn't find the goal: %s", jump)
	}
}

// "stop everything" to Drover is the off switch.
func TestStopWords(t *testing.T) {
	for in, want := range map[string]bool{"stop everything": true, "Stop everything.": true, "STOP EVERYTHING NOW!": true, "stop": false, "stop everything in g1": false} {
		if got := stopWords(in); got != want {
			t.Errorf("stopWords(%q) = %v", in, got)
		}
	}
}

// What a run touched counts the files its report says changed, so a file a
// shell command wrote shows with the ones the agent edited.
func TestWhatARunTouched(t *testing.T) {
	evs := []crew.Event{{Kind: crew.KindEdit, Text: "/wt/greet.go"}, {Kind: crew.KindEdit, Text: "/etc/hosts"},
		{Kind: crew.KindRun, Text: "cat >> README.md <<'EOF'"}, {Kind: crew.KindEdit, Text: "greet.go"}}
	got := touchedBy(evs, "/wt", []string{"greet.go", "README.md"})
	if !slices.Equal(got.Files, []string{"README.md", "greet.go"}) || !slices.Equal(got.Outside, []string{"/etc/hosts"}) || len(got.Commands) != 1 {
		t.Errorf("touched = %+v", got)
	}
	if want := "What it touched · 2 files, 1 command, 1 write outside its worktree"; got.Line() != want {
		t.Errorf("line = %q, want %q", got.Line(), want)
	}
}

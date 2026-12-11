package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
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

// A quick's page says it's a quick and the track ox picked, "on Delight ·
// change": change moves it and its open cards to another track, with Undo
// back. A track that isn't one is refused.
func TestAQuicksPageShowsItsTrackWithChange(t *testing.T) {
	s, home := goalServer(t)
	if err := os.WriteFile(filepath.Join(home, "tracks.yaml"), []byte("tracks:\n  - name: Delight\n    match: [delight]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	q, err := s.Engine.NewQuick(goals.QuickAsk{Line: "Add delight to the merge toast", Repo: repo})
	if err != nil {
		t.Fatal(err)
	}
	s.Changed()
	s.refreshNow(time.Now())
	path := "/goals/" + q.ID
	page := get(t, s.Handler(), path).Body.String()
	for _, want := range []string{`<span class="chip lavender">Quick</span>`, `on <b>Delight</b>`, `id="move-track"`, `>change</summary>`,
		`data-post="/goals/` + q.ID + `/track/onboarding">Onboarding</button>`} {
		if !strings.Contains(page, want) {
			t.Errorf("the quick's page lacks %s", want)
		}
	}
	if strings.Contains(page, `/track/delight"`) {
		t.Error("change offers the track it's on")
	}
	if strings.Contains(page, `id="add-run"`) {
		t.Error("a quick offers Add a run")
	}
	deadEnds(t, s, path, page)

	rec := postJSON(t, s, path+"/track/onboarding", map[string]string{})
	var out struct{ Said, Undo string }
	_ = json.NewDecoder(rec.Body).Decode(&out)
	if rec.Code != http.StatusOK || out.Said != "Moved to Onboarding, with its open cards." || out.Undo != path+"/track/delight" {
		t.Fatalf("change = %d %+v", rec.Code, out)
	}
	if g, _ := goals.Get(home, q.ID); g.Track != "onboarding" || mustCard(t, home, q.Card).Track != "onboarding" {
		t.Errorf("moved, the quick is on %q and its card on %q", g.Track, mustCard(t, home, q.Card).Track)
	}
	if rec := postJSON(t, s, out.Undo, map[string]string{}); rec.Code != http.StatusOK {
		t.Fatalf("Undo = %d %s", rec.Code, rec.Body)
	}
	if g, _ := goals.Get(home, q.ID); g.Track != "delight" {
		t.Errorf("undone, the quick is on %q", g.Track)
	}
	if rec := postJSON(t, s, path+"/track/nope", map[string]string{}); rec.Code != http.StatusBadRequest {
		t.Errorf("a track that isn't one = %d", rec.Code)
	}
}

// Discard is his click: on a Merge card and its run's page, it closes the
// PR and deletes its branch through ClosePR, then the run ends and its
// card goes. A run whose PR isn't up can't be discarded, and a PR that
// didn't close leaves the run waiting.
func TestDiscardClosesThePROnHisClick(t *testing.T) {
	s, home := goalServer(t)
	var closed []string
	fail := false
	s.ClosePR = func(_ context.Context, url string) error {
		if fail {
			return errors.New("gh pr close: GraphQL: Could not resolve to a PullRequest")
		}
		closed = append(closed, url)
		return nil
	}
	all, _ := cards.Load(home)
	for _, c := range all {
		if c.Source == cards.SourceEngine+"g1-1" {
			// the goal's one open card: the Merge card waits behind it
			if _, err := cards.Answer(home, c.ID, "Keep them", "", cards.InToday, time.Now()); err != nil {
				t.Fatal(err)
			}
		}
	}
	s.Changed()
	s.refreshNow(time.Now())
	for _, path := range []string{"/", "/runs/g1-3"} {
		page := get(t, s.Handler(), path).Body.String()
		if !strings.Contains(page, `data-run-do="discard" data-run="g1-3"`) {
			t.Errorf("%s has no Discard for g1-3", path)
		}
		deadEnds(t, s, path, page)
	}
	if page := get(t, s.Handler(), "/runs/g1-1").Body.String(); strings.Contains(page, `data-run-do="discard"`) {
		t.Error("a run with no PR offers Discard")
	}
	if rec := postJSON(t, s, "/runs/g1-1/discard", map[string]string{}); rec.Code != http.StatusBadRequest || len(closed) != 0 {
		t.Errorf("Discard on a run with no PR = %d, closed %q", rec.Code, closed)
	}
	fail = true
	if rec := postJSON(t, s, "/runs/g1-3/discard", map[string]string{}); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "The PR didn't close") {
		t.Errorf("a PR that didn't close = %d %s", rec.Code, rec.Body)
	}
	if f, _ := goals.Load(home); f.Goals[0].Runs[2].State != goals.Review {
		t.Errorf("the run moved though its PR didn't close: %s", f.Goals[0].Runs[2].State)
	}
	fail = false
	rec := postJSON(t, s, "/runs/g1-3/discard", map[string]string{})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Discarded: scratch#7 is closed and its branch deleted.") {
		t.Fatalf("Discard = %d %s", rec.Code, rec.Body)
	}
	if !slices.Equal(closed, []string{"https://github.com/example/scratch/pull/7"}) {
		t.Errorf("closed %q", closed)
	}
	f, _ := goals.Load(home)
	if r := f.Goals[0].Runs[2]; r.State != goals.Ended {
		t.Errorf("discarded, the run is %s", r.State)
	}
	if page := get(t, s.Handler(), "/runs/g1-3").Body.String(); !strings.Contains(page, "Closed, not merged.") || strings.Contains(page, "Its PR is up") {
		t.Error("the discarded run's page still says its PR is up")
	}
	all, _ = cards.Load(home)
	for _, c := range all {
		if c.Kind == cards.Merge && c.State == cards.Open {
			t.Errorf("the Merge card %s is still open", c.ID)
		}
	}
}

// ClosePR on gh runs exactly gh pr close <url> --delete-branch, outside
// any checkout, and nothing for a URL that isn't a PR.
func TestCloseWithGHRunsOnlyPRClose(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "gh.log")
	bin := filepath.Join(dir, "gh")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + log + "\npwd >> " + log + "\n[ \"$FAKE_GH_FAIL\" = 1 ] && { echo 'GraphQL: Pull request is already merged'; exit 1; }\nexit 0\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	close := CloseWithGH(bin)
	url := "https://github.com/example/scratch/pull/7"
	if err := close(context.Background(), url); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(log)
	got := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(got) != 5 || !slices.Equal(got[:4], []string{"pr", "close", url, "--delete-branch"}) || strings.Contains(got[4], "scratch") {
		t.Errorf("gh ran %q", got)
	}
	for _, bad := range []string{"https://github.com/example/scratch/issues/7", "7", "https://github.com/a/b/pull/7; rm -rf ~"} {
		_ = os.Remove(log)
		if err := close(context.Background(), bad); err == nil {
			t.Errorf("closed %q", bad)
		}
		if _, err := os.Stat(log); err == nil {
			t.Errorf("gh ran for %q", bad)
		}
	}
	t.Setenv("FAKE_GH_FAIL", "1")
	if err := close(context.Background(), url); err == nil || !strings.Contains(err.Error(), "already merged") {
		t.Errorf("a failed close = %v", err)
	}
}

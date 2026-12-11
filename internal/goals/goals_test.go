package goals

import (
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)

func newGoal(t *testing.T, home string, runs ...RunSpec) Goal {
	t.Helper()
	g, err := New(home, Goal{Track: "ox", Title: "Crew runs on Codex", EndState: "A run can work on Codex.", DoneWhen: "A Codex run opens a PR.",
		Brief: "Add the adapter.", Repo: t.TempDir()}, runs, now)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// A goal gets the next id, its runs numbered under it, queued on
// autopilot, on the goal's agent unless a run names one; one with no runs
// named is one run.
func TestNewNumbersGoalsAndRuns(t *testing.T) {
	home := t.TempDir()
	g1 := newGoal(t, home)
	if g1.ID != "g1" || g1.State != Active || len(g1.Runs) != 1 || g1.Runs[0].ID != "g1-1" || g1.Runs[0].Title != g1.Title ||
		g1.Runs[0].Agent != "claude" || g1.Runs[0].State != Queued || g1.Runs[0].Mode != Autopilot || len(g1.Runs[0].Steps) != 1 {
		t.Fatalf("first goal = %+v", g1)
	}
	g2 := newGoal(t, home, RunSpec{Title: "Adapter", Steps: []string{"  Read  crew.go ", "", "Write codex.go"}}, RunSpec{Title: "Docs", Agent: "codex", After: true})
	if g2.ID != "g2" || g2.Runs[1].ID != "g2-2" || g2.Runs[1].Agent != "codex" || !g2.Runs[1].After {
		t.Fatalf("second goal = %+v", g2)
	}
	if got := g2.Runs[0].Steps; len(got) != 2 || got[0] != "Read crew.go" {
		t.Errorf("steps = %q, want blank ones dropped and spaces folded", got)
	}
	r, err := AddRun(home, "g2", RunSpec{Title: "Tidy"}, now)
	if err != nil || r.ID != "g2-3" || r.N != 3 {
		t.Fatalf("AddRun = %+v, %v", r, err)
	}
	f, _ := Load(home)
	if f.Next != 2 || len(f.Goals) != 2 || len(f.Goals[1].Runs) != 3 {
		t.Errorf("file = %+v", f)
	}
}

// A goal needs its title, end state, done-when, brief and a repo folder,
// on claude or codex.
func TestNewRefusesAnUnfinishedGoal(t *testing.T) {
	home := t.TempDir()
	ok := Goal{Title: "T", EndState: "E", DoneWhen: "D", Brief: "B", Repo: t.TempDir()}
	for name, change := range map[string]func(*Goal){
		"no title":      func(g *Goal) { g.Title = " " },
		"no end state":  func(g *Goal) { g.EndState = "" },
		"no done-when":  func(g *Goal) { g.DoneWhen = "" },
		"no brief":      func(g *Goal) { g.Brief = "\n" },
		"relative repo": func(g *Goal) { g.Repo = "repos/ox" },
		"missing repo":  func(g *Goal) { g.Repo = "/nowhere/at/all" },
		"another agent": func(g *Goal) { g.Agent = "gemini" },
		"a bad track":   func(g *Goal) { g.Track = "On Call" },
		"a long title":  func(g *Goal) { g.Title = strings.Repeat("x", titleMax+1) },
	} {
		g := ok
		change(&g)
		if _, err := New(home, g, nil, now); err == nil {
			t.Errorf("%s: a goal was written", name)
		}
	}
	if _, err := New(home, ok, []RunSpec{{Title: "x", Agent: "opencode"}}, now); err == nil {
		t.Error("a run on another agent was written")
	}
	if f, _ := Load(home); len(f.Goals) != 0 {
		t.Errorf("refused goals were written: %+v", f.Goals)
	}
}

// ox commits, pushes and opens the PR itself after the fresh check, so a
// step, end state or done-when that asks for one is refused, saying what
// tripped it. A goal about PRs, or a line that only names one, is code.
func TestABriefNeverAsksForAPR(t *testing.T) {
	for _, line := range []string{
		"Open a PR from a branch off main",
		"A PR is open",
		"go test passes and a PR is open",
		"Run the tests, then open a pull request",
		"Put up a draft PR",
		"Put the PR up for review",
		"Commit the changes and push the branch",
		"Push to origin",
		"Raise the PR against main",
		"**Open a PR**",
		"3. Create a PR titled CB-0000: Reverse",
		"Finally, gh pr create --fill",
	} {
		if !AsksForPR(line) {
			t.Errorf("%q passed as code", line)
		}
	}
	for _, line := range []string{
		"Show each open PR on the track page",
		"A Merge card stays while its PR is open",
		"ox now lists merged PRs with their CI state",
		"Commit messages follow the house style",
		"Push notifications reach his phone",
		"The PR template asks for screenshots",
		"Opening a run's page shows its PR",
		"go test ./... and make mutate pass",
	} {
		if AsksForPR(line) {
			t.Errorf("%q was taken for a PR step", line)
		}
	}

	home := t.TempDir()
	ok := Goal{Title: "Reverse", EndState: "Reverse has a test", DoneWhen: "go test ./... passes", Brief: "Add Reverse.", Repo: t.TempDir()}
	for name, change := range map[string]func(*Goal){
		"end state": func(g *Goal) { g.EndState = "Reverse has a test and a PR is open" },
		"done-when": func(g *Goal) { g.DoneWhen = "go test passes; open a PR" },
	} {
		g := ok
		change(&g)
		_, err := New(home, g, nil, now)
		if err == nil || !strings.Contains(err.Error(), name+" asks for a commit, push or PR") || !strings.Contains(err.Error(), "once the fresh check passes") {
			t.Errorf("%s: %v", name, err)
		}
	}
	_, err := New(home, ok, []RunSpec{{Title: "Reverse", Steps: []string{"Add Reverse with a test", "Open a PR from a branch off main"}}}, now)
	if err == nil || !strings.Contains(err.Error(), `step 2 asks for a commit, push or PR ("Open a PR from a branch off main")`) {
		t.Errorf("a PR step: %v", err)
	}
	if _, err := New(home, ok, []RunSpec{{Title: "Open a PR"}}, now); err == nil {
		t.Error("a run whose title is its one step, a PR, was written")
	}
	if f, _ := Load(home); len(f.Goals) != 0 {
		t.Fatalf("goals asking for a PR were written: %+v", f.Goals)
	}
	g, err := New(home, ok, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AddRun(home, g.ID, RunSpec{Title: "Docs", Steps: []string{"Write the docs", "commit the work"}}, now); err == nil {
		t.Error("a run with a commit step was added")
	}
}

// The brief changes until his Go, never after; a stopped goal takes no
// new run.
func TestTheBriefChangesOnlyBeforeHisGo(t *testing.T) {
	home := t.TempDir()
	g := newGoal(t, home)
	if got, err := ChangeBrief(home, g.ID, "  Add the adapter on his sign-in.  ", now); err != nil || got.Brief != "Add the adapter on his sign-in." {
		t.Fatalf("ChangeBrief = %q, %v", got.Brief, err)
	}
	if _, err := ChangeBrief(home, g.ID, " ", now); err == nil {
		t.Error("an empty brief was written")
	}
	if err := Change(home, func(f *File) error { f.Goal(g.ID).Approved = now; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := ChangeBrief(home, g.ID, "late", now); err == nil {
		t.Error("the brief changed after his Go")
	}
	if _, err := ChangeBrief(home, "g9", "x", now); !errors.Is(err, ErrNotFound) {
		t.Errorf("a missing goal = %v", err)
	}
	if err := Change(home, func(f *File) error { f.Goal(g.ID).State = Stopped; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := AddRun(home, g.ID, RunSpec{Title: "more"}, now); err == nil {
		t.Error("a stopped goal took a run")
	}
}

// ErrUnchanged writes nothing; changes from many processes all land.
func TestChangeWritesOnlyWhatChanged(t *testing.T) {
	home := t.TempDir()
	newGoal(t, home)
	before, _ := os.Stat(path(home))
	if err := Change(home, func(f *File) error { f.Off.On = true; return ErrUnchanged }); err != nil {
		t.Fatalf("Change = %v", err)
	}
	after, _ := os.Stat(path(home))
	if f, _ := Load(home); f.Off.On || !after.ModTime().Equal(before.ModTime()) {
		t.Error("ErrUnchanged wrote the file")
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := AddRun(home, "g1", RunSpec{Title: "parallel"}, now); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if g, _ := Get(home, "g1"); len(g.Runs) != 9 {
		t.Errorf("runs = %d, want 9: a change was lost", len(g.Runs))
	}
}

// A run marked After waits for the runs before it to finish.
func TestBefore(t *testing.T) {
	g := Goal{Runs: []Run{{N: 1, State: Working}, {N: 2, State: Queued, After: true}, {N: 3, State: Queued}}}
	if g.Before(g.Runs[1]) {
		t.Error("run 2 may start while run 1 works")
	}
	g.Runs[0].State = Ended
	if !g.Before(g.Runs[1]) {
		t.Error("run 2 still waits after run 1 stopped")
	}
	if !ValidID("g12") || ValidID("g12-1") || !ValidRunID("g12-1") || ValidRunID("../g1-1") {
		t.Error("id shapes")
	}
}

// A quick is his one line: it's the title, the brief and the end state,
// with one run; a line that also asks for the PR still starts, the PR
// being ox's part, and two lines or none don't.
func TestAQuickIsHisOneLine(t *testing.T) {
	home, repo := t.TempDir(), t.TempDir()
	q, err := NewQuick(home, "  Keep the role on the list page  ", repo, "bugs", "", now)
	if err != nil {
		t.Fatal(err)
	}
	if !q.Quick || q.Title != "Keep the role on the list page" || q.Brief != q.Title || q.EndState != q.Title || q.DoneWhen != QuickDoneWhen || len(q.Runs) != 1 || q.Track != "bugs" || q.Agent != "claude" {
		t.Errorf("quick = %+v", q)
	}
	pr, err := NewQuick(home, "Fix the null check in Foo and open a PR", repo, "bugs", "", now)
	if err != nil || pr.EndState != QuickEndState || pr.Brief != "Fix the null check in Foo and open a PR" {
		t.Errorf("a line asking for the PR = %+v, %v", pr, err)
	}
	long := strings.Repeat("word ", 30)
	if l, err := NewQuick(home, long, repo, "", "", now); err != nil || len([]rune(l.Title)) > titleMax || l.Brief != strings.TrimSpace(long) {
		t.Errorf("a long line = %q / %q, %v", l.Title, l.Brief, err)
	}
	if _, err := AddRun(home, q.ID, RunSpec{Title: "a second run"}, now); err == nil {
		t.Error("a quick took a second run")
	}
	for _, bad := range []string{"", "   ", strings.Repeat("x", lineMax+1)} {
		if _, err := NewQuick(home, bad, repo, "", "", now); err == nil {
			t.Errorf("NewQuick(%q) passed", bad[:min(len(bad), 10)])
		}
	}
}

// A quick grows into a goal: its run ends with its work on its branch, the
// next run starts from there and waits on his Go, the brief says what
// happened, and only a quick grows.
func TestAQuickGrowsIntoAGoal(t *testing.T) {
	home := t.TempDir()
	q, err := NewQuick(home, "Keep the role on the list page", t.TempDir(), "bugs", "", now)
	if err != nil {
		t.Fatal(err)
	}
	q.Approved, q.Card = now, "c7"
	later := now.Add(time.Hour)
	if err := q.Grow(&q.Runs[0], "the fresh check failed 2 times", "The list page reads a second store.", "ox/g1-1", later); err != nil {
		t.Fatal(err)
	}
	r1 := q.Runs[0]
	if r1.State != Ended || !r1.Ended.Equal(later) || !strings.Contains(r1.Log[len(r1.Log)-1].Text, "grew into a goal") {
		t.Errorf("run 1 = %+v", r1)
	}
	if q.Quick || q.Grew == nil || q.Grew.Run != 2 || q.Grew.Why != "the fresh check failed 2 times" || !q.Approved.IsZero() || q.Card != "" {
		t.Errorf("grown = %+v", q)
	}
	if len(q.Runs) != 2 || q.Runs[1].State != Queued || !strings.Contains(q.Runs[1].Brief, "on branch ox/g1-1") {
		t.Fatalf("runs = %+v", q.Runs)
	}
	if want := "Keep the role on the list page\n\nRun 1 tried this as a quick and stopped: the fresh check failed 2 times\nIt said: The list page reads a second store."; q.Brief != want {
		t.Errorf("brief = %q", q.Brief)
	}
	if !q.StartsOnGo(q.Runs[1]) || !q.StartsOnGo(q.Runs[0]) {
		t.Error("the grown goal's next run doesn't start on his Go")
	}
	if err := q.Grow(&q.Runs[1], "again", "", "", later); err == nil {
		t.Error("a goal grew again")
	}
}

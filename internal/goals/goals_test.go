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

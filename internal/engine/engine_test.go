package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/crew"
	"github.com/ashvinbhat/ox/internal/goals"
	"github.com/ashvinbhat/ox/internal/stops"
)

// The engine's tests drive real crew runs in throwaway git repos. Every
// agent turn is ../crew/testdata/fakeagent replaying a recorded stream:
// turn N of a test replays the Nth stream it lists.

// turn is one agent turn a test expects: a stream (crew: means one of the
// crew package's recordings), the file it edits, how long it sleeps first.
type turn struct {
	stream, edit string
	sleep, hold  int // seconds before the stream, and after it
}

const (
	stepsDone = "crew:claude-steps-done.jsonl" // edits, tests, step 2, done
	asks      = "crew:claude-ask.jsonl"        // step 1, then asks a Call
	codexDone = "crew:codex.jsonl"             // a live codex turn ending done
	checkPass = "check-pass.jsonl"
	checkFail = "check-fail.jsonl"
	step1Only = "build-step1.jsonl" // step 1, then at work on step 2
)

// The run's session in the recorded Claude streams.
const session = "5f0c2a7e-1b3d-4c5e-8f9a-0b1c2d3e4f50"

type rig struct {
	t      *testing.T
	home   string
	repo   string
	out    string
	cfg    Config
	eng    *Engine
	cancel context.CancelFunc
	pub    *fakePub
	tasks  *fakeTasks
	fly    *fakeFly
}

func newRig(t *testing.T, turns []turn, opts ...func(*Config)) *rig {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	bin, err := filepath.Abs("../crew/testdata/fakeagent")
	if err != nil {
		t.Fatal(err)
	}
	seq := t.TempDir()
	for i, tn := range turns {
		n := strconv.Itoa(i + 1)
		src := filepath.Join("testdata", tn.stream)
		if s, ok := strings.CutPrefix(tn.stream, "crew:"); ok {
			src = filepath.Join("..", "crew", "testdata", s)
		}
		copyFile(t, src, filepath.Join(seq, n+".jsonl"))
		if tn.edit != "" {
			writeFile(t, filepath.Join(seq, n+".edit"), tn.edit)
		}
		if tn.sleep > 0 {
			writeFile(t, filepath.Join(seq, n+".sleep"), strconv.Itoa(tn.sleep))
		}
		if tn.hold > 0 {
			writeFile(t, filepath.Join(seq, n+".hold"), strconv.Itoa(tn.hold))
		}
	}
	r := &rig{t: t, home: t.TempDir(), repo: newRepo(t), out: t.TempDir(),
		pub: &fakePub{state: "OPEN"}, tasks: &fakeTasks{status: map[int]string{}}, fly: &fakeFly{}}
	t.Setenv("FAKE_OUT", r.out)
	t.Setenv("FAKE_STREAM", seq)
	t.Setenv("FAKE_EXIT", "0")
	t.Setenv("FAKE_EDIT", "")
	t.Setenv("FAKE_SLEEP", "")
	r.cfg = Config{Home: r.home,
		Agent:   func(name string) (crew.Agent, error) { return crew.NewAgent(name, crew.Options{Bin: bin}) },
		Policy:  crew.Policy{CodexLogin: notSignedIn},
		Publish: r.pub, Tasks: r.tasks, Fly: r.fly, RetryAfter: time.Millisecond}
	for _, o := range opts {
		o(&r.cfg)
	}
	r.start()
	return r
}

// start is ox serve starting: a new engine over the same ~/.ox.
func (r *rig) start() {
	ctx, cancel := context.WithCancel(context.Background())
	r.eng, r.cancel = New(ctx, r.cfg), cancel
	r.t.Cleanup(func() { r.stop() })
}

// stop is ox serve stopping: every turn ends, and the engine waits for them.
func (r *rig) stop() {
	r.cancel()
	r.eng.mu.Lock()
	var dones []chan struct{}
	for _, a := range r.eng.live {
		dones = append(dones, a.done)
	}
	r.eng.mu.Unlock()
	for _, d := range dones {
		select {
		case <-d:
		case <-time.After(10 * time.Second):
			r.t.Error("a turn didn't end with ox serve")
		}
	}
}

func notSignedIn() (string, error) { return "Not logged in", nil }
func signedIn() (string, error)    { return "Logged in using ChatGPT", nil }

// goal makes the test's goal: two steps on Claude unless runs say more.
func (r *rig) goal(runs ...goals.RunSpec) goals.Goal {
	r.t.Helper()
	if len(runs) == 0 {
		runs = []goals.RunSpec{{Title: "Keep a role per page", Steps: []string{"Find where the sync drops roles", "Keep each page's role, with a test"}}}
	}
	g, err := r.eng.NewGoal(goals.Goal{Track: "ox", Title: "Roles survive the sync", EndState: "Every page keeps its role after a sync",
		DoneWhen: "The sync test passes with two pages of different roles", Brief: "The sync keeps one role per org. Keep one per page.",
		Repo: r.repo, Agent: "claude"}, runs)
	if err != nil {
		r.t.Fatalf("NewGoal: %v", err)
	}
	return g
}

// until ticks the engine until ok holds of the goals file.
func (r *rig) until(what string, ok func(f goals.File) bool) goals.File {
	r.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		r.eng.Tick()
		f, err := goals.Load(r.home)
		if err == nil && ok(f) {
			return f
		}
		if time.Now().After(deadline) {
			b, _ := json.MarshalIndent(f, "", "  ")
			r.t.Fatalf("waited for %s; goals.json:\n%s", what, b)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// ticks ticks n times, a little apart.
func (r *rig) ticks(n int) {
	for range n {
		r.eng.Tick()
		time.Sleep(20 * time.Millisecond)
	}
}

func (r *rig) run(f goals.File, id string) goals.Run {
	r.t.Helper()
	_, run := f.Run(id)
	if run == nil {
		r.t.Fatalf("no run %s", id)
	}
	return *run
}

func (r *rig) state(id string, s goals.RunState) func(goals.File) bool {
	return func(f goals.File) bool {
		_, run := f.Run(id)
		return run != nil && run.State == s
	}
}

func (r *rig) waiting(id string) func(goals.File) bool {
	return func(f goals.File) bool {
		_, run := f.Run(id)
		return run != nil && run.State == goals.Waiting && run.Card != ""
	}
}

func (r *rig) card(id string) cards.Card {
	r.t.Helper()
	c, err := cards.Get(r.home, id)
	if err != nil {
		r.t.Fatalf("card %s: %v", id, err)
	}
	return c
}

// cards is every card raised so far.
func (r *rig) cards() []cards.Card {
	r.t.Helper()
	all, err := cards.Load(r.home)
	if err != nil {
		r.t.Fatal(err)
	}
	return all
}

// answer is his answer on Today: the card, then the engine told at once.
func (r *rig) answer(id, answer string) {
	r.t.Helper()
	c, err := cards.Answer(r.home, id, answer, "", cards.InToday, time.Now())
	if err != nil {
		r.t.Fatalf("answer %s with %q: %v", id, answer, err)
	}
	if err := r.eng.Answered(c); err != nil {
		r.t.Fatalf("Answered: %v", err)
	}
}

// calls is how many agent turns ran.
func (r *rig) calls() int {
	b, _ := os.ReadFile(filepath.Join(r.out, "n"))
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return n
}

// recorded is what turn n got: args or stdin. The fake agent counts the
// turn before it keeps them, so this waits for the file.
func (r *rig) recorded(what string, n int) string {
	r.t.Helper()
	var err error
	for range 250 {
		var b []byte
		if b, err = os.ReadFile(filepath.Join(r.out, what+"."+strconv.Itoa(n))); err == nil {
			return string(b)
		}
		time.Sleep(20 * time.Millisecond)
	}
	r.t.Fatalf("turn %d left no %s: %v", n, what, err)
	return ""
}

func logged(run goals.Run, s string) int {
	n := 0
	for _, l := range run.Log {
		if strings.Contains(l.Text, s) {
			n++
		}
	}
	return n
}

// waitsHaveCards is the rule every test holds to: a run that waits on him
// has a card open (or answered, on its way).
func (r *rig) waitsHaveCards(f goals.File) {
	r.t.Helper()
	for _, g := range f.Goals {
		for _, run := range g.Runs {
			waits := run.State == goals.Waiting || run.State == goals.Review && run.PR != "" || run.State == goals.Queued && run.Go.IsZero() && run.N > 1
			if !waits {
				continue
			}
			c, err := cards.Get(r.home, run.Card)
			if err != nil || c.State == cards.Withdrawn {
				r.t.Errorf("run %s waits (%s) without a card: %q %v", run.ID, run.State, run.Card, err)
			}
		}
	}
}

func TestAGoalStartsOnHisGoAndEndsAtAMergeCard(t *testing.T) {
	r := newRig(t, []turn{{stream: stepsDone, edit: "README.md"}, {stream: checkPass}})
	g := r.goal()
	start := r.card(g.Card)
	if start.Kind != cards.Start || start.Goal != "goal:"+g.ID || start.Source != "engine:"+g.ID || !strings.Contains(start.Question, g.Title) {
		t.Fatalf("the Start card = %+v", start)
	}
	if _, err := r.eng.ChangeBrief(g.ID, "Keep one role per page, and show it on the list."); err != nil {
		t.Fatalf("Change the brief before Go: %v", err)
	}
	r.ticks(3)
	if r.calls() != 0 {
		t.Fatal("a run started before his Go")
	}
	r.answer(g.Card, "Start")
	if _, err := r.eng.ChangeBrief(g.ID, "something else"); err == nil {
		t.Error("the brief changed after his Go")
	}

	f := r.until("the Merge card", func(f goals.File) bool {
		_, run := f.Run(g.ID + "-1")
		return run.State == goals.Review && run.Card != ""
	})
	r.waitsHaveCards(f)
	run := r.run(f, g.ID+"-1")
	if got := f.Goal(g.ID); got.Task != 41 || r.tasks.added != "goal:"+g.ID+"|Roles survive the sync|ox" {
		t.Errorf("his Go gave the goal no yoke task: %d %q", got.Task, r.tasks.added)
	}
	if !strings.Contains(r.recorded("stdin", 1), "Keep one role per page, and show it on the list.") {
		t.Error("the run didn't get the brief he changed")
	}
	if len(run.Results) != 2 || run.Results[1] != "Kept a role per page, with its test." {
		t.Errorf("step results = %q", run.Results)
	}
	if len(run.Checks) != 1 || !run.Checks[0].Passed || run.Checks[0].Agent != "claude" {
		t.Errorf("checks = %+v", run.Checks)
	}
	if !strings.Contains(r.recorded("stdin", 2), "You're the fresh check") {
		t.Error("turn 2 wasn't the fresh check")
	}
	if len(r.pub.prs) != 1 || !strings.HasPrefix(r.pub.prs[0].Branch, "crew/") || r.pub.prs[0].Title != run.Title {
		t.Errorf("PRs put up = %+v", r.pub.prs)
	}
	merge := r.card(run.Card)
	if merge.Kind != cards.Merge || merge.Link != run.PR || !strings.Contains(merge.Go, "ox never merges") {
		t.Errorf("the Merge card = %+v", merge)
	}
	if _, err := cards.Answer(r.home, merge.ID, "Merge", "", cards.InToday, time.Now()); !errors.Is(err, cards.ErrMerge) {
		t.Errorf("a Merge card was answered: %v", err)
	}

	r.pub.set("MERGED")
	r.eng.slowAt = time.Time{}
	f = r.until("the close card", func(f goals.File) bool { return f.Goal(g.ID).CloseCard != "" })
	if run := r.run(f, g.ID+"-1"); run.State != goals.RunDone || r.card(merge.ID).State != cards.Withdrawn {
		t.Errorf("merged on GitHub, the run is %s and its card %s", run.State, r.card(merge.ID).State)
	}
	r.answer(f.Goal(g.ID).CloseCard, "Close it")
	f = r.until("the goal done", func(f goals.File) bool { return f.Goal(g.ID).State == goals.Done })
	if r.tasks.done[41] == "" {
		t.Error("closing the goal left its yoke task open")
	}
}

func TestARunAsksAndCarriesOnWithHisAnswer(t *testing.T) {
	r := newRig(t, []turn{{stream: asks}, {stream: stepsDone, edit: "README.md"}, {stream: checkPass}})
	g := r.goal()
	r.answer(g.Card, "Start")
	f := r.until("the run's question", r.waiting(g.ID+"-1"))
	r.waitsHaveCards(f)
	run := r.run(f, g.ID+"-1")
	ask := r.card(run.Card)
	if ask.Kind != cards.Call || !slices.Equal(ask.Options, []string{"Each page", "Highest only"}) || !strings.HasPrefix(ask.Pick, "Each page") || ask.Goal != "goal:"+g.ID {
		t.Errorf("the run's card = %+v", ask)
	}
	if run.Step != 1 || run.Results[0] != "The sync keeps only the first page it sees." {
		t.Errorf("step %d, results %q", run.Step, run.Results)
	}

	r.answer(run.Card, "Each page")
	f = r.until("the Merge card", func(f goals.File) bool { _, run := f.Run(g.ID + "-1"); return run.State == goals.Review })
	if args := r.recorded("args", 2); !strings.Contains(args, "--resume\n"+session+"\n") {
		t.Errorf("his answer didn't carry the run's session on:\n%s", args)
	}
	if in := r.recorded("stdin", 2); !strings.Contains(in, "Each page") {
		t.Errorf("the run didn't get his answer: %q", in)
	}
	run = r.run(f, g.ID+"-1")
	if len(run.Answers) != 1 || run.Answers[0].Answer != "Each page" {
		t.Errorf("answers = %+v", run.Answers)
	}

	// The fresh checker sees the brief and the diff, never the builder's
	// notes: its step results, his answers, the engine's log.
	check := r.recorded("stdin", 3)
	for _, note := range []string{"first page it sees", "Kept a role per page, with its test", "Each page", "highest", "Ashvin answered"} {
		if strings.Contains(check, note) {
			t.Errorf("the fresh checker got the builder's note %q", note)
		}
	}
	if !strings.Contains(check, "Keep one per page") || !strings.Contains(check, "git diff ") {
		t.Errorf("the fresh checker lacks the brief or the diff:\n%s", check)
	}
}

func TestTheCheckerNeverGetsTheBuildersNotes(t *testing.T) {
	g := goals.Goal{Title: "Roles", EndState: "end", DoneWhen: "done", Brief: "brief"}
	run := goals.Run{N: 2, Title: "Keep roles", Brief: "run brief", Steps: []string{"one", "two"},
		Results: []string{"RESULT-MARK"}, Answers: []goals.Answer{{Question: "QUESTION-MARK", Answer: "ANSWER-MARK"}},
		Inbox: []string{"INBOX-MARK"}, Log: []goals.Line{{Text: "LOG-MARK"}}, Wait: "WAIT-MARK",
		Checks: []goals.Check{{Summary: "CHECK-MARK"}}}
	p := CheckPrompt(checkInput(g, run, "abc123"))
	for _, m := range []string{"RESULT-MARK", "QUESTION-MARK", "ANSWER-MARK", "INBOX-MARK", "LOG-MARK", "WAIT-MARK", "CHECK-MARK"} {
		if strings.Contains(p, m) {
			t.Errorf("the checker's prompt carries %s", m)
		}
	}
	for _, want := range []string{"run 2 of the goal \"Roles\": Keep roles", "The goal, for background", "brief", "run brief", "1. one", "2. two", "git diff abc123..HEAD", "whole test suite", "with no filter", "Don't fix anything"} {
		if !strings.Contains(p, want) {
			t.Errorf("the checker's prompt lacks %q", want)
		}
	}
}

// The check judges the code against done when, never against a PR: ox
// puts the PR up only once the check passes. A goal written before ox
// refused PR steps still holds one, and the checker never sees it.
func TestTheCheckJudgesTheCodeNeverAPR(t *testing.T) {
	g := goals.Goal{Title: "Reverse", EndState: "Reverse has a test", DoneWhen: "go test ./... passes and a PR is open", Brief: "Add Reverse.",
		Runs: []goals.Run{{N: 1}}}
	run := goals.Run{N: 1, Title: "Add Reverse", Steps: []string{"Add Reverse with a test", "Open a PR from a branch off main"}}
	p := CheckPrompt(checkInput(g, run, "abc123"))
	if strings.Contains(p, "Open a PR from a branch off main") || !strings.Contains(p, "1. Add Reverse with a test\n\n") {
		t.Errorf("the checker was given a PR step:\n%s", p)
	}
	for _, want := range []string{"Done when: go test ./... passes and a PR is open", "Judge the code against done when.",
		"ox commits, pushes and opens the PR itself, and only once this check passes", "never fail the change for it"} {
		if !strings.Contains(p, want) {
			t.Errorf("the checker's prompt lacks %q", want)
		}
	}
	if strings.Contains(p, "one run of several") {
		t.Error("a goal's only run was judged as one of several")
	}
	g.Runs = append(g.Runs, goals.Run{N: 2})
	if p := CheckPrompt(checkInput(g, run, "abc123")); !strings.Contains(p, "Judge done when only for the parts its steps cover") {
		t.Error("one run of several was judged against the whole goal")
	}
}

func TestAQuietRunRestartsTwiceThenRaisesACard(t *testing.T) {
	r := newRig(t, []turn{{stream: stepsDone, sleep: 30}, {stream: stepsDone, sleep: 30}, {stream: stepsDone, sleep: 30},
		{stream: stepsDone, edit: "README.md"}, {stream: checkPass}},
		// Long enough for a loaded machine to start the fake agent and
		// record its stdin before ox calls the turn quiet.
		func(c *Config) { c.Quiet = time.Second })
	g := r.goal()
	r.answer(g.Card, "Start")
	f := r.until("a card after two restarts", r.waiting(g.ID+"-1"))
	r.waitsHaveCards(f)
	run := r.run(f, g.ID+"-1")
	if r.calls() != 3 || run.Restarts != 2 || logged(run, "restarted at step 1 with its brief") != 2 {
		t.Fatalf("turns %d, restarts %d, log %+v", r.calls(), run.Restarts, run.Log)
	}
	stuck := r.card(run.Card)
	if !strings.Contains(stuck.Question, "went quiet 3 times") || !slices.Equal(stuck.Options, []string{"Restart it", "Stop it"}) {
		t.Errorf("the stuck card = %+v", stuck)
	}
	for n := 2; n <= 3; n++ {
		in, args := r.recorded("stdin", n), r.recorded("args", n)
		if !strings.Contains(in, "Goal: Keep a role per page") || !strings.Contains(in, "went quiet at step 1") || strings.Contains(args, "--resume") {
			t.Errorf("restart %d isn't a fresh start with its brief at its step:\n%s", n-1, in)
		}
	}

	r.answer(run.Card, "Restart it")
	f = r.until("the run carried on", r.state(g.ID+"-1", goals.Review))
	if run := r.run(f, g.ID+"-1"); run.Restarts != 0 || logged(run, "you said restart it") != 1 {
		t.Errorf("after his restart: %d restarts, log %+v", run.Restarts, run.Log)
	}
}

func TestAFailedCheckGoesBackToTheBuilder(t *testing.T) {
	r := newRig(t, []turn{{stream: stepsDone, edit: "README.md"}, {stream: checkFail}, {stream: stepsDone}, {stream: checkPass}})
	g := r.goal()
	r.answer(g.Card, "Start")
	f := r.until("the PR", r.state(g.ID+"-1", goals.Review))
	run := r.run(f, g.ID+"-1")
	if len(run.Checks) != 2 || run.Checks[0].Passed || !run.Checks[1].Passed || run.Fixes != 1 {
		t.Fatalf("checks %+v, fixes %d", run.Checks, run.Fixes)
	}
	fix := r.recorded("stdin", 3)
	if !strings.Contains(fix, "TestRoles fails: the second page loses its role.") || !strings.Contains(fix, "the second page lost its role") {
		t.Errorf("the builder didn't get what the check found:\n%s", fix)
	}
	if !strings.Contains(r.recorded("args", 3), "--resume\n"+session) {
		t.Error("the fix didn't carry the builder's session on")
	}
}

func TestAFailingCheckTwiceFixedThenACard(t *testing.T) {
	r := newRig(t, []turn{{stream: stepsDone, edit: "README.md"}, {stream: checkFail}, {stream: stepsDone}, {stream: checkFail},
		{stream: stepsDone}, {stream: checkFail}})
	g := r.goal()
	r.answer(g.Card, "Start")
	f := r.until("a card after the third failed check", r.waiting(g.ID+"-1"))
	r.waitsHaveCards(f)
	run := r.run(f, g.ID+"-1")
	if r.calls() != 6 || run.Fixes != 2 || len(run.Checks) != 3 {
		t.Fatalf("turns %d, fixes %d, checks %d", r.calls(), run.Fixes, len(run.Checks))
	}
	c := r.card(run.Card)
	if !strings.Contains(c.Question, "failed 3 times") || !slices.Equal(c.Options, []string{"Fix it again", "Stop it"}) {
		t.Errorf("the card = %+v", c)
	}
	r.answer(run.Card, "Stop it")
	f = r.until("the run stopped", r.state(g.ID+"-1", goals.Ended))
	if len(r.pub.prs) != 0 {
		t.Error("a PR went up for a run that failed its check")
	}
}

func TestTheCheckRunsOnCodexOnHisSignIn(t *testing.T) {
	r := newRig(t, []turn{{stream: stepsDone, edit: "README.md"}, {stream: codexDone}},
		func(c *Config) { c.Policy.CodexLogin = signedIn })
	g := r.goal()
	r.answer(g.Card, "Start")
	f := r.until("the PR", r.state(g.ID+"-1", goals.Review))
	run := r.run(f, g.ID+"-1")
	if len(run.Checks) != 1 || run.Checks[0].Agent != "codex" || !run.Checks[0].Passed || logged(run, "fresh check started on Codex") != 1 {
		t.Errorf("checks %+v, log %+v", run.Checks, run.Log)
	}
	if args := r.recorded("args", 2); !strings.HasPrefix(args, "exec\n") || !strings.Contains(args, "--json") {
		t.Errorf("the check didn't run on codex:\n%s", args)
	}
	if strings.HasPrefix(r.recorded("args", 1), "exec\n") {
		t.Error("the builder ran on codex")
	}
}

// A PR step that fails tries again, twice, before it asks him: a push or
// GitHub can fail for a moment.
func TestAFailedPRStepTriesTwiceMoreBeforeItAsks(t *testing.T) {
	r := newRig(t, []turn{{stream: stepsDone, edit: "README.md"}, {stream: checkPass}})
	blip := &CmdError{What: "gh pr create", Line: "gh pr create --head crew/x", Out: "HTTP 502: Bad Gateway"}
	r.pub.failNext(blip, blip)
	g := r.goal()
	r.answer(g.Card, "Start")
	f := r.until("the Merge card", func(f goals.File) bool {
		_, run := f.Run(g.ID + "-1")
		return run.State == goals.Review && run.Card != ""
	})
	run := r.run(f, g.ID+"-1")
	if tries, prs := r.pub.count(); tries != 3 || prs != 1 || r.card(run.Card).Kind != cards.Merge {
		t.Fatalf("tries %d, PRs %d, card %+v", tries, prs, r.card(run.Card))
	}
	if logged(run, "PR try 1 of 3 failed: gh pr create: HTTP 502") != 1 || logged(run, "PR try 2 of 3 failed") != 1 {
		t.Errorf("the run's log doesn't show the failed tries: %+v", run.Log)
	}
	for _, c := range r.cards() {
		if c.Source == "engine:"+run.ID && c.Kind != cards.Merge {
			t.Errorf("a card went up before the third try: %+v", c)
		}
	}
}

// The off switch holds a PR step between its tries: the run pauses before
// the PR with no card, and puts it up once he turns everything back on.
func TestStopEverythingHoldsAPRStepBetweenTries(t *testing.T) {
	r := newRig(t, []turn{{stream: stepsDone, edit: "README.md"}, {stream: checkPass}},
		func(c *Config) { c.RetryAfter = time.Second })
	r.pub.failNext(&CmdError{What: "git push", Line: "git push --set-upstream origin crew/x", Out: "Connection reset by peer"})
	g := r.goal()
	r.answer(g.Card, "Start")
	r.until("the first PR try", func(goals.File) bool { tries, _ := r.pub.count(); return tries == 1 })
	if err := r.eng.StopEverything("today"); err != nil {
		t.Fatal(err)
	}
	f := r.until("the run paused before the PR", r.state(g.ID+"-1", goals.Paused))
	run := r.run(f, g.ID+"-1")
	if logged(run, "paused before the PR: everything is stopped") != 1 || run.Card != "" {
		t.Errorf("log %+v, card %q", run.Log, run.Card)
	}
	r.ticks(10)
	if tries, prs := r.pub.count(); tries != 1 || prs != 0 {
		t.Fatalf("while everything is stopped: tries %d, PRs %d", tries, prs)
	}
	if err := r.eng.TurnOn(); err != nil {
		t.Fatal(err)
	}
	r.until("the Merge card", func(f goals.File) bool {
		_, run := f.Run(g.ID + "-1")
		return run.State == goals.Review && run.PR != "" && run.Card != ""
	})
	if tries, prs := r.pub.count(); tries != 2 || prs != 1 {
		t.Errorf("after he turned it on: tries %d, PRs %d", tries, prs)
	}
}

// After three failed tries the card says so in plain words; the command
// and what it said fold under Details, never in the headline. His Try
// again puts it up.
func TestAPRThatWontGoUpAsksInPlainWords(t *testing.T) {
	r := newRig(t, []turn{{stream: stepsDone, edit: "README.md"}, {stream: checkPass}})
	raw := &CmdError{What: "gh pr create", Line: `gh pr create --head crew/20261209-1 --title "Keep a role per page" --body "Run 1 of the goal…"`,
		Out: "pull request create failed: GraphQL: No commits between main and crew/20261209-1 (createPullRequest)"}
	r.pub.failNext(raw, raw, raw)
	g := r.goal()
	r.answer(g.Card, "Start")
	f := r.until("a card after three tries", r.waiting(g.ID+"-1"))
	r.waitsHaveCards(f)
	run := r.run(f, g.ID+"-1")
	c := r.card(run.Card)
	if c.Question != "Run 1's PR didn't go up after 3 tries. Try again?" || !slices.Equal(c.Options, []string{"Try again", "Stop it"}) {
		t.Errorf("the card = %+v", c)
	}
	for _, w := range []string{"gh pr create", "GraphQL", "crew/"} {
		if strings.Contains(c.Question, w) {
			t.Errorf("the headline carries %q: %q", w, c.Question)
		}
	}
	if !strings.Contains(c.Detail, "Ran: "+raw.Line) || !strings.Contains(c.Detail, "It said:\n"+raw.Out) {
		t.Errorf("Details = %q", c.Detail)
	}
	r.answer(run.Card, "Try again")
	f = r.until("the Merge card", func(f goals.File) bool {
		_, run := f.Run(g.ID + "-1")
		return run.State == goals.Review && run.PR != "" && run.Card != ""
	})
	if tries, prs := r.pub.count(); tries != 4 || prs != 1 {
		t.Errorf("after his Try again: tries %d, PRs %d", tries, prs)
	}
}

func TestStopEverythingPausesARunAtItsNextStep(t *testing.T) {
	r := newRig(t, []turn{{stream: step1Only, sleep: 1, hold: 30}, {stream: stepsDone, edit: "README.md"}, {stream: checkPass}})
	g := r.goal()
	r.answer(g.Card, "Start")
	r.until("the run at work", func(goals.File) bool { return r.calls() == 1 })
	if err := r.eng.StopEverything("today"); err != nil {
		t.Fatal(err)
	}
	f := r.until("the run paused", r.state(g.ID+"-1", goals.Paused))
	run := r.run(f, g.ID+"-1")
	if run.Step != 1 || run.Results[0] != "The sync keeps only the first page it sees." || !f.Off.On || f.Off.By != "today" {
		t.Errorf("paused at step %d, results %q, off %+v", run.Step, run.Results, f.Off)
	}
	r.ticks(10)
	if r.calls() != 1 {
		t.Fatal("a paused run carried on while everything is stopped")
	}
	if err := r.eng.TurnOn(); err != nil {
		t.Fatal(err)
	}
	r.until("the run carried on", r.state(g.ID+"-1", goals.Review))
	if in := r.recorded("stdin", 2); !strings.Contains(in, "paused at step 2") {
		t.Errorf("the run wasn't told where it paused: %q", in)
	}
}

func TestStopEverythingBlocksStartsUntilHeTurnsItBackOn(t *testing.T) {
	r := newRig(t, []turn{{stream: stepsDone, edit: "README.md"}, {stream: checkPass}})
	g := r.goal()
	if err := r.eng.StopEverything("drover"); err != nil {
		t.Fatal(err)
	}
	if c := r.card(g.Card); c.State != cards.Open {
		t.Errorf("the off switch moved a card: %s", c.State)
	}
	r.answer(g.Card, "Start")
	r.ticks(10)
	f, _ := goals.Load(r.home)
	if run := r.run(f, g.ID+"-1"); r.calls() != 0 || run.State != goals.Queued || run.Go.IsZero() {
		t.Fatalf("with everything stopped: %d turns, run %s", r.calls(), run.State)
	}
	if err := r.eng.TurnOn(); err != nil {
		t.Fatal(err)
	}
	r.until("the run started", r.state(g.ID+"-1", goals.Review))
}

func TestANewEngineCarriesOnWhereTheLastLeft(t *testing.T) {
	r := newRig(t, []turn{{stream: stepsDone, sleep: 30}, {stream: stepsDone, edit: "README.md"}, {stream: checkPass}})
	g := r.goal()
	r.answer(g.Card, "Start")
	r.until("the run at work", func(goals.File) bool { return r.calls() == 1 })
	r.stop()
	f, _ := goals.Load(r.home)
	if run := r.run(f, g.ID+"-1"); run.State != goals.Working || run.Crew == "" {
		t.Fatalf("after ox serve stopped the run is %s", run.State)
	}
	r.start()
	f = r.until("the run carried on", r.state(g.ID+"-1", goals.Review))
	if run := r.run(f, g.ID+"-1"); logged(run, "picked up at step 1 after ox serve restarted") != 1 || run.Restarts != 0 {
		t.Errorf("log %+v, restarts %d", run.Log, run.Restarts)
	}
}

func TestYouFlyTakesTheRunAndHandsItBack(t *testing.T) {
	r := newRig(t, []turn{{stream: asks}, {stream: stepsDone, edit: "README.md"}, {stream: checkPass}})
	g := r.goal()
	r.answer(g.Card, "Start")
	f := r.until("the run's question", r.waiting(g.ID+"-1"))
	ask := r.run(f, g.ID+"-1").Card

	chat, err := r.eng.Fly(g.ID + "-1")
	if err != nil || chat != "chat-fly" {
		t.Fatalf("Fly = %q, %v", chat, err)
	}
	f, _ = goals.Load(r.home)
	run := r.run(f, g.ID+"-1")
	if run.State != goals.Flying || run.Chat != "chat-fly" || r.card(ask).State != cards.Withdrawn {
		t.Errorf("flying: %s, chat %q, its card %s", run.State, run.Chat, r.card(ask).State)
	}
	if fr := r.fly.flew; fr.Session != session || fr.Dir != r.eng.Worktree(run) || !strings.Contains(fr.Brief, "Goal: Keep a role per page") {
		t.Errorf("his chat opened with %+v", fr)
	}
	if _, err := r.eng.Message(run.ID, "try the other way"); err == nil {
		t.Error("a message went to a run he flies")
	}
	r.ticks(10)
	if r.calls() != 1 {
		t.Fatal("the engine worked a run he flies")
	}

	r.fly.landed = "5f0c2a7e-1b3d-4c5e-8f9a-0b1c2d3e4f51"
	if err := r.eng.Autopilot(run.ID); err != nil {
		t.Fatal(err)
	}
	r.until("the run carried on", r.state(run.ID, goals.Review))
	if args := r.recorded("args", 2); !strings.Contains(args, "--resume\n"+r.fly.landed+"\n") {
		t.Errorf("autopilot didn't carry his chat's session on:\n%s", args)
	}
	if in := r.recorded("stdin", 2); !strings.Contains(in, "handed it back") {
		t.Errorf("the run wasn't told he handed it back: %q", in)
	}
}

func TestEveryWaitHasACard(t *testing.T) {
	r := newRig(t, []turn{{stream: asks}})
	g := r.goal()
	r.answer(g.Card, "Start")
	f := r.until("the run's question", r.waiting(g.ID+"-1"))
	lost := r.run(f, g.ID+"-1").Card
	_ = goals.Change(r.home, func(f *goals.File) error { _, run := f.Run(g.ID + "-1"); run.Card = ""; return nil })
	f = r.until("a card again", r.waiting(g.ID+"-1"))
	r.waitsHaveCards(f)
	if again := r.run(f, g.ID+"-1").Card; again == lost {
		t.Fatal("no new card")
	}

	// He dismisses it: the run ends rather than ask again.
	if _, err := cards.Withdraw(r.home, r.run(f, g.ID+"-1").Card, "not needed", time.Now()); err != nil {
		t.Fatal(err)
	}
	f = r.until("the run ended", r.state(g.ID+"-1", goals.Ended))
	r.waitsHaveCards(f)
}

func TestAGoalsCardsWaitBehindItsOpenOne(t *testing.T) {
	r := newRig(t, []turn{{stream: asks}})
	g := r.goal(goals.RunSpec{Title: "Keep a role per page"}, goals.RunSpec{Title: "Show roles on the list"})
	r.answer(g.Card, "Start")
	f := r.until("run 1's question", r.waiting(g.ID+"-1"))
	r.waitsHaveCards(f)
	start, ask := r.card(r.run(f, g.ID+"-2").Card), r.card(r.run(f, g.ID+"-1").Card)
	all, _ := cards.Load(r.home)
	if start.Kind != cards.Start || start.Goal != ask.Goal || cards.Behind(all, ask) != start.ID || cards.WaitingBehind(all, start) != 1 {
		t.Errorf("run 2's Start card %+v; run 1's question behind %q", start, cards.Behind(all, ask))
	}
}

func TestThreadCards(t *testing.T) {
	since := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	waits := []ThreadWait{{ID: "local_a", Title: "Fix the sync", Track: "ox", Ask: "**Call:** keep pages he only follows, or drop them?", Since: since}, {ID: "local_b", Title: "Review", Ask: "Call: x?", Since: since},
		{ID: "local_c", Ask: "Call: x?", Since: since}, {ID: "local_d", Ask: "Fact: which org?", Since: since}, {ID: "local_e", Ask: "Call: x?", Since: since}, {ID: "local_f", Ask: "Do: log in to AWS at https://aws.example.com", Since: since}}
	all := []cards.Card{
		{ID: "c1", State: cards.Open, Thread: "local_b"},
		{ID: "c2", State: cards.Answered, Thread: "local_c", AnsweredAt: since.Add(time.Minute)},
		{ID: "c3", State: cards.Answered, Thread: "local_d", AnsweredAt: since.Add(-time.Minute)},
		{ID: "c4", State: cards.Open, Thread: "local_gone", Source: "engine:local_gone"},
		{ID: "c5", State: cards.Open, Thread: "local_gone2", Source: "thread:local_gone2"},
		{ID: "c6", State: cards.Withdrawn, Thread: "local_e", Updated: since.Add(time.Minute)},
		{ID: "c7", State: cards.Withdrawn, Auto: true, Thread: "local_f", Updated: since.Add(time.Minute)},
	}
	raise, withdraw, retire := ThreadCards(waits, all, stopList)
	var got []string
	for _, c := range raise {
		got = append(got, c.Thread)
		if c.Source != "engine:"+c.Thread || c.Goal != "thread:"+c.Thread {
			t.Errorf("a thread's card = %+v", c)
		}
	}
	if q := raise[0].Question; q != "Keep pages he only follows, or drop them?" || raise[0].Where != "Fix the sync" || raise[0].Kind != cards.Call {
		t.Errorf("the card asks %s %q from %q, want the thread's own question and kind", raise[0].Kind, q, raise[0].Where)
	}
	if k := raise[1].Kind; k != cards.Fact {
		t.Errorf("a Fact asked as %s", k)
	}
	if c := raise[2]; c.Kind != cards.Do || c.Link != "https://aws.example.com" || strings.Join(c.Options, ",") != "Done,Not needed" {
		t.Errorf("a Do card = %+v", c)
	}
	if len(retire) != 0 {
		t.Errorf("retired %q with every question kinded", retire)
	}
	if !slices.Equal(got, []string{"local_a", "local_d", "local_f"}) {
		t.Errorf("raised for %q: a waiting thread with no card, one answered before it last moved, or one ox withdrew; never one he put away", got)
	}
	if !slices.Equal(withdraw, []string{"c4"}) {
		t.Errorf("withdrawn %q: only the engine's own, once its thread moved on", withdraw)
	}
}

func TestAThreadWaitingWithoutACardGetsOne(t *testing.T) {
	r := newRig(t, nil, func(c *Config) {
		c.Threads = func() []ThreadWait {
			return []ThreadWait{{ID: "local_x1", Title: "Sync fix", Ask: "Call: keep the pages?", Since: time.Now()}}
		}
	})
	r.eng.Tick()
	all, _ := cards.Load(r.home)
	if len(all) != 1 || all[0].Thread != "local_x1" || all[0].State != cards.Open {
		t.Fatalf("cards = %+v", all)
	}
	r.eng.Tick()
	if all, _ := cards.Load(r.home); len(all) != 1 {
		t.Error("a second card for the same thread")
	}
}

var stopList = stops.Parse("- Send: x\n- Delete: x\n- Merge: x\n- Call: x\n- Fact: x\n- Do: x\n")

// The card gate holds for the engine's thread cards too: a thread that
// ended on words with no stop kind, or pointing at an open card, raises
// none, and a card the engine raised for it before the gate goes, as ox's
// own withdrawal (Auto), so the thread shows as a quiet row.
func TestTheEngineGatesThreadCards(t *testing.T) {
	since := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	all := []cards.Card{
		{ID: "c1", State: cards.Open, Thread: "local_old", Source: "engine:local_old", Kind: cards.Call, Question: "What do you want to work on?"},
		{ID: "c9", State: cards.Open, Source: "cli", Kind: cards.Fact, Question: "Which org?"},
	}
	waits := []ThreadWait{
		{ID: "local_old", Ask: "What do you want to work on?", Since: since},
		{ID: "local_plain", Ask: "Should I go on?", Since: since},
		{ID: "local_ptr", Ask: "Call: answer card c9 first", Since: since},
	}
	raise, withdraw, retire := ThreadCards(waits, all, stopList)
	if len(raise) != 0 || len(withdraw) != 0 || !slices.Equal(retire, []string{"c1"}) {
		t.Errorf("raise %+v, withdraw %v, retire %v", raise, withdraw, retire)
	}

	r := newRig(t, nil, func(c *Config) {
		c.Threads = func() []ThreadWait {
			return []ThreadWait{{ID: "local_x1", Title: "Sync fix", Ask: "What do you want to work on?", Since: time.Now()}}
		}
	})
	old, err := cards.Add(r.home, cards.Card{Kind: cards.Call, Question: "What do you want to work on?", Thread: "local_x1", Source: "engine:local_x1"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	r.eng.Tick()
	got := r.card(old.ID)
	if got.State != cards.Withdrawn || !got.Auto || got.Why != cards.Quiet {
		t.Errorf("the engine's card from before the gate: %s auto=%v %q", got.State, got.Auto, got.Why)
	}
	if all, _ := cards.Load(r.home); len(all) != 1 {
		t.Errorf("a new card for a thread that ended on words: %+v", all)
	}
}

// A card a thread raised clears once he carries on in that thread in the
// app: every open card from it, a Merge card aside, and only the cards
// raised before his turn there.
func TestCarryingOnInTheAppClearsTheThreadsCards(t *testing.T) {
	moved := map[string]time.Time{}
	r := newRig(t, nil, func(c *Config) {
		c.Moved = func(thread string) time.Time { return moved[thread] }
	})
	at := time.Now().Add(-time.Hour)
	add := func(c cards.Card) cards.Card {
		t.Helper()
		got, err := cards.Add(r.home, c, at)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	call := add(cards.Card{Kind: cards.Call, Question: "Ship it now?", Options: []string{"Ship it"}, Source: cards.SourceThread + "local_a", Thread: "local_a"})
	send := add(cards.Card{Kind: cards.Send, Question: "Post the reply?", Text: "Done.", Source: cards.SourceThread + "local_a", Thread: "local_a"})
	merge := add(cards.Card{Kind: cards.Merge, Question: "Merge ox#9?", Link: "https://github.com/ashvinbhat/ox/pull/9", Source: cards.SourceThread + "local_a", Thread: "local_a"})
	quiet := add(cards.Card{Kind: cards.Call, Question: "Which name?", Options: []string{"ox"}, Source: cards.SourceThread + "local_b", Thread: "local_b"})

	r.eng.Tick()
	if got := r.card(call.ID); got.State != cards.Open {
		t.Fatalf("a thread that hasn't moved lost its card: %s %q", got.State, got.Why)
	}

	moved["local_a"] = at.Add(-time.Minute) // a turn from before the card
	r.eng.Tick()
	if got := r.card(call.ID); got.State != cards.Open {
		t.Fatalf("a turn before the card cleared it: %q", got.Why)
	}

	moved["local_a"] = at.Add(time.Minute)
	r.eng.Tick()
	for _, c := range []cards.Card{call, send} {
		if got := r.card(c.ID); got.State != cards.Withdrawn || got.Why != cards.CarriedOn {
			t.Errorf("%s after he carried on in the app: %s %q, want it withdrawn: %q", c.Question, got.State, got.Why, cards.CarriedOn)
		}
	}
	if got := r.card(merge.ID); got.State != cards.Open {
		t.Errorf("a Merge card closed on a turn: %q", got.Why)
	}
	if got := r.card(quiet.ID); got.State != cards.Open {
		t.Errorf("another thread's card closed: %q", got.Why)
	}
}

func TestATaskDoneWithdrawsItsCards(t *testing.T) {
	r := newRig(t, nil)
	now := time.Now()
	c, err := cards.Add(r.home, cards.Card{Kind: cards.Call, Question: "Which way?", Goal: "task:42", Source: cards.SourceCLI}, now)
	if err != nil {
		t.Fatal(err)
	}
	g := r.goal()
	_ = goals.Change(r.home, func(f *goals.File) error { f.Goal(g.ID).Task = 43; return nil })
	r.tasks.set(42, "done")
	r.tasks.set(43, "dropped")
	r.eng.Tick()
	if got := r.card(c.ID); got.State != cards.Withdrawn || !strings.Contains(got.Why, "#42 is done") {
		t.Errorf("a card on a done task: %s %q", got.State, got.Why)
	}
	f, _ := goals.Load(r.home)
	if got := f.Goal(g.ID); got.State != goals.Done || r.card(g.Card).State != cards.Withdrawn {
		t.Errorf("a goal whose task was dropped: %s, its Start card %s", got.State, r.card(g.Card).State)
	}
}

func TestGHNeverMerges(t *testing.T) {
	for _, args := range [][]string{{"pr", "merge", "7"}, {"api", "-X", "PUT", "repos/o/r/pulls/7/merge"}, {"pr", "create", "--auto"}, {"pr"}, {"repo", "view"}} {
		if err := neverMerges(args); !errors.Is(err, ErrNeverMerges) {
			t.Errorf("gh %q got through", args)
		}
	}
	for _, args := range [][]string{{"pr", "view", "7", "--json", "state"}, {"pr", "create", "--title", "merge"}} {
		if err := neverMerges(args); err != nil {
			t.Errorf("gh %q refused: %v", args, err)
		}
	}

	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	log := filepath.Join(t.TempDir(), "gh.log")
	t.Setenv("FAKE_GH_LOG", log)
	bin, _ := filepath.Abs("testdata/fakegh")
	repo := newRepo(t)
	origin := t.TempDir()
	git(t, origin, "init", "-q", "--bare")
	git(t, repo, "remote", "add", "origin", origin)
	git(t, repo, "checkout", "-q", "-b", "crew/r1")
	gh := GH{Bin: bin}
	ctx := context.Background()
	url, err := gh.Publish(ctx, PR{Repo: repo, Worktree: repo, Branch: "crew/r1", Base: "main", Title: "Keep roles", Body: "body"})
	if err != nil || url != "https://github.com/example/scratch/pull/7" {
		t.Fatalf("Publish = %q, %v", url, err)
	}
	if git(t, origin, "--git-dir=.", "rev-parse", "crew/r1") == "" {
		t.Error("the branch wasn't pushed")
	}
	if s, err := gh.State(ctx, url); err != nil || s != "MERGED" {
		t.Errorf("State = %q, %v", s, err)
	}
	if _, err := gh.gh(ctx, "", "pr", "merge", url, "--squash"); !errors.Is(err, ErrNeverMerges) {
		t.Errorf("gh pr merge = %v", err)
	}
	b, _ := os.ReadFile(log)
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if strings.HasPrefix(line, "pr merge") || strings.Contains(line, "--auto") {
			t.Errorf("gh ran %q", line)
		}
	}
}

// A gh command that fails says which command it was, the whole line with
// the PR's body clipped, and all it said, for the card to fold.
func TestAFailedGHCommandSaysWhatRanAndWhatItSaid(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("FAKE_GH_LOG", filepath.Join(t.TempDir(), "gh.log"))
	t.Setenv("FAKE_GH_FAIL_CREATE", "pull request create failed: GraphQL: No commits between main and crew/r1")
	bin, _ := filepath.Abs("testdata/fakegh")
	repo := newRepo(t)
	origin := t.TempDir()
	git(t, origin, "init", "-q", "--bare")
	git(t, repo, "remote", "add", "origin", origin)
	git(t, repo, "checkout", "-q", "-b", "crew/r1")
	body := strings.Repeat("A long body. ", 40)
	_, err := GH{Bin: bin}.Publish(context.Background(), PR{Repo: repo, Worktree: repo, Branch: "crew/r1", Base: "main", Title: "Keep roles", Body: body})
	var ce *CmdError
	if !errors.As(err, &ce) {
		t.Fatalf("Publish = %v, want a *CmdError", err)
	}
	if ce.What != "gh pr create" || err.Error() != "gh pr create: pull request create failed: GraphQL: No commits between main and crew/r1" {
		t.Errorf("error = %q (%q)", err, ce.What)
	}
	if !strings.HasPrefix(ce.Line, `gh pr create --head crew/r1 --title "Keep roles" --body "A long body.`) || strings.Contains(ce.Line, body) || !strings.HasSuffix(ce.Line, "--base main") {
		t.Errorf("line = %q", ce.Line)
	}
	if ce.Out != "pull request create failed: GraphQL: No commits between main and crew/r1" {
		t.Errorf("out = %q", ce.Out)
	}
	git(t, repo, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone"))
	_, err = GH{Bin: bin}.Publish(context.Background(), PR{Repo: repo, Worktree: repo, Branch: "crew/r1", Title: "Keep roles", Body: "b"})
	if !errors.As(err, &ce) || ce.What != "git push" || ce.Line != "git push --set-upstream origin crew/r1" || ce.Out == "" {
		t.Errorf("a failed push = %v (%+v)", err, ce)
	}
}

// A PR on a repo readygate covers opens as a draft; any other opens ready.
func TestPublishOpensADraftWhereTheAPIAutomationTestIsDue(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	bin, _ := filepath.Abs("testdata/fakegh")
	opened := func(url, file string) string {
		t.Helper()
		log := filepath.Join(t.TempDir(), "gh.log")
		t.Setenv("FAKE_GH_LOG", log)
		repo := newRepo(t)
		origin := t.TempDir()
		git(t, origin, "init", "-q", "--bare")
		git(t, repo, "remote", "add", "origin", url)
		git(t, repo, "remote", "set-url", "--push", "origin", origin)
		git(t, repo, "update-ref", "refs/remotes/origin/main", "HEAD")
		git(t, repo, "checkout", "-q", "-b", "crew/r1")
		if err := os.MkdirAll(filepath.Dir(filepath.Join(repo, file)), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(repo, file), "x\n")
		git(t, repo, "add", "-A")
		git(t, repo, "commit", "-q", "-m", "change")
		if _, err := (GH{Bin: bin}).Publish(context.Background(), PR{Repo: repo, Worktree: repo, Branch: "crew/r1", Base: "main", Title: "Fix", Body: "Fixes the planner."}); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(log)
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "pr create") {
				return line
			}
		}
		t.Fatalf("no pr create in %q", b)
		return ""
	}
	if got := opened("git@github.com:CBX1/backend.git", "Planner.java"); !strings.HasSuffix(got, "--base main --draft") {
		t.Errorf("a backend PR opened as %q, want a draft", got)
	}
	for _, c := range []struct{ url, file string }{{"https://github.com/CBX1/frontend.git", "app/api/agentic/route.ts"}, {"git@github.com:CBX1/frontend.git", "components/button.tsx"}, {"git@github.com:CBX1/hermes.git", "README.md"}} {
		if got := opened(c.url, c.file); !strings.HasSuffix(got, "--draft") {
			t.Errorf("%s (%s) opened as %q, want a draft", c.url, c.file, got)
		}
	}
	if got := opened("git@github.com:ashvinbhat/ox.git", "main.go"); strings.Contains(got, "--draft") {
		t.Errorf("an ox PR opened as %q, want ready", got)
	}
}

type fakePub struct {
	mu    sync.Mutex
	prs   []PR
	state string
	fail  []error // the next tries' errors, in order
	tries int
}

func (p *fakePub) Publish(_ context.Context, pr PR) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tries++
	if len(p.fail) > 0 {
		err := p.fail[0]
		p.fail = p.fail[1:]
		return "", err
	}
	p.prs = append(p.prs, pr)
	return "https://github.com/example/scratch/pull/" + strconv.Itoa(len(p.prs)), nil
}

func (p *fakePub) failNext(errs ...error) {
	p.mu.Lock()
	p.fail = append(p.fail, errs...)
	p.mu.Unlock()
}

func (p *fakePub) count() (tries, prs int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.tries, len(p.prs)
}

func (p *fakePub) State(context.Context, string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state, nil
}

func (p *fakePub) set(s string) { p.mu.Lock(); p.state = s; p.mu.Unlock() }

type fakeTasks struct {
	mu     sync.Mutex
	added  string
	status map[int]string
	done   map[int]string
}

func (y *fakeTasks) Add(key, title, track string) (int, error) {
	y.mu.Lock()
	defer y.mu.Unlock()
	y.added = key + "|" + title + "|" + track
	return 41, nil
}

func (y *fakeTasks) Status(n int) (string, []string, error) {
	y.mu.Lock()
	defer y.mu.Unlock()
	s, ok := y.status[n]
	if !ok {
		return "in_progress", nil, nil
	}
	return s, nil, nil
}

func (y *fakeTasks) Done(n int, outcome string) error {
	y.mu.Lock()
	defer y.mu.Unlock()
	if y.done == nil {
		y.done = map[int]string{}
	}
	y.done[n] = outcome
	return nil
}

func (y *fakeTasks) set(n int, s string) { y.mu.Lock(); y.status[n] = s; y.mu.Unlock() }

type fakeFly struct {
	flew   FlyRun
	landed string
}

func (f *fakeFly) Fly(r FlyRun) (string, error) { f.flew = r; return "chat-fly", nil }
func (f *fakeFly) Land(string) (string, error)  { return f.landed, nil }

func newRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	git(t, repo, "init", "-q", "-b", "main")
	git(t, repo, "config", "user.name", "Test")
	git(t, repo, "config", "user.email", "test@example.com")
	git(t, repo, "config", "commit.gpgsign", "false")
	writeFile(t, filepath.Join(repo, "README.md"), "# scratch\n")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-q", "-m", "init")
	return repo
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeFile(t *testing.T, path, s string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	b, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, to, string(b))
}

func TestShortDur(t *testing.T) {
	for d, want := range map[time.Duration]string{20 * time.Minute: "20 minutes", time.Minute: "1 minute", 75 * time.Second: "75 seconds", 2 * time.Hour: "2 hours", 90 * time.Minute: "90 minutes"} {
		if got := shortDur(d); got != want {
			t.Errorf("shortDur(%s) = %q, want %q", d, got, want)
		}
	}
}

// A run starts from origin's base, fetched now, so it builds on what the
// goal's earlier runs merged on GitHub; without an origin, the local one.
func TestARunStartsFromWhatOriginMerged(t *testing.T) {
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repo := newRepo(t)
	if got := freshBase(repo, ""); got != "main" {
		t.Errorf("no origin: base = %q, want main", got)
	}
	origin := filepath.Join(t.TempDir(), "origin.git")
	git(t, repo, "init", "-q", "--bare", "-b", "main", origin)
	git(t, repo, "remote", "add", "origin", origin)
	git(t, repo, "push", "-q", "origin", "main")
	other := filepath.Join(t.TempDir(), "other")
	git(t, repo, "clone", "-q", origin, other)
	git(t, other, "config", "user.email", "test@example.com")
	git(t, other, "config", "user.name", "Test")
	writeFile(t, filepath.Join(other, "merged.txt"), "run 1's work\n")
	git(t, other, "add", ".")
	git(t, other, "commit", "-q", "-m", "run 1 merged")
	git(t, other, "push", "-q", "origin", "main")
	if got := freshBase(repo, ""); got != "origin/main" {
		t.Fatalf("base = %q, want origin/main", got)
	}
	if git(t, repo, "rev-parse", "origin/main") != git(t, other, "rev-parse", "HEAD") {
		t.Error("origin/main wasn't fetched")
	}
	if got := freshBase(repo, "nope"); got != "nope" {
		t.Errorf("a base origin lacks = %q, want it as given", got)
	}
}

// A builder that reports it couldn't finish raises a card with its own
// account of what's in the way, not a generic error, folded under a plain
// headline: the raw words never headline the card.
func TestAFailedTurnsCardSaysWhatTheAgentSaid(t *testing.T) {
	r := newRig(t, []turn{{stream: checkFail}})
	g := r.goal()
	r.answer(g.Card, "Start")
	f := r.until("a card for the failed turn", r.waiting(g.ID+"-1"))
	run := r.run(f, g.ID+"-1")
	all, _ := cards.Load(r.home)
	for _, c := range all {
		if c.ID == run.Card && (c.Question != "Run 1 stopped short. Try again?" || !strings.Contains(c.Full, "TestRoles fails: the second page loses its role")) {
			t.Errorf("the card = %q, in full %q", c.Question, c.Full)
		}
	}
	if logged(run, "its turn ended short: TestRoles fails") != 1 {
		t.Errorf("log = %+v", run.Log)
	}
}

// His message to a run stalled on "Try again?" is his go: its card goes
// and the next turn carries his words.
func TestAMessageCarriesAStalledRunOn(t *testing.T) {
	r := newRig(t, []turn{{stream: checkFail}, {stream: checkFail}})
	g := r.goal()
	r.answer(g.Card, "Start")
	f := r.until("a card for the failed turn", r.waiting(g.ID+"-1"))
	card := r.run(f, g.ID+"-1").Card
	said, err := r.eng.Message(g.ID+"-1", "That test isn't yours: leave it and report done.")
	if err != nil || said != "Sent. It carries on with your message." {
		t.Fatalf("Message = %q, %v", said, err)
	}
	r.until("the second turn", func(goals.File) bool { return r.calls() == 2 })
	if in := r.recorded("stdin", 2) + r.recorded("args", 2); !strings.Contains(in, "That test isn't yours: leave it and report done.") {
		t.Errorf("the next turn lacks his message:\n%s", in)
	}
	all, _ := cards.Load(r.home)
	for _, c := range all {
		if c.ID == card && c.State != cards.Withdrawn {
			t.Errorf("the Try again card is %s", c.State)
		}
	}
}

// Drover's note to a run is Drover's: it never answers his card, withdraws
// it or restarts a stalled run.
func TestDroversNoteIsNeverHisAnswer(t *testing.T) {
	r := newRig(t, []turn{{stream: checkFail}, {stream: checkFail}})
	g := r.goal()
	r.answer(g.Card, "Start")
	f := r.until("a card for the failed turn", r.waiting(g.ID+"-1"))
	run := r.run(f, g.ID+"-1")
	if _, err := r.eng.DroverNote(run.ID, "Ashvin says: try again"); err == nil || !strings.Contains(err.Error(), "waits on Ashvin's card") {
		t.Fatalf("DroverNote to a waiting run = %v", err)
	}
	f, _ = goals.Load(r.home)
	after := r.run(f, run.ID)
	if after.State != goals.Waiting || after.Card != run.Card || len(after.Inbox) != len(run.Inbox) {
		t.Errorf("Drover's note moved the run: %+v", after)
	}
	all, _ := cards.Load(r.home)
	for _, c := range all {
		if c.ID == run.Card && c.State != cards.Open {
			t.Errorf("Drover's note took his card: %s", c.State)
		}
	}
}

// Moving a goal moves its open cards with it, and says where it was.
func TestMoveGoalTakesItsCards(t *testing.T) {
	r := newRig(t, nil)
	g := r.goal()
	from, err := r.eng.MoveGoal(g.ID, "bugs")
	if err != nil || from != "ox" {
		t.Fatalf("move = %q, %v", from, err)
	}
	f, _ := goals.Load(r.home)
	if f.Goal(g.ID).Track != "bugs" || r.card(g.Card).Track != "bugs" {
		t.Errorf("goal on %s, card on %s", f.Goal(g.ID).Track, r.card(g.Card).Track)
	}
	if _, err := r.eng.MoveGoal(g.ID, "bugs"); err == nil {
		t.Error("moved to the track it's on")
	}
	if _, err := r.eng.MoveGoal("g99", "bugs"); !errors.Is(err, ErrNotFound) {
		t.Errorf("no goal = %v", err)
	}
}

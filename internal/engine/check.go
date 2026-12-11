package engine

import (
	"fmt"
	"strings"

	"github.com/ashvinbhat/ox/internal/crew"
	"github.com/ashvinbhat/ox/internal/goals"
)

// CheckInput is all a fresh checker is told: the brief and where the diff
// starts. Never the builder's step results, his answers to it, or the
// engine's log: the checker judges the change, not the story of it.
type CheckInput struct {
	Goal     string
	EndState string
	DoneWhen string
	Brief    string
	N        int // which run of the goal it is
	Runs     int // how many runs the goal has
	Run      string
	RunBrief string
	Steps    []string
	Base     string // the commit the run started from
	// Profile is the repo's profile: the check runs its recipe, not the
	// whole suite. Nil for a repo with none.
	Profile *crew.Profile
}

// checkInput takes a checker's input from the goal and the run's brief.
func checkInput(g goals.Goal, r goals.Run, base string) CheckInput {
	return CheckInput{Goal: g.Title, EndState: g.EndState, DoneWhen: g.DoneWhen, Brief: g.Brief,
		N: r.N, Runs: len(g.Runs), Run: r.Title, RunBrief: r.Brief, Steps: r.Steps, Base: base}
}

// codeSteps are the steps a checker judges: all but those asking for a
// commit, a push or a PR, which ox does itself once the check passes. A
// goal written before ox refused them may still hold one.
func codeSteps(steps []string) []string {
	var out []string
	for _, s := range steps {
		if !goals.AsksForPR(s) {
			out = append(out, s)
		}
	}
	return out
}

// CheckPrompt is the fresh checker's whole prompt. It judges the code
// against done when, never against a PR: ox puts the PR up only once the
// check passes.
func CheckPrompt(in CheckInput) string {
	var s strings.Builder
	s.WriteString("You're the fresh check in ox. Another agent made one change toward a goal. You didn't see it work and you won't hear its account: judge the change only by what it was asked to do, the diff and the repo.\n\n")
	fmt.Fprintf(&s, "The change: run %d of the goal %q: %s\n", in.N, in.Goal, in.Run)
	if b := strings.TrimSpace(in.RunBrief); b != "" {
		fmt.Fprintf(&s, "%s\n", b)
	}
	if steps := codeSteps(in.Steps); len(steps) > 0 {
		s.WriteString("\nIts steps:\n")
		for i, st := range steps {
			fmt.Fprintf(&s, "%d. %s\n", i+1, st)
		}
	}
	fmt.Fprintf(&s, "\nDone when: %s\n", in.DoneWhen)
	if in.Runs > 1 {
		s.WriteString("This is one run of several: earlier runs did other parts of the goal and later runs will do the rest. Judge done when only for the parts its steps cover.\n")
	}
	fmt.Fprintf(&s, "\nThe goal, for background:\nEnd state: %s\n", in.EndState)
	if b := strings.TrimSpace(in.Brief); b != "" {
		fmt.Fprintf(&s, "The goal's brief:\n%s\n", b)
	}
	fmt.Fprintf(&s, "\nHow to check:\n- The current directory is a git worktree at the change. Read it with: git diff %s..HEAD\n", in.Base)
	if p := in.Profile; p != nil {
		s.WriteString(p.Rules("the change"))
		s.WriteString(`- A test that fails fails the change: name it.
- Then, where it can run here with no secrets and no services, a live check: run what the change touched the way its user would and see it do what its steps say. Where it can't, say so under unsure, and don't fail the change for that.
`)
	} else {
		s.WriteString(`- Run the repo's whole test suite the way CI would, with no filter (for Go: go test ./... without -run). A test that fails anywhere fails the change, even one it didn't touch: name it.
- Then a live check: run what the change touched the way its user would (the command, the page, the endpoint) and see it do what its steps say.
`)
	}
	report := `{"status": "done", "summary": "the test command you ran and its result, then the live check and what you saw, in a sentence or two", "unsure": ["anything you couldn't check"]}`
	if in.Profile != nil {
		report = `{"status": "done", "summary": "the test command you ran and its result, then the live check and what you saw, in a sentence or two", "unsure": ["anything you couldn't check"], "his": ["a command or test only Ashvin can run, and why"]}`
	}
	fmt.Fprintf(&s, `- Don't fix anything, commit or push. You only judge.
- Judge the code against done when. Fail it when a test fails, the code doesn't do what done when asks of it, the live check doesn't show what its steps say, or the diff leaves out one of its steps. Code it touched outside its steps doesn't fail it: name it in the summary.
- ox commits, pushes and opens the PR itself, and only once this check passes. A commit, a push, a PR or the PR's CI is never part of what you judge: where done when, the end state or a brief asks for one, skip that part and never fail the change for it.
- End your last message with this block, JSON inside:
<ox-report>
%s
</ox-report>
Use "status": "done" when the change passes, "failed" when it doesn't, and say in the summary what failed.
`, report)
	return s.String()
}

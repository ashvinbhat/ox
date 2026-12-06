package engine

import (
	"fmt"
	"strings"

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
	Run      string
	RunBrief string
	Steps    []string
	Base     string // the commit the run started from
}

// checkInput takes a checker's input from the goal and the run's brief.
func checkInput(g goals.Goal, r goals.Run, base string) CheckInput {
	return CheckInput{Goal: g.Title, EndState: g.EndState, DoneWhen: g.DoneWhen, Brief: g.Brief,
		N: r.N, Run: r.Title, RunBrief: r.Brief, Steps: r.Steps, Base: base}
}

// CheckPrompt is the fresh checker's whole prompt.
func CheckPrompt(in CheckInput) string {
	var s strings.Builder
	s.WriteString("You're the fresh check in ox. Another agent made one change toward a goal. You didn't see it work and you won't hear its account: judge the change only by what it was asked to do, the diff and the repo.\n\n")
	fmt.Fprintf(&s, "The change: run %d of the goal %q: %s\n", in.N, in.Goal, in.Run)
	if b := strings.TrimSpace(in.RunBrief); b != "" {
		fmt.Fprintf(&s, "%s\n", b)
	}
	if len(in.Steps) > 0 {
		s.WriteString("\nIts steps:\n")
		for i, st := range in.Steps {
			fmt.Fprintf(&s, "%d. %s\n", i+1, st)
		}
	}
	s.WriteString("\nThe goal, for background only: earlier runs did other parts of it and later runs will do the rest, so don't fail this change for parts its steps don't cover.\n")
	fmt.Fprintf(&s, "End state: %s\nDone when: %s\n", in.EndState, in.DoneWhen)
	if b := strings.TrimSpace(in.Brief); b != "" {
		fmt.Fprintf(&s, "The goal's brief:\n%s\n", b)
	}
	fmt.Fprintf(&s, `
How to check:
- The current directory is a git worktree at the change. Read it with: git diff %s..HEAD
- Run the repo's whole test suite the way CI would, with no filter (for Go: go test ./... without -run). A test that fails anywhere fails the change, even one it didn't touch: name it.
- Then a live check: run what the change touched the way its user would (the command, the page, the endpoint) and see it do what its steps say.
- Don't fix anything, commit or push. You only judge.
- Fail it when a test fails, the live check doesn't show what its steps say, or the diff leaves out one of its steps. Code it touched outside its steps doesn't fail it: name it in the summary.
- End your last message with this block, JSON inside:
<ox-report>
{"status": "done", "summary": "the test command you ran and its result, then the live check and what you saw, in a sentence or two", "unsure": ["anything you couldn't check"]}
</ox-report>
Use "status": "done" when the change passes, "failed" when it doesn't, and say in the summary what failed.
`, in.Base)
	return s.String()
}

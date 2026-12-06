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
	Run      string
	RunBrief string
	Steps    []string
	Base     string // the commit the run started from
}

// checkInput takes a checker's input from the goal and the run's brief.
func checkInput(g goals.Goal, r goals.Run, base string) CheckInput {
	return CheckInput{Goal: g.Title, EndState: g.EndState, DoneWhen: g.DoneWhen, Brief: g.Brief,
		Run: r.Title, RunBrief: r.Brief, Steps: r.Steps, Base: base}
}

// CheckPrompt is the fresh checker's whole prompt.
func CheckPrompt(in CheckInput) string {
	var s strings.Builder
	s.WriteString("You're the fresh check in ox. Another agent made a change for the brief below. You didn't see it work and you won't hear its account: judge the change only by the brief, the diff and the repo.\n\n")
	fmt.Fprintf(&s, "Goal: %s\nEnd state: %s\nDone when: %s\n", in.Goal, in.EndState, in.DoneWhen)
	if b := strings.TrimSpace(in.Brief); b != "" {
		fmt.Fprintf(&s, "\nThe goal's brief:\n%s\n", b)
	}
	fmt.Fprintf(&s, "\nThe change: %s\n", in.Run)
	if b := strings.TrimSpace(in.RunBrief); b != "" {
		fmt.Fprintf(&s, "%s\n", b)
	}
	if len(in.Steps) > 0 {
		s.WriteString("\nIts steps:\n")
		for i, st := range in.Steps {
			fmt.Fprintf(&s, "%d. %s\n", i+1, st)
		}
	}
	fmt.Fprintf(&s, `
How to check:
- The current directory is a git worktree at the change. Read it with: git diff %s..HEAD
- Run the repo's tests that cover the change, and any test the brief names.
- Then a live check: run what the change touched the way its user would (the command, the page, the endpoint) and see it do what the brief says.
- Don't fix anything, commit or push. You only judge.
- Fail it when a test fails, the live check doesn't show the end state, or the diff leaves out part of the brief.
- End your last message with this block, JSON inside:
<ox-report>
{"status": "done", "summary": "what you ran and what you saw, in a sentence or two", "unsure": ["anything you couldn't check"]}
</ox-report>
Use "status": "done" when the change passes, "failed" when it doesn't, and say in the summary what failed.
`, in.Base)
	return s.String()
}

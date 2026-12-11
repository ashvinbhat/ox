// Package crew runs one crew member: a headless agent (Claude Code, Gemini
// CLI or opencode) that works from a typed brief in its own git worktree,
// streams normalized events, and ends with a typed report.
//
// Each run lives in ~/.ox/runs/<id>/: brief.json, run.json, events.jsonl,
// report.json, the agent's raw stdout (stream.jsonl) and stderr, and
// worktree/, a git worktree on branch crew/<id> cut from the brief's base.
// ox, not the agent, commits the agent's changes once it reports done.
package crew

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// Brief is what a crew member is asked to do.
type Brief struct {
	ID         string   `json:"id"`
	Goal       string   `json:"goal"`
	DoneWhen   []string `json:"done_when,omitempty"`
	StayInside []string `json:"stay_inside,omitempty"`
	ReportBack []string `json:"report_back,omitempty"`
	Repo       string   `json:"repo"`
	BaseBranch string   `json:"base_branch,omitempty"`
	// Steps are the run's steps in order. The agent marks each one done
	// with an <ox-step> line, so the run's page shows where it is.
	Steps []string `json:"steps,omitempty"`
	// Asks lets the agent stop and ask Ashvin, with an <ox-ask> block, when
	// a choice is his. A goal's runs may; a lone crew run works alone.
	Asks bool `json:"asks,omitempty"`
	// Context is what the run is part of: its goal's end state and brief.
	Context string `json:"context,omitempty"`
	// Quick is a quick's one run: the agent says so in its report when the
	// ask needs more than one run, and the quick grows into a goal.
	Quick bool `json:"quick,omitempty"`
}

// LoadBrief reads a brief from a JSON file.
func LoadBrief(path string) (Brief, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Brief{}, err
	}
	var b Brief
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return Brief{}, fmt.Errorf("brief %s: %w", path, err)
	}
	return b, nil
}

// Validate checks what a run can't start without.
func (b Brief) Validate() error {
	switch {
	case strings.TrimSpace(b.Goal) == "":
		return fmt.Errorf("brief has no goal")
	case strings.ContainsAny(b.Goal, "\r\n"):
		return fmt.Errorf("brief goal is one line")
	case b.Repo == "":
		return fmt.Errorf("brief has no repo")
	}
	return nil
}

// Prompt is the brief as the agent reads it.
func (b Brief) Prompt() string {
	var s strings.Builder
	if b.Asks {
		s.WriteString("You're a crew member in ox, working from this brief. Ashvin answers only through cards: see below.\n\n")
	} else {
		s.WriteString("You're a crew member in ox, working alone from this brief. Nobody answers questions during the run.\n\n")
	}
	if c := strings.TrimSpace(b.Context); c != "" {
		fmt.Fprintf(&s, "Context:\n%s\n\n", c)
	}
	fmt.Fprintf(&s, "Goal: %s\n", b.Goal)
	list(&s, "Done when", b.DoneWhen)
	list(&s, "Stay inside (change files only under these paths)", b.StayInside)
	list(&s, "Report back", b.ReportBack)
	if len(b.Steps) > 0 {
		s.WriteString("\nSteps, in order:\n")
		for i, st := range b.Steps {
			fmt.Fprintf(&s, "%d. %s\n", i+1, st)
		}
		s.WriteString("When you finish a step, write one line on its own: <ox-step n=\"N\">what it found or changed, in a sentence</ox-step>\n")
	}
	if b.Asks {
		s.WriteString(`
When a choice is Ashvin's (a direction, a trade-off, something only he knows), stop and ask him. End your message with this block, JSON inside, and nothing after it:
<ox-ask>
{"kind": "Call", "question": "the question, in a line", "pick": "what you'd pick, and why", "options": ["your pick first", "the other"]}
</ox-ask>
"kind" is Call for a choice, Fact for something only he knows (then leave out options). His answer comes back as your next message.
`)
	}
	if b.Quick {
		s.WriteString(`
This is a quick: his one line is the whole brief, and it gets one run and one PR. When the ask needs more than one run (a second change after this one, a design he should see first, work in another repo), do what fits in this run, then end with "status": "more" and say in "more" what a second run must do. ox then makes it a goal and asks him for a brief.
`)
	}
	s.WriteString(`
How to work:
- Work only in the current directory, a git worktree made for this run.
- Don't commit, push or open a PR: ox does those once you finish. If the brief asks for one, that part is ox's: skip it, and don't ask about it.
- Run the tests that cover your change.
- If a step is blocked or refused, don't work around it. Say so in your report.
- End your last message with this block, JSON inside:
<ox-report>
{"status": "done", "summary": "what you changed, in a sentence or two", "unsure": ["anything you're not sure of"]}
</ox-report>
Use "status": "failed" when you couldn't meet the goal.
`)
	return s.String()
}

func list(s *strings.Builder, title string, items []string) {
	if len(items) == 0 {
		return
	}
	fmt.Fprintf(s, "\n%s:\n", title)
	for _, it := range items {
		fmt.Fprintf(s, "- %s\n", it)
	}
}

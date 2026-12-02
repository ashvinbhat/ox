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
	s.WriteString("You're a crew member in ox, working alone from this brief. Nobody answers questions during the run.\n\n")
	fmt.Fprintf(&s, "Goal: %s\n", b.Goal)
	list(&s, "Done when", b.DoneWhen)
	list(&s, "Stay inside (change files only under these paths)", b.StayInside)
	list(&s, "Report back", b.ReportBack)
	s.WriteString(`
How to work:
- Work only in the current directory, a git worktree made for this run.
- Don't commit, push or open a PR. ox commits your changes when you finish.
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

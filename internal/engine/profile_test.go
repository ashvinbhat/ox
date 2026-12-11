package engine

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/crew"
	"github.com/ashvinbhat/ox/internal/goals"
)

// fakeProfiles is ox.yaml's profiles: Save takes the draft as the repo's
// profile, as his Go would.
type fakeProfiles struct {
	mu    sync.Mutex
	by    map[string]crew.Profile
	saved []string
}

const draftYAML = "test: go test ./...\nhosts:\n    - proxy.golang.org\npr_title: '{title}'"

func (f *fakeProfiles) For(repo string) (crew.Profile, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.by[repo]
	return p, ok
}

func (f *fakeProfiles) Draft(string) (string, string) { return draftYAML, "CLAUDE.md" }

func (f *fakeProfiles) Save(repo, draft string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saved = append(f.saved, draft)
	f.by[repo] = crew.Profile{Test: "go test ./..."}
	return "/home/.ox/ox.yaml.before-profile-x", nil
}

func (f *fakeProfiles) set(repo string, p crew.Profile) {
	f.mu.Lock()
	f.by[repo] = p
	f.mu.Unlock()
}

// withProfiles gives the rig ox.yaml's profiles; the repo's is p, when
// set.
func withProfiles(f *fakeProfiles) func(*Config) {
	return func(c *Config) { c.Profiles = f }
}

// goalNow is the goal as goals.json holds it now.
func (r *rig) goalNow(id string) *goals.Goal {
	r.t.Helper()
	f, err := goals.Load(r.home)
	if err != nil {
		r.t.Fatal(err)
	}
	return f.Goal(id)
}

func newProfileRig(t *testing.T, turns []turn, p *crew.Profile) (*rig, *fakeProfiles) {
	f := &fakeProfiles{by: map[string]crew.Profile{}}
	r := newRig(t, turns, withProfiles(f))
	if p != nil {
		f.set(r.repo, *p)
	}
	return r, f
}

func TestARepoWithNoProfileAsksForOneBeforeItsStart(t *testing.T) {
	r, f := newProfileRig(t, []turn{{stream: stepsDone, edit: "README.md"}, {stream: checkPass}}, nil)
	g := r.goal()
	if g.Card != "" || g.ProfileCard == "" {
		t.Fatalf("the goal's Start card %q came before its profile card %q", g.Card, g.ProfileCard)
	}
	c := r.card(g.ProfileCard)
	name := filepath.Base(r.repo)
	if c.Kind != cards.Call || c.Question != "Use this test profile for "+name+"?" || !strings.Contains(c.Full, draftYAML) || !strings.Contains(c.Pick, "CLAUDE.md") {
		t.Errorf("the profile card = %+v", c)
	}
	if head, full := cards.Headline(c.Question); head != c.Question || full != "" {
		t.Errorf("the profile card's question doesn't fit a card: %q", c.Question)
	}
	if !strings.Contains(c.Undo, "ox.yaml.before-profile-"+name) {
		t.Errorf("undo = %q", c.Undo)
	}
	r.ticks(3)
	if r.calls() != 0 || r.goalNow(g.ID).Card != "" {
		t.Fatal("the goal moved before its repo had a profile")
	}

	r.answer(g.ProfileCard, optUseProfile)
	f2 := r.until("the Start card", func(f goals.File) bool { return f.Goal(g.ID).Card != "" })
	if len(f.saved) != 1 || f.saved[0] != draftYAML {
		t.Errorf("saved = %q, want the draft he saw", f.saved)
	}
	if start := r.card(f2.Goal(g.ID).Card); start.Kind != cards.Start {
		t.Errorf("after the profile came %+v", start)
	}
}

func TestHisOwnProfileEditWithdrawsTheCard(t *testing.T) {
	r, f := newProfileRig(t, nil, nil)
	g := r.goal()
	f.set(r.repo, crew.Profile{Test: "make test"})
	r.until("the Start card", func(f goals.File) bool { return f.Goal(g.ID).Card != "" })
	if c := r.card(g.ProfileCard); c.State != cards.Withdrawn || !c.Auto {
		t.Errorf("the profile card is %s (auto %v) once the repo has a profile", c.State, c.Auto)
	}
	if len(f.saved) != 0 {
		t.Error("ox wrote a profile he didn't Go")
	}
}

func TestAGoalWhoseStartCameFirstGoesOnAsBefore(t *testing.T) {
	r, f := newProfileRig(t, nil, &crew.Profile{Test: "make test"})
	g := r.goal()
	f.set(r.repo, crew.Profile{})
	f.mu.Lock()
	delete(f.by, r.repo)
	f.mu.Unlock()
	r.ticks(3)
	if now := r.goalNow(g.ID); now.ProfileCard != "" || r.card(g.Card).State != cards.Open {
		t.Errorf("a goal already at its Start card got a profile card: %+v", now)
	}
}

func TestStopTheGoalAtItsProfileCard(t *testing.T) {
	r, _ := newProfileRig(t, nil, nil)
	g := r.goal()
	r.answer(g.ProfileCard, optStopGoal)
	f := r.until("the goal stopped", func(f goals.File) bool { return f.Goal(g.ID).State == goals.Stopped })
	if f.Goal(g.ID).Card != "" {
		t.Error("a stopped goal raised its Start card")
	}
}

func TestTheCheckRunsTheRecipeAndNeedsThePassLine(t *testing.T) {
	p := &crew.Profile{Test: "go test ./... -run {tests}", Pass: "BUILD SUCCESS", His: []string{"make e2e"}}
	r, _ := newProfileRig(t, []turn{{stream: stepsDone, edit: "README.md"}, {stream: checkPass}, {stream: stepsDone, edit: "README.md"}, {stream: checkPass}}, p)
	g := r.goal()
	r.answer(g.Card, "Start")
	f := r.until("the first check", func(f goals.File) bool {
		_, run := f.Run(g.ID + "-1")
		return run != nil && len(run.Checks) > 0 && !run.Checks[0].Ended.IsZero()
	})
	c := r.run(f, g.ID+"-1").Checks[0]
	if c.Passed || !strings.HasPrefix(c.Summary, `No test output held the line "BUILD SUCCESS", so the tests didn't pass.`) {
		t.Errorf("a check whose output lacked the pass line = %+v", c)
	}
	for n, who := range map[int]string{1: "builder", 2: "checker"} {
		in := r.recorded("stdin", n)
		if !strings.Contains(in, "test recipe only, never the whole suite or another test command: go test ./... -run {tests}") || !strings.Contains(in, "Never run these: make e2e.") {
			t.Errorf("the %s didn't get the recipe:\n%s", who, in)
		}
	}
	if strings.Contains(r.recorded("stdin", 2), "whole test suite the way CI would") {
		t.Error("the checker still runs the whole suite")
	}
}

func TestACBX1PRAsksForItsTicketFirst(t *testing.T) {
	p := &crew.Profile{Test: "go test ./...", PRTitle: "CB-{ticket}: {title}", His: []string{"./mvnw clean install"}}
	r, _ := newProfileRig(t, []turn{{stream: stepsDone, edit: "README.md"}, {stream: checkPass}}, p)
	g := r.goal()
	r.answer(g.Card, "Start")
	f := r.until("the ticket card", r.waiting(g.ID+"-1"))
	run := r.run(f, g.ID+"-1")
	c := r.card(run.Card)
	if c.Kind != cards.Fact || c.Question != `Which CB ticket is "Roles survive the sync" for?` || c.Go != "Puts the PR up as: CB-<n>: Keep a role per page" {
		t.Errorf("the ticket card = %+v", c)
	}
	if tries, _ := r.pub.count(); tries != 0 {
		t.Fatal("the PR went up before its ticket")
	}

	r.answer(run.Card, "not sure")
	f = r.until("the ticket card again", func(f goals.File) bool {
		_, rn := f.Run(g.ID + "-1")
		return rn.State == goals.Waiting && rn.Card != run.Card && rn.Card != ""
	})
	r.answer(r.run(f, g.ID+"-1").Card, "it's cb-20412")
	f = r.until("the Merge card", func(f goals.File) bool {
		_, rn := f.Run(g.ID + "-1")
		return rn.State == goals.Review && rn.PR != ""
	})
	if len(r.pub.prs) != 1 || r.pub.prs[0].Title != "CB-20412: Keep a role per page" {
		t.Fatalf("PRs = %+v", r.pub.prs)
	}
	if body := r.pub.prs[0].Body; !strings.Contains(body, "**Yours to run** (ox never runs these):\n- ./mvnw clean install\n") {
		t.Errorf("the PR body lacks what's his:\n%s", body)
	}
	if f.Goal(g.ID).Ticket != "20412" {
		t.Errorf("ticket = %q", f.Goal(g.ID).Ticket)
	}
}

func TestOxsOwnPRsTakeCB0000AndAskNothing(t *testing.T) {
	p := &crew.Profile{Test: "go test ./...", PRTitle: "CB-0000: {title}"}
	r, _ := newProfileRig(t, []turn{{stream: stepsDone, edit: "README.md"}, {stream: checkPass}}, p)
	g := r.goal()
	r.answer(g.Card, "Start")
	r.until("the Merge card", func(f goals.File) bool {
		_, rn := f.Run(g.ID + "-1")
		return rn.State == goals.Review && rn.PR != ""
	})
	if len(r.pub.prs) != 1 || r.pub.prs[0].Title != "CB-0000: Keep a role per page" {
		t.Errorf("PRs = %+v", r.pub.prs)
	}
	for _, c := range r.cards() {
		if c.Kind == cards.Fact {
			t.Errorf("ox's own PR asked %q", c.Question)
		}
	}
}

func TestTickets(t *testing.T) {
	for in, want := range map[string]string{"CB-20412": "20412", "cb20412": "20412", "20412": "20412", "it's 7": "7", "CB-0000": "", "0": "", "none": ""} {
		if got := ticketOf(in); got != want {
			t.Errorf("ticketOf(%q) = %q, want %q", in, got, want)
		}
	}
	g := goals.Goal{Title: "Roles survive the sync", Runs: []goals.Run{{Brief: "Per CB-20411, keep a role per page."}}}
	if got := ticketIn(g); got != "20411" {
		t.Errorf("ticketIn = %q", got)
	}
	if got := ticketIn(goals.Goal{Title: "CB-0000: ox"}); got != "" {
		t.Errorf("CB-0000 counted as a ticket: %q", got)
	}
	long := goals.Goal{Title: strings.Repeat("word ", 30)}
	if q := ticketQuestion(long); len(strings.Fields(q)) > cards.QuestionWords {
		t.Errorf("a long title's question runs to %d words: %q", len(strings.Fields(q)), q)
	}
	if got := prTitle("CB-{ticket}: {title}", "1", "Fix it"); got != "CB-1: Fix it" {
		t.Errorf("prTitle = %q", got)
	}
}

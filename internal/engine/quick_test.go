package engine

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/goals"
	"github.com/ashvinbhat/ox/internal/levels"
	"github.com/ashvinbhat/ox/internal/tracks"
	"gopkg.in/yaml.v3"
)

// One track per level, each matched by a word.
const quickTracks = `tracks:
  - name: Reviews
    match: [review]
  - name: Bugs
    level: ahead
    match: [bug]
  - name: Delight
    level: after
    match: [delight]
`

const afterOx = "tracks:\n  - name: ox\n    level: after\n    match: [ox]\n"

func (r *rig) tracks(y string) {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(r.home, "tracks.yaml"), []byte(y), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

// quick is his one line, on the track ox picks.
func (r *rig) quick(line string) goals.Goal {
	r.t.Helper()
	g, err := r.eng.NewQuick(goals.QuickAsk{Line: line, Repo: r.repo})
	if err != nil {
		r.t.Fatalf("NewQuick: %v", err)
	}
	return g
}

func parseTracks(t *testing.T, y string) []tracks.Track {
	t.Helper()
	var f struct {
		Tracks []tracks.Track `yaml:"tracks"`
	}
	if err := yaml.Unmarshal([]byte(y), &f); err != nil {
		t.Fatal(err)
	}
	return f.Tracks
}

// ox picks a quick's track and never asks which: the one he picked or
// named; the tracks' words in the line or the repo's name; Drover's
// closest guess; the last goal on that repo; the first track.
func TestAQuicksTrackIsPickedNeverAsked(t *testing.T) {
	ts := parseTracks(t, quickTracks)
	prior := []goals.Goal{{Repo: "/r/frontend", Track: "bugs"}, {Repo: "/r/frontend", Track: "delight"}, {Repo: "/r/backend", Track: "reviews"}}
	for _, c := range []struct {
		name, named, closest, line, repo, want string
	}{
		{"he named it", "bugs", "", "Add delight to the toast", "/r/frontend", "bugs"},
		{"the line's words", "", "bugs", "Fix the review list's empty state", "/r/frontend", "reviews"},
		{"the repo's name", "", "bugs", "Add a toast", "/r/delight-site", "delight"},
		{"Drover's closest", "", "bugs", "Add a toast", "/r/frontend", "bugs"},
		{"the last goal on the repo", "", "nope", "Add a toast", "/r/frontend", "delight"},
		{"the first track", "", "", "Add a toast", "/r/ox", "reviews"},
	} {
		got, err := PickTrack(ts, prior, c.named, c.closest, c.line, c.repo)
		if err != nil || got != c.want {
			t.Errorf("%s: %q, %v; want %q", c.name, got, err, c.want)
		}
	}
	if _, err := PickTrack(ts, nil, "nope", "", "x", "/r/x"); err == nil {
		t.Error("a track he named that isn't there was taken")
	}
	if got, err := PickTrack(nil, nil, "", "bugs", "x", "/r/x"); got != "" || err != nil {
		t.Errorf("with no tracks: %q, %v", got, err)
	}
}

// The track's level starts a quick as it starts a goal's Start card: one
// Start card that asks, one counting down 15 minutes, one ox answers at
// once. None asks which track.
func TestAQuickStartsAsItsTracksLevelSays(t *testing.T) {
	r := newRig(t, []turn{{stream: stepsDone, edit: "README.md", sleep: 30}}, func(c *Config) { c.Now = func() time.Time { return ist7("10:00") } })
	r.tracks(quickTracks)
	asks := r.quick("Fix the review list's empty state")
	ahead := r.quick("Fix the bug where the brief loses its link")
	after := r.quick("Add delight to the merge toast")
	all := r.cards()
	if len(all) != 3 {
		t.Fatalf("cards = %d, want one Start card per quick: %+v", len(all), all)
	}
	for _, c := range all {
		if c.Kind != cards.Start || c.Topic != levels.TopicStartQuick || !strings.HasPrefix(c.Question, "Start the quick: ") {
			t.Errorf("card %s = %s %q (%s), want a quick's Start card", c.ID, c.Kind, c.Question, c.Topic)
		}
	}
	if c := r.card(asks.Card); asks.Track != "reviews" || c.State != cards.Open || !c.GoesAt.IsZero() || !asks.Approved.IsZero() {
		t.Errorf("on Asks you: track %q, card %s goes at %v", asks.Track, c.State, c.GoesAt)
	}
	if c := r.card(ahead.Card); ahead.Track != "bugs" || c.State != cards.Open || !c.GoesAt.Equal(ist7("10:15")) {
		t.Errorf("on Goes ahead: track %q, card %s goes at %v", ahead.Track, c.State, c.GoesAt)
	}
	if c := r.card(after.Card); after.Track != "delight" || !c.ByOx() || c.AnsweredIn != cards.InAfter || after.Approved.IsZero() {
		t.Errorf("on Tells you after: track %q, card %+v, approved %v", after.Track, c, after.Approved)
	}
	r.until("the after quick at work", r.state(after.ID+"-1", goals.Working))
	if r.calls() > 1 {
		t.Error("a quick ran before its track let it")
	}
}

// On a track that tells him after, his one line runs to its PR with no
// card before it: the Start card is ox's, answered as it's raised. A
// quick is its one run: merged, it's done, with no card to close it.
func TestAQuickOnATellsYouAfterTrackRunsToItsPR(t *testing.T) {
	r := newRig(t, []turn{{stream: stepsDone, edit: "README.md"}, {stream: checkPass}})
	r.tracks(afterOx)
	g := r.quick("Add Reverse to the ox strings package, with a test")
	if g.Track != "ox" || !g.Quick || g.Brief != "Add Reverse to the ox strings package, with a test" || len(g.Runs) != 1 {
		t.Fatalf("the quick = %+v", g)
	}
	f := r.until("the Merge card", func(f goals.File) bool {
		_, run := f.Run(g.ID + "-1")
		return run.State == goals.Review && run.Card != ""
	})
	run := r.run(f, g.ID+"-1")
	start, merge := r.card(g.Card), r.card(run.Card)
	if !start.ByOx() || !start.AnsweredAt.Equal(start.Created) {
		t.Errorf("the Start card waited on him: %+v", start)
	}
	if all := r.cards(); len(all) != 2 || merge.Kind != cards.Merge || merge.Question != "Merge the quick: "+g.Title+"?" {
		t.Errorf("cards = %+v, want ox's Start and the Merge card", all)
	}
	if b := r.recorded("stdin", 1); !strings.Contains(b, "This is a quick") || !strings.Contains(b, g.Brief) || !strings.Contains(b, `"status": "more"`) {
		t.Errorf("the builder's brief:\n%s", b)
	}
	if len(r.pub.prs) != 1 || !strings.HasPrefix(r.pub.prs[0].Body, "A quick: Ashvin's one line was the brief.") {
		t.Errorf("PRs = %+v", r.pub.prs)
	}

	r.pub.set("MERGED")
	r.eng.slowAt = time.Time{}
	f = r.until("the quick done", func(f goals.File) bool { return f.Goal(g.ID).State == goals.Done })
	if got := f.Goal(g.ID); got.CloseCard != "" || !strings.HasPrefix(r.tasks.done[41], "Quick merged") {
		t.Errorf("merged, the quick = %+v, its task %q", got, r.tasks.done[41])
	}
}

// When the builder says the ask needs a second run, the quick grows into
// a goal: the run ends with its work on its branch, and a Start card asks
// for a brief at every level, even on a track that tells him after. His
// Go starts the new run from the brief he wrote.
func TestAQuickGrowsWhenItsBuilderSaysItNeedsASecondRun(t *testing.T) {
	r := newRig(t, []turn{{stream: "build-more.jsonl", edit: "README.md"}, {stream: stepsDone, edit: "README.md", sleep: 30}})
	r.tracks(afterOx)
	g := r.quick("Keep each page's role through the ox sync")
	f := r.until("it grows", func(f goals.File) bool { g := f.Goal(g.ID); return g.Grew != nil && g.Card != "" })
	grown := f.Goal(g.ID)
	one, two := r.run(f, g.ID+"-1"), r.run(f, g.ID+"-2")
	if grown.Quick || !grown.Approved.IsZero() || !strings.Contains(grown.Grew.Why, "a second store") || grown.Grew.Run != 2 {
		t.Errorf("the grown goal = %+v", grown)
	}
	if one.State != goals.Ended || logged(one, "grew into a goal") != 1 || len(one.Checks) != 0 {
		t.Errorf("run 1 = %s, checks %d, log %+v", one.State, len(one.Checks), one.Log)
	}
	if two.State != goals.Queued || !two.Go.IsZero() || !strings.Contains(two.Brief, "on branch crew/") {
		t.Errorf("run 2 = %+v", two)
	}
	if !strings.Contains(grown.Brief, "Kept the role on the first page.") {
		t.Errorf("the brief doesn't say what run 1 found:\n%s", grown.Brief)
	}
	r.ticks(3)
	c := r.card(grown.Card)
	if c.Kind != cards.Start || c.Label != cards.BriefLabel || c.State != cards.Open || cards.AlwaysAsks(c) == "" {
		t.Fatalf("the grown goal's Start card = %+v", c)
	}
	if _, err := r.eng.ChangeBrief(g.ID, "Keep roles in both stores; the list reads the second."); err != nil {
		t.Fatalf("Change the brief: %v", err)
	}
	r.answer(c.ID, "Start")
	r.until("run 2 at work", r.state(g.ID+"-2", goals.Working))
	if b := r.recorded("stdin", 2); !strings.Contains(b, "Keep roles in both stores") || !strings.Contains(b, "run 2 of the goal") {
		t.Errorf("run 2's brief:\n%s", b)
	}
}

// When the fresh check fails twice, the quick grows into a goal instead
// of asking to fix it again: one fix turn, then a brief.
func TestAQuickGrowsWhenItsCheckFailsTwice(t *testing.T) {
	r := newRig(t, []turn{{stream: stepsDone, edit: "README.md"}, {stream: checkFail}, {stream: stepsDone, edit: "README.md"}, {stream: checkFail}})
	r.tracks(afterOx)
	g := r.quick("Keep each page's role through the ox sync")
	f := r.until("it grows", func(f goals.File) bool { return f.Goal(g.ID).Grew != nil })
	one := r.run(f, g.ID+"-1")
	if len(one.Checks) != 2 || one.Checks[1].Passed || one.Fixes != 1 || one.State != goals.Ended {
		t.Errorf("run 1 = %s, %d checks, %d fixes", one.State, len(one.Checks), one.Fixes)
	}
	if why := f.Goal(g.ID).Grew.Why; why != "the fresh check failed 2 times" {
		t.Errorf("why it grew = %q", why)
	}
	var kinds []string
	for _, c := range r.cards() {
		kinds = append(kinds, string(c.Kind)+":"+c.Label)
	}
	if !slices.Equal(kinds, []string{"Start:", "Start:" + cards.BriefLabel}) {
		t.Errorf("cards = %q, want ox's Start and the grown Start, no Fix it again", kinds)
	}
}

// Discard is his: once his click closed the PR, the run ends, its Merge
// card goes, and the quick ends with it. The engine can't close a PR.
func TestADiscardedQuickEnds(t *testing.T) {
	r := newRig(t, []turn{{stream: stepsDone, edit: "README.md"}, {stream: checkPass}})
	r.tracks(afterOx)
	g := r.quick("Add Reverse to the ox strings package, with a test")
	f := r.until("the Merge card", func(f goals.File) bool {
		_, run := f.Run(g.ID + "-1")
		return run.State == goals.Review && run.Card != ""
	})
	run := r.run(f, g.ID+"-1")
	if err := neverMerges([]string{"pr", "close", run.PR, "--delete-branch"}); !errors.Is(err, ErrNeverMerges) {
		t.Errorf("the engine's gh would close a PR: %v", err)
	}
	if err := r.eng.Discarded(g.ID + "-1"); err != nil {
		t.Fatal(err)
	}
	f, _ = goals.Load(r.home)
	if got := f.Goal(g.ID); got.State != goals.Stopped || got.Why != "you discarded it" || r.run(f, g.ID+"-1").State != goals.Ended {
		t.Errorf("discarded, the quick = %+v", got)
	}
	if c := r.card(run.Card); c.State != cards.Withdrawn || c.Why != "you discarded it" {
		t.Errorf("the Merge card is %s: %q", c.State, c.Why)
	}
	other := r.goal()
	if err := r.eng.Discarded(other.ID + "-1"); !errors.Is(err, ErrNotInReview) {
		t.Errorf("a run with no PR was discarded: %v", err)
	}
}

package drover

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
)

// fakeGH answers `gh pr view N --json comments` with the comments the test
// put there, and keeps what it was asked.
type fakeGH struct {
	mu       sync.Mutex
	comments []ghComment
	asked    []string
	fail     bool
}

func (g *fakeGH) run(_ context.Context, _ string, args ...string) ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.asked = append(g.asked, strings.Join(args, " "))
	if g.fail {
		return nil, fmt.Errorf("gh: no network")
	}
	return json.Marshal(map[string]any{"comments": g.comments})
}

// sent is a Send card he said Go to, and its act once Drover's call ran.
func sent(t *testing.T, home string, state ActState, at time.Time) (cards.Card, Act) {
	t.Helper()
	text := "Fixed in the next release."
	c, err := cards.Add(home, cards.Card{Kind: cards.Send, Question: "Comment on o/r#12, as you?", Text: text, Source: cards.SourceCLI}, at.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if c, err = cards.Answer(home, c.ID, "Send", c.Hash, cards.InToday, at.Add(-30*time.Second)); err != nil {
		t.Fatal(err)
	}
	in, _ := json.Marshal(map[string]string{"command": "gh pr comment 12 --repo o/r --body '" + text + "'"})
	a := Act{Kind: ActSend, Card: c.ID, State: state, Call: &ExactCall{Tool: "Bash", Input: in}}
	if state == ActUsed {
		a.Done = at
	}
	a, err = addAct(home, a, at)
	if err != nil {
		t.Fatal(err)
	}
	return c, a
}

func act(t *testing.T, home, id string) Act {
	t.Helper()
	acts, _ := LoadActs(home)
	for _, a := range acts {
		if a.ID == id {
			return a
		}
	}
	t.Fatalf("no act %s", id)
	return Act{}
}

// A send that landed is found where it went, and its card stays answered.
func TestASendThatLandedIsFound(t *testing.T) {
	home := t.TempDir()
	t0 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	c, a := sent(t, home, ActUsed, t0)
	gh := &fakeGH{comments: []ghComment{{Body: "Fixed in the next release.\n", CreatedAt: t0.Add(5 * time.Second)}}}
	s := SendCheck{Home: home, GH: gh.run}
	if s.Check(t0.Add(10 * time.Second)) {
		t.Fatal("a card came back before the first look")
	}
	if len(gh.asked) != 0 {
		t.Fatalf("looked before 30 seconds: %v", gh.asked)
	}
	if s.Check(t0.Add(30 * time.Second)) {
		t.Fatal("a send that landed brought its card back")
	}
	if got := act(t, home, a.ID); got.Landed.IsZero() {
		t.Fatalf("not marked landed: %+v", got)
	}
	if gh.asked[0] != "pr view 12 --json comments --repo o/r" {
		t.Errorf("asked gh %q", gh.asked[0])
	}
	s.Check(t0.Add(10 * time.Minute))
	if len(gh.asked) != 1 {
		t.Errorf("looked again after it landed: %v", gh.asked)
	}
	if got, _ := cards.Get(home, c.ID); got.State != cards.Answered {
		t.Errorf("card = %s", got.State)
	}
}

// A send that didn't land brings its card back after three looks, saying
// so, and arms its call for his next Go. An old comment with the same
// words doesn't count.
func TestASendThatDidntLandBringsTheCardBack(t *testing.T) {
	home := t.TempDir()
	t0 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	c, a := sent(t, home, ActUsed, t0)
	gh := &fakeGH{comments: []ghComment{{Body: "Fixed in the next release.", CreatedAt: t0.Add(-24 * time.Hour)}}}
	s := SendCheck{Home: home, GH: gh.run}
	for i, at := range []time.Duration{30 * time.Second, 2 * time.Minute} {
		if s.Check(t0.Add(at)) {
			t.Fatalf("the card came back after look %d", i+1)
		}
	}
	if !s.Check(t0.Add(5 * time.Minute)) {
		t.Fatal("the card didn't come back after the third look")
	}
	got, _ := cards.Get(home, c.ID)
	if got.State != cards.Open || !strings.Contains(got.TakenBack, "didn't find it: the send didn't land") || !strings.Contains(got.TakenBack, "o/r#12") {
		t.Fatalf("the card = %s %q", got.State, got.TakenBack)
	}
	if !got.Pinged.IsZero() {
		t.Error("it won't ping him again")
	}
	if ga := act(t, home, a.ID); ga.State != ActPending || ga.Checks != 0 {
		t.Errorf("the act = %+v, want pending for his next Go", ga)
	}
	if len(gh.asked) != 3 {
		t.Errorf("looked %d times", len(gh.asked))
	}
}

// Drover never making the call within the hour after his Go brings the
// card back too; gh failing is not a send that didn't land.
func TestASendNeverMadeComesBack(t *testing.T) {
	home := t.TempDir()
	t0 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	c, _ := sent(t, home, ActGo, t0)
	s := SendCheck{Home: home, GH: (&fakeGH{}).run}
	if s.Check(t0.Add(30 * time.Minute)) {
		t.Fatal("came back within the hour")
	}
	if !s.Check(t0.Add(61 * time.Minute)) {
		t.Fatal("didn't come back after the hour")
	}
	if got, _ := cards.Get(home, c.ID); got.State != cards.Open || !strings.Contains(got.TakenBack, "didn't make the call within the hour") {
		t.Errorf("the card = %s %q", got.State, got.TakenBack)
	}

	home2 := t.TempDir()
	c2, _ := sent(t, home2, ActUsed, t0)
	down := &fakeGH{fail: true}
	s2 := SendCheck{Home: home2, GH: down.run}
	for _, at := range []time.Duration{30 * time.Second, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute} {
		if s2.Check(t0.Add(at)) {
			t.Fatal("gh failing brought the card back")
		}
	}
	if got, _ := cards.Get(home2, c2.ID); got.State != cards.Answered {
		t.Errorf("card = %s", got.State)
	}
}

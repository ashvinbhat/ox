package web

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/asks"
	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/desktop"
)

// A thread that ended on words with no stop kind is a quiet row under the
// cards, out of the count: "ended on: …", Reply opens the thread, Not
// needed sets its question aside with an Undo. One whose words point at an
// open card links to that card instead of making a second one.
func TestAQuietRowRepliesOrSetsAside(t *testing.T) {
	base := Inputs{Tracks: []Track{{Label: "talks", Name: "Talks"}}, Threads: []Thread{
		{ID: "local_plain", Title: "Tech talk deck", Track: "talks", State: desktop.StateNeedsYou, Ask: "What do you want to work on?", LastActive: now.Add(-time.Hour)},
		{ID: "local_ptr", Title: "Code review", State: desktop.StateNeedsYou, Ask: "Reply go on card c1 on Today", LastActive: now.Add(-time.Hour)},
	}}
	s, home := storeServer(t, base)
	addCard(t, home, cards.Card{Kind: cards.Call, Question: "Merge the fix behind the flag?", Options: []string{"Yes", "No"}})
	td := BuildToday(s.Load(now), "", now)
	if td.Count != 1 || len(td.Quiet) != 2 || BuildSide(td, base.Tracks).Count != 1 {
		t.Fatalf("count %d, side %d, quiet %+v: want the card alone counted", td.Count, BuildSide(td, base.Tracks).Count, td.Quiet)
	}
	page := get(t, s.Handler(), "/").Body.String()
	plain := element(page, strings.Index(page, `<li class="qrow" id="quiet-local_plain"`), "li")
	for _, want := range []string{"ended on: What do you want to work on?", `href="/thread/local_plain">Reply</a>`, `data-post="/thread/local_plain/unneeded">Not needed</button>`, "Talks"} {
		if !strings.Contains(plain, want) {
			t.Errorf("the quiet row is missing %q:\n%s", want, plain)
		}
	}
	ptr := element(page, strings.Index(page, `<li class="qrow" id="quiet-local_ptr"`), "li")
	for _, want := range []string{"points at card c1: ended on: Reply go on card c1", `href="/#card-c1">Card c1</a>`} {
		if !strings.Contains(ptr, want) {
			t.Errorf("the pointer row is missing %q:\n%s", want, ptr)
		}
	}
	if !strings.Contains(page, "1 waiting on you") || !strings.Contains(page, `id="card-c1"`) {
		t.Error("Today's head doesn't count the card alone, or the card isn't there to link to")
	}

	rec := postJSON(t, s, "/thread/local_plain/unneeded", map[string]any{})
	var out struct{ Said, Undo string }
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code != http.StatusOK || out.Undo != "/thread/local_plain/needed" {
		t.Fatalf("Not needed = %d %s", rec.Code, rec.Body)
	}
	if dropped, _ := asks.LoadDropped(home); dropped["question:local_plain"].IsZero() {
		t.Errorf("Not needed didn't set the question aside: %v", dropped)
	}
	if rec := postJSON(t, s, out.Undo, map[string]any{}); rec.Code != http.StatusOK {
		t.Fatalf("Undo = %d %s", rec.Code, rec.Body)
	}
	if dropped, _ := asks.LoadDropped(home); !dropped["question:local_plain"].IsZero() {
		t.Errorf("Undo left the question aside: %v", dropped)
	}
	if rec := postJSON(t, s, "/thread/..%2fx/unneeded", map[string]any{}); rec.Code != http.StatusNotFound {
		t.Errorf("a thread that isn't one = %d", rec.Code)
	}
}

// A Do card is a step only he can do: its first button opens the place, a
// page in a new tab or a Mac app on his click, then Done and Not needed.
func TestADoCardOpensThePlace(t *testing.T) {
	s, home := storeServer(t, Inputs{})
	var opened []string
	s.OpenApp = func(name string) error { opened = append(opened, name); return nil }
	app := addCard(t, home, cards.Card{Kind: cards.Do, Question: "Sign in to AWS in Terminal: aws sso login?", App: "Terminal", Options: cards.Defaults(cards.Do)})
	page := addCard(t, home, cards.Card{Kind: cards.Do, Question: "Turn on the flag in the console?", Link: "https://console.aws.amazon.com/", Options: cards.Defaults(cards.Do)})
	body := get(t, s.Handler(), "/").Body.String()
	for _, want := range []string{
		`<button type="button" class="btn primary sm" data-card-do="open">Open Terminal</button><button type="button" class="btn sm soft" data-answer="Done">Done</button><button type="button" class="btn sm soft" data-answer="Not needed">Not needed</button>`,
		`<a class="btn primary sm" href="https://console.aws.amazon.com/" target="_blank" rel="noopener noreferrer">Open ↗`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Today is missing %q", want)
		}
	}
	if rec := postJSON(t, s, "/cards/"+app.ID+"/open", map[string]any{}); rec.Code != http.StatusOK || !slices.Equal(opened, []string{"Terminal"}) {
		t.Fatalf("open = %d %s, opened %v", rec.Code, rec.Body, opened)
	}
	if rec := postJSON(t, s, "/cards/"+page.ID+"/open", map[string]any{}); rec.Code != http.StatusBadRequest || len(opened) != 1 {
		t.Errorf("open on a card with no app = %d, opened %v", rec.Code, opened)
	}
	if rec := postJSON(t, s, "/cards/"+app.ID+"/answer", map[string]string{"answer": cards.DoDone, "where": "today"}); rec.Code != http.StatusOK {
		t.Fatalf("Done = %d %s", rec.Code, rec.Body)
	}
	if got, _ := cards.Get(home, app.ID); got.State != cards.Answered || got.Answer != cards.DoDone {
		t.Errorf("Done left the card %s %q", got.State, got.Answer)
	}
	if rec := postJSON(t, s, "/cards/"+app.ID+"/open", map[string]any{}); rec.Code != http.StatusBadRequest || len(opened) != 1 {
		t.Errorf("open on an answered card = %d, opened %v", rec.Code, opened)
	}
}

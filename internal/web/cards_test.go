package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/drover"
	"github.com/ashvinbhat/ox/internal/goals"
	"github.com/ashvinbhat/ox/internal/tracks"
)

// fromStore is a Load that reads the cards from a real store in home, on
// top of base: what the buttons change is what the page shows next.
func fromStore(home string, base Inputs) func(time.Time) Inputs {
	return func(time.Time) Inputs {
		in := base
		in.Cards, _ = cards.Load(home)
		if f, err := goals.Load(home); err == nil && len(f.Goals) > 0 {
			in.Goals, in.Off = f.Goals, f.Off
		}
		return in
	}
}

// storeServer is Today over a card store in a temp ox home.
func storeServer(t *testing.T, base Inputs) (*Server, string) {
	t.Helper()
	home := t.TempDir()
	s, _ := newServer(base)
	s.OxHome = home
	s.Load = fromStore(home, base)
	return s, home
}

func addCard(t *testing.T, home string, c cards.Card) cards.Card {
	t.Helper()
	if c.Source == "" {
		c.Source = cards.SourceCLI
	}
	out, err := cards.Add(home, c, now)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// postJSON sends a change to h the way the page does: same origin, with
// its token.
func postJSON(t *testing.T, s *Server, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	b, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7400"+path, strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://127.0.0.1:7400")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set(TokenHeader, s.csrf())
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func mustCard(t *testing.T, home, id string) cards.Card {
	t.Helper()
	c, err := cards.Get(home, id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// A card answered on Today can't be answered again from the dock: the
// first answer wins, and the second says where it was given.
func TestFirstAnswerWinsAcrossTodayAndTheDock(t *testing.T) {
	s, home := storeServer(t, Inputs{})
	c := addCard(t, home, cards.Card{Kind: cards.Call, Question: "Each page or the highest?", Options: []string{"Each page", "Highest"}})
	page := get(t, s.Handler(), "/").Body.String()
	if !strings.Contains(page, `data-answer="Each page">Each page</button>`) {
		t.Fatalf("Today doesn't offer the card's answers:\n%s", page)
	}
	rec := postJSON(t, s, "/cards/"+c.ID+"/answer", map[string]string{"answer": "Each page", "where": "today"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"said":"Answered: Each page."`) {
		t.Fatalf("answer from Today = %d %s", rec.Code, rec.Body)
	}
	rec = postJSON(t, s, "/cards/"+c.ID+"/answer", map[string]string{"answer": "Highest", "where": "drover"})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "Already answered on Today: Each page.") {
		t.Errorf("a second answer from the dock = %d %q, want 409 saying where the first was given", rec.Code, rec.Body)
	}
	if got := mustCard(t, home, c.ID); got.Answer != "Each page" || got.AnsweredIn != cards.InToday {
		t.Errorf("the card = %+v, want the first answer kept", got)
	}
	if page := get(t, s.Handler(), "/").Body.String(); strings.Contains(page, "Each page or the highest?") {
		t.Error("an answered card is still on Today")
	}
	if arch := get(t, s.Handler(), "/archive").Body.String(); !strings.Contains(arch, "You answered “Each page” on Today") {
		t.Error("the archive doesn't say what he answered and where")
	}
}

// Go on a Send covers the exact text he read: an answer carrying another
// text's hash is refused, and an edit after Go takes the Go back.
func TestGoCoversTheExactText(t *testing.T) {
	s, home := storeServer(t, Inputs{})
	c := addCard(t, home, cards.Card{Kind: cards.Send, Question: "Post this in #on-call?", Text: sendText, Options: []string{"Send"}})
	read := cards.HashOf(sendText)
	if page := get(t, s.Handler(), "/").Body.String(); !strings.Contains(page, `data-hash="`+read+`"`) {
		t.Fatal("the Send card doesn't carry the hash of the text it shows")
	}
	rec := postJSON(t, s, "/cards/"+c.ID+"/answer", map[string]string{"answer": "Send", "hash": cards.HashOf("another text")})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "The text changed since you read it") {
		t.Fatalf("Go on another text = %d %q, want 409", rec.Code, rec.Body)
	}
	if rec := postJSON(t, s, "/cards/"+c.ID+"/answer", map[string]string{"answer": "Send", "hash": read}); rec.Code != http.StatusOK {
		t.Fatalf("Go on the text he read = %d %s", rec.Code, rec.Body)
	}
	edited := sendText + " Ping me with questions."
	if rec := postJSON(t, s, "/cards/"+c.ID+"/edit", map[string]string{"text": edited}); rec.Code != http.StatusOK {
		t.Fatalf("edit after Go = %d %s", rec.Code, rec.Body)
	}
	got := mustCard(t, home, c.ID)
	if got.State != cards.Open || got.Hash != cards.HashOf(edited) || got.TakenBack == "" {
		t.Fatalf("after the edit the card = %+v, want it open again with the Go taken back", got)
	}
	page := get(t, s.Handler(), "/").Body.String()
	if !strings.Contains(page, `<p class="taken">`) || !strings.Contains(page, edited) {
		t.Error("Today doesn't show the new text and that the Go was taken back")
	}
	if rec := postJSON(t, s, "/cards/"+c.ID+"/answer", map[string]string{"answer": "Send", "hash": read}); rec.Code != http.StatusConflict {
		t.Errorf("Go on the old text after the edit = %d, want 409", rec.Code)
	}
	if rec := postJSON(t, s, "/cards/"+c.ID+"/answer", map[string]string{"answer": "Send", "hash": cards.HashOf(edited)}); rec.Code != http.StatusOK {
		t.Errorf("Go on the new text = %d %s", rec.Code, rec.Body)
	}
}

// A Merge card opens the PR on GitHub and never answers: ox never merges.
func TestAMergeCardNeverMerges(t *testing.T) {
	s, home := storeServer(t, Inputs{})
	addCard(t, home, cards.Card{Kind: cards.Call, Question: "Something first?", Options: []string{"Yes"}})
	m := addCard(t, home, cards.Card{Kind: cards.Merge, Question: "Merge dars#843?", Link: "https://github.com/CBX1/dars/pull/843", Goal: "pr:dars#843"})
	page := get(t, s.Handler(), "/").Body.String()
	row := element(page, strings.Index(page, `<li class="crow nav" id="card-`+m.ID+`"`), "li")
	if row == "" {
		t.Fatalf("the Merge card isn't a row:\n%s", page)
	}
	if strings.Contains(row, "data-answer") {
		t.Errorf("the Merge row has a button that answers:\n%s", row)
	}
	if !strings.Contains(row, `<a class="btn soft sm main" href="https://github.com/CBX1/dars/pull/843" target="_blank" rel="noopener noreferrer">Open on GitHub`) ||
		!strings.Contains(row, `data-card-do="snooze">Not yet</button>`) {
		t.Errorf("the Merge row doesn't open GitHub with Not yet beside it:\n%s", row)
	}
	rec := postJSON(t, s, "/cards/"+m.ID+"/answer", map[string]string{"answer": "Merge"})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "ox never merges") {
		t.Errorf("answering a Merge = %d %q, want 400", rec.Code, rec.Body)
	}
	if got := mustCard(t, home, m.ID); got.State != cards.Open {
		t.Errorf("the Merge card is %s, want open", got.State)
	}
}

// Not now snoozes a card off Today and Undo brings it back; "Didn't need
// to ask me" keeps it and says so.
func TestSnoozeAndDidntNeedToAsk(t *testing.T) {
	s, home := storeServer(t, Inputs{})
	c := addCard(t, home, cards.Card{Kind: cards.Delete, Question: "Delete 14 worktrees?", Options: []string{"Delete"}})
	if rec := postJSON(t, s, "/cards/"+c.ID+"/snooze", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Snoozed for a day.") {
		t.Fatalf("snooze = %d %s", rec.Code, rec.Body)
	}
	if page := get(t, s.Handler(), "/").Body.String(); strings.Contains(page, "Delete 14 worktrees?") {
		t.Error("a snoozed card is still on Today")
	}
	if rec := postJSON(t, s, "/cards/"+c.ID+"/unsnooze", nil); rec.Code != http.StatusOK {
		t.Fatalf("undo the snooze = %d %s", rec.Code, rec.Body)
	}
	if page := get(t, s.Handler(), "/").Body.String(); !strings.Contains(page, "Delete 14 worktrees?") {
		t.Error("Undo didn't bring the card back")
	}
	if rec := postJSON(t, s, "/cards/"+c.ID+"/unneeded", map[string]bool{"on": true}); rec.Code != http.StatusOK {
		t.Fatalf("didn't need to ask = %d %s", rec.Code, rec.Body)
	}
	page := get(t, s.Handler(), "/").Body.String()
	if !strings.Contains(page, "Delete 14 worktrees?") || !strings.Contains(page, "You said ox didn't need to ask you this.") || !strings.Contains(page, `data-card-do="needed">I did need to be asked</button>`) {
		t.Error("a card he didn't need to be asked leaves Today or doesn't say so")
	}
	if got := mustCard(t, home, c.ID); got.Unneeded.IsZero() || got.State != cards.Open {
		t.Errorf("the card = %+v", got)
	}
}

// Every card change needs the page's token from the page's own origin.
func TestCardChangesNeedThePage(t *testing.T) {
	s, home := storeServer(t, Inputs{})
	c := addCard(t, home, cards.Card{Kind: cards.Call, Question: "Ship it?", Options: []string{"Yes"}})
	for _, h := range []map[string]string{
		{"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site", TokenHeader: s.csrf()},
		{"Origin": "http://127.0.0.1:7400", "Sec-Fetch-Site": "same-origin"},
	} {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7400/cards/"+c.ID+"/answer", strings.NewReader(`{"answer":"Yes"}`))
		req.Header.Set("Content-Type", "application/json")
		for k, v := range h {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("POST with %v = %d, want 403", h, rec.Code)
		}
	}
	if got := mustCard(t, home, c.ID); got.State != cards.Open {
		t.Fatalf("a refused request answered the card: %+v", got)
	}
	for path, want := range map[string]int{"/cards/" + c.ID + "/merge": 404, "/cards/c999/answer": 404, "/cards/..%2fx/answer": 404} {
		if rec := postJSON(t, s, path, map[string]string{"answer": "Yes"}); rec.Code != want {
			t.Errorf("POST %s = %d, want %d", path, rec.Code, want)
		}
	}
}

// An answer goes to the Drover chat that raised the card, as his message.
func TestAnAnswerGoesToTheDroverChatThatAsked(t *testing.T) {
	home := t.TempDir()
	c := newChatServer(t, Inputs{}, func(s *Server) { s.OxHome = home; s.Load = fromStore(home, Inputs{}) })
	id := c.start("hello")
	c.waitState(id, drover.StateYours)
	card := addCard(t, home, cards.Card{Kind: cards.Call, Question: "Each page or the highest?", Options: []string{"Each page", "Highest"}, Source: cards.SourceDrover + id})
	res := c.post("/cards/"+card.ID+"/answer", map[string]string{"answer": "Highest", "where": "today"})
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.Contains(string(b), "It went to the Drover chat that asked.") {
		t.Fatalf("answer = %d %s", res.StatusCode, b)
	}
	c.waitState(id, drover.StateYours)
	// The chat shows his answer; Drover reads it with the card.
	if ev := lastYouEvent(t, c, id); ev.Text != "Highest" || !strings.HasPrefix(ev.Context, "Call: Highest") || !strings.Contains(ev.Context, "card "+card.ID+" on Today") {
		t.Errorf("the chat heard %q with %q, want his answer and the card", ev.Text, ev.Context)
	}
	if got := mustCard(t, home, card.ID); got.Delivered.IsZero() {
		t.Error("the card isn't marked sent")
	}
}

// His answer to a track chat's card says it went to that chat.
func TestAnAnswerNamesTheTrackChatThatAsked(t *testing.T) {
	c := cards.Card{Kind: cards.Call, Source: cards.SourceDrover + "chat-a", Track: "onboarding", Where: "the Onboarding chat"}
	if got := sentTo(c); got != "It went to the Onboarding chat." {
		t.Errorf("a track chat's card: %q", got)
	}
	c.Track = ""
	if got := sentTo(c); got != "It went to the Drover chat that asked." {
		t.Errorf("Drover's card: %q", got)
	}
}

func lastYou(t *testing.T, c *chatServer, id string) string {
	t.Helper()
	return lastYouEvent(t, c, id).Text
}

func lastYouEvent(t *testing.T, c *chatServer, id string) drover.Event {
	t.Helper()
	evs, _ := c.m.Store().Events(id)
	var heard drover.Event
	for _, ev := range evs {
		if ev.Kind == drover.KindYou {
			heard = ev
		}
	}
	return heard
}

// An answer to a chat that's still working waits and goes on a later round.
func TestABusyAskerGetsTheAnswerLater(t *testing.T) {
	home := t.TempDir()
	c := newChatServer(t, Inputs{}, func(s *Server) { s.OxHome = home; s.Load = fromStore(home, Inputs{}) })
	id := c.start("slow")
	c.waitState(id, drover.StateWorking)
	card := addCard(t, home, cards.Card{Kind: cards.Fact, Question: "Which account?", Source: cards.SourceDrover + id})
	res := c.post("/cards/"+card.ID+"/answer", map[string]string{"answer": "The work one"})
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || strings.Contains(string(b), "It went") {
		t.Fatalf("answer to a busy chat = %d %s, want it held", res.StatusCode, b)
	}
	if got := mustCard(t, home, card.ID); !got.Delivered.IsZero() {
		t.Fatal("an answer to a busy chat is marked sent")
	}
	if res := c.post("/chats/"+id+"/stop", nil); res.StatusCode != http.StatusNoContent {
		t.Fatalf("stop = %d", res.StatusCode)
	}
	c.waitState(id, drover.StateYours)
	c.s.DeliverPending(time.Now())
	c.waitState(id, drover.StateYours)
	if got := mustCard(t, home, card.ID); got.Delivered.IsZero() {
		t.Error("the held answer never went")
	}
	if ev := lastYouEvent(t, c, id); ev.Text != "The work one" || !strings.HasPrefix(ev.Context, "Fact: The work one") {
		t.Errorf("the chat heard %q with %q", ev.Text, ev.Context)
	}
}

// An answer to a thread's card continues the thread, as a reply on its
// page does: a fork whose first message is his answer.
func TestAnAnswerGoesBackToTheThread(t *testing.T) {
	d := newDesktopRig(t)
	c := d.server()
	page := get(t, c.s.Handler(), "/thread/local_t1").Body.String()
	pin := element(page, strings.Index(page, `<section class="pin"`), "section")
	if !strings.Contains(pin, `<b class="pin-text">Ship the --since flag now?</b>`) || !strings.Contains(pin, `data-answer="Ship it">Ship it</button>`) {
		t.Fatalf("the thread's card isn't pinned with its answers:\n%s", pin)
	}
	res := c.post("/cards/c1/answer", map[string]string{"answer": "Ship it", "where": "today"})
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.Contains(string(b), "It went to the thread.") {
		t.Fatalf("answer = %d %s", res.StatusCode, b)
	}
	meta, ok := c.m.Store().ForThread("local_t1")
	if !ok || meta.Fork != parentSession {
		t.Fatalf("no fork of the thread: %+v", meta)
	}
	c.waitState(meta.ID, drover.StateYours)
	if heard := lastYou(t, c, meta.ID); !strings.HasPrefix(heard, "Call: Ship it") {
		t.Errorf("the thread heard %q", heard)
	}
}

// + New track appends to tracks.yaml, keeping what's there.
func TestNewTrackKeepsTheFile(t *testing.T) {
	s, home := storeServer(t, Inputs{})
	body := "# Order = priority.\ntracks:\n  - name: On-call\n    short: oncall\n    match: [oncall] # tags\n"
	if err := os.WriteFile(filepath.Join(home, "tracks.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := postJSON(t, s, "/tracks", map[string]string{"name": "Delight", "terms": "delight, champion", "goal": "Every week has a post."})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"url":"/?track=delight"`) {
		t.Fatalf("POST /tracks = %d %s", rec.Code, rec.Body)
	}
	b, _ := os.ReadFile(filepath.Join(home, "tracks.yaml"))
	if !strings.HasPrefix(string(b), body) {
		t.Errorf("the file's old text changed:\n%s", b)
	}
	ts, _ := tracks.Load(home)
	if len(ts) != 2 || ts[1].Name != "Delight" || strings.Join(ts[1].Match, ",") != "delight,champion" || ts[1].Goal != "Every week has a post." {
		t.Errorf("tracks = %+v", ts)
	}
	if rec := postJSON(t, s, "/tracks", map[string]string{"name": "  "}); rec.Code != http.StatusBadRequest || rec.Body.Len() == 0 {
		t.Errorf("a track with no name = %d %q, want 400 saying why", rec.Code, rec.Body)
	}
}

// The Start box and the dock go through one route: on a track's page to
// that track's chat, on Today to Drover, with the track he picked for
// Drover to hand it to. Without Drover there's no box.
func TestTheStartBoxHandsNewWorkToDrover(t *testing.T) {
	c := newChatServer(t, fixture())
	box := func(path string) string {
		page := get(t, c.s.Handler(), path).Body.String()
		i := strings.Index(page, `<form class="start"`)
		if i < 0 || i > strings.Index(page, `id="move-h"`) {
			t.Fatalf("%s: no Start box above YOUR MOVE", path)
		}
		return element(page, i, "form")
	}
	if b := box("/?track=onboarding"); !strings.Contains(b, `data-track="onboarding"`) || !strings.Contains(b, `placeholder="Start something in Onboarding…"`) || strings.Contains(b, "<select") {
		t.Errorf("the Onboarding view's box:\n%s", b)
	}
	if b := box("/"); !strings.Contains(b, `placeholder="Start something…"`) || !strings.Contains(b, `<option value="">No track</option><option value="onboarding">Onboarding</option>`) {
		t.Errorf("Today's box has no track to pick:\n%s", b)
	}
	if page := newServerHandler(fixture()); strings.Contains(get(t, page, "/").Body.String(), `id="start"`) {
		t.Error("a Start box with no Drover to hand it to")
	}

	said := func(body map[string]any) (drover.Meta, drover.Event, string) {
		t.Helper()
		res := c.post("/drover/say", body)
		var out struct{ Chat, To string }
		_ = json.NewDecoder(res.Body).Decode(&out)
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("POST /drover/say %v = %d", body, res.StatusCode)
		}
		var you drover.Event
		for deadline := time.Now().Add(10 * time.Second); you.Kind == ""; {
			evs, _ := c.m.Store().Events(out.Chat)
			for _, ev := range evs {
				if ev.Kind == drover.KindYou {
					you = ev
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("no message in %s", out.Chat)
			}
			time.Sleep(10 * time.Millisecond)
		}
		c.waitState(out.Chat, drover.StateYours)
		meta, _ := c.m.Store().Get(out.Chat)
		return meta, you, out.To
	}
	meta, you, to := said(map[string]any{"text": "hello", "track": "onboarding", "start": true})
	if meta.Main || meta.OnTrack() != "onboarding" || to != "the Onboarding chat" || !strings.Contains(you.Context, "Start box on this track's page") || !strings.Contains(you.Context, "is a quick") || !strings.Contains(you.Context, "as this track's level says") {
		t.Errorf("from the Onboarding box: %s on %q, to %q, context %q", meta.ID, meta.OnTrack(), to, you.Context)
	}
	ob := meta.ID
	meta, you, _ = said(map[string]any{"text": "hello", "track": "onboarding"})
	if meta.ID != ob || you.Context != "" {
		t.Errorf("the dock on Onboarding reached %s, context %q", meta.ID, you.Context)
	}
	meta, you, to = said(map[string]any{"text": "hello", "pick": "oncall", "start": true})
	if !meta.Main || to != "Drover" || !strings.Contains(you.Context, "picked the On-call track (short name oncall)") || !strings.Contains(you.Context, "hand_to_track") {
		t.Errorf("from Today's box with On-call picked: main %v, to %q, context %q", meta.Main, to, you.Context)
	}
	meta, you, _ = said(map[string]any{"text": "hello", "start": true})
	if !meta.Main || !strings.Contains(you.Context, "on no track") || !strings.Contains(you.Context, "ox picks the track, so never ask him which") || strings.Contains(you.Context, "Fact card") {
		t.Errorf("from Today's box: main %v, context %q", meta.Main, you.Context)
	}
	meta, you, _ = said(map[string]any{"text": "hello"})
	if !meta.Main || you.Context != "" || meta.OnTrack() != "" {
		t.Errorf("from the dock on Today: main %v, context %q", meta.Main, you.Context)
	}
	if _, ok := c.m.Store().ForTrack("oncall"); ok {
		t.Error("Drover's words reached the On-call chat before Drover handed them over")
	}
	for _, body := range []map[string]any{{"text": "hello", "track": "nope", "start": true}, {"text": "hello", "pick": "nope", "start": true}} {
		if res := c.post("/drover/say", body); res.StatusCode != http.StatusBadRequest {
			t.Errorf("a track that isn't one %v = %d, want 400", body, res.StatusCode)
		}
	}
}

// The dock talks to the one Drover chat and lists no cards: Today has
// them once. Ask Drover sends the card along.
func TestTheDockTalksToTheOneDroverChat(t *testing.T) {
	home := t.TempDir()
	c := newChatServer(t, Inputs{}, func(s *Server) { s.OxHome = home; s.Load = fromStore(home, Inputs{}) })
	card := addCard(t, home, cards.Card{Kind: cards.Call, Question: "Each page or the highest?", Options: []string{"Each page", "Highest"}})
	c.s.Tick()
	page := get(t, c.s.Handler(), "/").Body.String()
	dock := element(page, strings.Index(page, `<aside class="card dock"`), "aside")
	for _, want := range []string{"across every track", `id="dock-box"`} {
		if !strings.Contains(dock, want) {
			t.Errorf("the dock is missing %q:\n%s", want, dock)
		}
	}
	if strings.Contains(dock, "Each page or the highest?") || !strings.Contains(page, `data-card="`+card.ID+`"`) {
		t.Errorf("the card is in the dock, or not on Today:\n%s", dock)
	}
	res := c.post("/drover/say", map[string]string{"text": "which would you pick?", "card": card.ID})
	var out struct{ Chat string }
	_ = json.NewDecoder(res.Body).Decode(&out)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || out.Chat == "" {
		t.Fatalf("POST /drover/say = %d", res.StatusCode)
	}
	c.waitState(out.Chat, drover.StateYours)
	meta, _ := c.m.Store().Get(out.Chat)
	if !meta.Main {
		t.Errorf("the dock's chat isn't the main one: %+v", meta)
	}
	evs, _ := c.m.Store().Events(out.Chat)
	if len(evs) == 0 || evs[0].Kind != drover.KindYou || !strings.Contains(evs[0].Context, "Card: "+card.ID) {
		t.Errorf("the card didn't go along with his message: %+v", evs)
	}
	res = c.post("/drover/say", map[string]string{"text": "and again"})
	_ = json.NewDecoder(res.Body).Decode(&out)
	res.Body.Close()
	if again, _ := c.m.Store().Get(out.Chat); again.ID != meta.ID {
		t.Errorf("a second message started another chat")
	}
	c.waitState(meta.ID, drover.StateYours)
	if res := c.post("/drover/say", map[string]string{"text": "x", "card": "c999"}); res.StatusCode != http.StatusNotFound {
		t.Errorf("Ask Drover about a missing card = %d, want 404", res.StatusCode)
	}
}

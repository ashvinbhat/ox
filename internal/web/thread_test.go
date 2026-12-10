package web

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/desktop"
	"github.com/ashvinbhat/ox/internal/drover"
)

const (
	parentSession = "11111111-2222-4333-8444-555555555555"
	subSession    = "66666666-7777-4888-9999-aaaaaaaaaaaa"
)

// desktopRig is the desktop app's thread files and Claude's transcripts,
// in temp folders: a discussion thread (local_t1) waiting on a Call, and
// the sub-thread that reported to it (local_sub1).
type desktopRig struct {
	t        *testing.T
	src      *ThreadSource
	cwd      string
	parent   string // local_t1's transcript
	threadAt string // local_t1's thread file
	home     string // the ox home with the card store
}

func newDesktopRig(t *testing.T) *desktopRig {
	t.Helper()
	r := &desktopRig{t: t, src: &ThreadSource{Dir: t.TempDir(), Projects: t.TempDir()}, cwd: t.TempDir()}
	proj := filepath.Join(r.src.Projects, "-Users-me-ox")
	_ = os.MkdirAll(proj, 0o700)
	for from, to := range map[string]string{"thread-discussion.jsonl": parentSession, "thread-sub.jsonl": subSession} {
		b, err := os.ReadFile(filepath.Join("..", "drover", "testdata", from))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(proj, to+".jsonl"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r.parent = filepath.Join(proj, parentSession+".jsonl")
	r.threadAt = filepath.Join(r.src.Dir, "acct", "org", "local_t1.json")
	r.setThread(false)
	r.write(filepath.Join(r.src.Dir, "acct", "org", "local_sub1.json"), map[string]any{
		"sessionId": "local_sub1", "cliSessionId": subSession, "title": "Journal docs", "cwd": r.cwd,
		"createdAt": ms(time.Now().Add(-5 * time.Hour)), "lastActivityAt": ms(time.Now().Add(-4 * time.Hour)),
		"postTurnSummary": map[string]string{"status_category": "completed"}, "spawnedFrom": map[string]string{"sessionId": "local_t1"},
	})
	return r
}

// setThread writes local_t1's thread file: waiting on his Call, or in the
// middle of a turn.
func (r *desktopRig) setThread(working bool) {
	th := map[string]any{
		"sessionId": "local_t1", "cliSessionId": parentSession, "title": "Journal since flag", "cwd": r.cwd,
		"model": "claude-opus-5-5", "permissionMode": "bypassPermissions",
		"createdAt": ms(time.Now().Add(-6 * time.Hour)), "lastActivityAt": ms(time.Now().Add(-time.Hour)),
		"postTurnSummary": map[string]string{"status_category": "completed", "needs_action": "Call: ship the --since flag now?"},
	}
	if working {
		delete(th, "postTurnSummary")
		th["lastActivityAt"] = ms(time.Now())
	}
	r.write(r.threadAt, th)
}

func (r *desktopRig) write(path string, v any) {
	r.t.Helper()
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	b, _ := json.Marshal(v)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		r.t.Fatal(err)
	}
}

func ms(t time.Time) float64 { return float64(t.UnixMilli()) }

// inputs is Today with local_t1 waiting on him.
func (r *desktopRig) inputs() Inputs {
	return Inputs{Threads: []Thread{{ID: "local_t1", Title: "Journal since flag", State: desktop.StateNeedsYou, LastActive: time.Now().Add(-time.Hour)}}}
}

// server serves the rig with a card store holding local_t1's Call, c1.
func (r *desktopRig) server() *chatServer {
	return r.serverWith(r.inputs())
}

func (r *desktopRig) serverWith(in Inputs, more ...func(*Server)) *chatServer {
	r.t.Helper()
	if r.home == "" {
		r.home = r.t.TempDir()
		if _, err := cards.Add(r.home, cards.Card{Kind: cards.Call, Question: "Ship the --since flag now?", Options: []string{"Ship it", "Not yet"},
			Source: cards.SourceThread + "local_t1", Thread: "local_t1", Goal: "thread:local_t1", Where: "Journal since flag"}, time.Now().Add(-time.Hour)); err != nil {
			r.t.Fatal(err)
		}
	}
	return newChatServer(r.t, in, append([]func(*Server){func(s *Server) { s.Desktop = r.src; s.OxHome = r.home; s.Load = fromStore(r.home, in) }}, more...)...)
}

func sum(t *testing.T, path string) [32]byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(b)
}

var tags = regexp.MustCompile(`(?s)<script.*?</script>|<style.*?</style>|<[^>]*>`)

// visible is a page's text as he reads it: no tags, no attributes.
func visible(page string) string { return tags.ReplaceAllString(page, " ") }

// A thread opens in ox as a chat: each turn his message and the reply's
// last words, the work folded into one line, and nothing of the harness.
func TestThreadPageShowsEachTurnUncluttered(t *testing.T) {
	d := newDesktopRig(t)
	c := d.server()
	page := get(t, c.s.Handler(), "/thread/local_t1").Body.String()
	for _, want := range []string{
		`<p class="bubble">Add a --since flag to ox journal</p>`,
		`<span class="tools-sum">Worked 4 min · ran 2 commands · edited 1 file</span>`,
		`<b>Done.</b> <code>ox journal --since 3d</code> now works.`,
		`<p class="bubble">what about this screen?</p><span class="you-about">An image attached</span>`,
		`A message from ox - drover`,
		`You stopped this turn.`,
		`<a href="/thread/local_sub1">Journal docs</a>`,
		`data-thread="local_t1"`,
		`<span class="chip grey">chat</span>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page is missing %q", want)
		}
	}
	for _, noise := range []string{"system-reminder", "TOOL-RESULT", "PLAN-ITEM", "WRAP-UP", "SKILL-CONTENT", "TASK-NOTIFICATION", "COMPACT-SUMMARY", "SIDECHAIN", "HOOK-BRIEF", "API-BLOB"} {
		if strings.Contains(page, noise) {
			t.Errorf("%q reached the page", noise)
		}
	}
	if regexp.MustCompile(`(?i)\bthreads?\b`).MatchString(visible(page)) {
		t.Errorf("the page says thread:\n%s", visible(page))
	}
	if strings.Contains(page, "claude://") {
		t.Error("the page links into the desktop app")
	}
}

// A sub-thread's report shows whole: the parent only got its first 400
// characters, so the rest comes from the sub-thread's own last words.
func TestThreadPageShowsTheWholeReport(t *testing.T) {
	d := newDesktopRig(t)
	c := d.server()
	page := get(t, c.s.Handler(), "/thread/local_t1").Body.String()
	for _, want := range []string{`<span class="chip sky">Report</span><b>Journal docs</b><a class="btn soft sm" href="/thread/local_sub1">Open</a>`, "The docs now cover --since, with two worked examples."} {
		if !strings.Contains(page, want) {
			t.Errorf("the report is missing %q", want)
		}
	}
	sub := get(t, c.s.Handler(), "/thread/local_sub1").Body.String()
	if !strings.Contains(sub, "The brief it started with") {
		t.Error("a sub-thread's brief isn't folded as its brief")
	}
}

// The card a thread waits on is pinned on top, as Today shows it; its
// buttons answer it there.
func TestThreadPinsTheCardWaitingOnHim(t *testing.T) {
	d := newDesktopRig(t)
	c := d.server()
	page := get(t, c.s.Handler(), "/thread/local_t1").Body.String()
	pin := element(page, strings.Index(page, `<section class="pin"`), "section")
	for _, want := range []string{`data-id="c1"`, `<span class="chip peach">Call</span><b class="pin-text">Ship the --since flag now?</b>`,
		`<div class="cfull" data-card="c1"`, `data-answer="Ship it">Ship it</button>`, `data-answer="Not yet">Not yet</button>`} {
		if !strings.Contains(pin, want) {
			t.Errorf("the pin is missing %q:\n%s", want, pin)
		}
	}
	if sub := get(t, c.s.Handler(), "/thread/local_sub1").Body.String(); strings.Contains(sub, `class="pin"`) {
		t.Error("a thread with no card has a pin")
	}
}

// Long threads show their last turns, with the rest a click away.
func TestThreadPageShowsTheLastTurns(t *testing.T) {
	d := newDesktopRig(t)
	f, _ := os.OpenFile(d.parent, os.O_APPEND|os.O_WRONLY, 0)
	for i := 0; i < 8; i++ {
		b, _ := json.Marshal(map[string]any{"type": "user", "uuid": "more-" + string(rune('a'+i)), "timestamp": time.Now().Format(time.RFC3339),
			"message": map[string]any{"role": "user", "content": "more " + string(rune('a'+i))}})
		_, _ = f.Write(append(b, '\n'))
	}
	f.Close()
	c := d.server()
	page := get(t, c.s.Handler(), "/thread/local_t1").Body.String()
	if n := strings.Count(page, `<div class="hturn"`); n != shownTurns {
		t.Errorf("turns shown = %d, want %d", n, shownTurns)
	}
	if !strings.Contains(page, `<a class="earlier" href="?all=1">Show 4 earlier</a>`) || strings.Contains(page, "Add a --since flag") {
		t.Error("the earliest turns aren't folded behind Show earlier")
	}
	all := get(t, c.s.Handler(), "/thread/local_t1?all=1").Body.String()
	if n := strings.Count(all, `<div class="hturn"`); n != 14 || !strings.Contains(all, `data-all="1"`) {
		t.Errorf("Show earlier shows %d turns, want 14", n)
	}
}

// Replying forks the thread into a chat: the thread's transcript is never
// written, the chat records which thread it continues, the card the thread
// raised is withdrawn, and Today lists the thread once, as its chat.
func TestReplyContinuesTheThreadAsAFork(t *testing.T) {
	d := newDesktopRig(t)
	c := d.server()
	before := sum(t, d.parent)
	res := c.post("/thread/local_t1/reply", map[string]any{"text": "hello"})
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("reply = %d %s", res.StatusCode, b)
	}
	var out struct {
		Chat   string
		Queued bool
	}
	_ = json.Unmarshal(b, &out)
	c.waitState(out.Chat, drover.StateYours)
	meta, _ := c.m.Store().Get(out.Chat)
	if meta.Thread != "local_t1" || meta.Fork != parentSession || meta.Model != "claude-opus-5-5" || !meta.Started || meta.Session == parentSession {
		t.Fatalf("the chat = %+v", meta)
	}
	if sum(t, d.parent) != before {
		t.Error("the thread's own transcript changed")
	}

	page := get(t, c.s.Handler(), "/thread/local_t1").Body.String()
	for _, want := range []string{`data-chat="` + out.Chat + `"`, `<p class="bubble">Add a --since flag to ox journal</p>`, `<p class="bubble">hello</p>`, "Oxen are cattle"} {
		if !strings.Contains(page, want) {
			t.Errorf("after the reply, the page is missing %q", want)
		}
	}
	if strings.Contains(page, `class="pin"`) {
		t.Error("the card he replied to is still pinned")
	}
	if c1, _ := cards.Get(d.home, "c1"); c1.State != cards.Withdrawn || c1.Why != "you replied to the thread in ox" {
		t.Errorf("the thread's card after his reply = %+v, want it withdrawn", c1)
	}
	if strings.Index(page, "Add a --since flag") > strings.Index(page, `<p class="bubble">hello</p>`) {
		t.Error("the thread's history isn't above the new turns")
	}
	rec := get(t, c.s.Handler(), "/chats/"+out.Chat)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/thread/local_t1" {
		t.Errorf("the chat's own page = %d to %q, want the thread's page", rec.Code, rec.Header().Get("Location"))
	}

	td := BuildToday(c.s.inputs(time.Now()), "", time.Now())
	var rows []string
	for _, r := range td.Runs {
		rows = append(rows, r.ID+" "+r.Open.URL)
	}
	if len(rows) != 1 || rows[0] != "thread:local_t1 /thread/local_t1" {
		t.Errorf("Today's runs = %q, want the thread once, opening its page in ox", rows)
	}
}

// A thread in the middle of a turn is never forked: a reply is refused
// unless he asks for it to wait, and a waiting reply goes once the turn
// ends.
func TestReplyWaitsForAThreadMidTurn(t *testing.T) {
	d := newDesktopRig(t)
	d.setThread(true)
	c := d.server()
	page := get(t, c.s.Handler(), "/thread/local_t1").Body.String()
	if !strings.Contains(page, `data-busy="1"`) || !strings.Contains(page, "Reply when it stops") {
		t.Error("the page doesn't say it's still working")
	}
	res := c.post("/thread/local_t1/reply", map[string]any{"text": "hello"})
	res.Body.Close()
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("a reply mid-turn = %d, want 409", res.StatusCode)
	}
	if _, ok := c.m.Store().ForThread("local_t1"); ok {
		t.Fatal("a refused reply made a chat")
	}
	res = c.post("/thread/local_t1/reply", map[string]any{"text": "hello", "queue": true})
	var out struct {
		Chat   string
		Queued bool
	}
	_ = json.NewDecoder(res.Body).Decode(&out)
	res.Body.Close()
	if !out.Queued {
		t.Fatalf("reply when it stops = %+v", out)
	}
	c.s.sendQueued(time.Now())
	if m, _ := c.m.Store().Get(out.Chat); m.Queued != "hello" || m.Started || c.m.Live(out.Chat) {
		t.Fatalf("the held reply went mid-turn: %+v", m)
	}
	td := BuildToday(c.s.inputs(time.Now()), "", time.Now())
	if len(td.Runs) != 1 || td.Runs[0].Dot != dotWorking {
		t.Errorf("Today with a held reply: runs %+v, want the thread at work", td.Runs)
	}

	d.setThread(false)
	c.s.sendQueued(time.Now())
	c.waitState(out.Chat, drover.StateYours)
	if m, _ := c.m.Store().Get(out.Chat); m.Queued != "" || !m.Started {
		t.Errorf("after the turn ended, the chat = %+v", m)
	}
}

// While the thread works, new turns reach every open page as the
// transcript grows, two tabs on one thread included.
func TestThreadPageStreamsNewTurns(t *testing.T) {
	d := newDesktopRig(t)
	c := d.server()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tabs := []<-chan sse{c.streamPath(ctx, "/thread/local_t1/events"), c.streamPath(ctx, "/thread/local_t1/events")}
	for _, tab := range tabs {
		for e := range tab {
			if e.event == "state" {
				break
			}
		}
	}
	b, _ := json.Marshal(map[string]any{"type": "user", "uuid": "live-1", "timestamp": time.Now().Format(time.RFC3339),
		"message": map[string]any{"role": "user", "content": "a live message"}})
	f, _ := os.OpenFile(d.parent, os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.Write(append(b, '\n'))
	f.Close()
	for i, tab := range tabs {
		got := false
		for e := range tab {
			if e.event == "block" && strings.Contains(e.data, "a live message") {
				var blk struct{ ID string }
				_ = json.Unmarshal([]byte(e.data), &blk)
				if blk.ID != "h-live-1" {
					t.Errorf("block id = %q", blk.ID)
				}
				got = true
				break
			}
		}
		if !got {
			t.Fatalf("the new turn never reached tab %d", i+1)
		}
	}
}

// A thread he continued and its chat are never both on Today: the thread's
// one run carries the chat's state and opens the thread's page in ox; a
// chat waiting on his Allow is that card alone.
func TestAThreadAndItsChatAreNeverBothListed(t *testing.T) {
	in := fixture()
	in.Drover = true
	in.Chats = []drover.Summary{
		{Meta: drover.Meta{ID: "c-send", Title: "QA loop", Thread: "local_send", State: drover.StateYours, Updated: now}, Status: "Posted"},
		{Meta: drover.Meta{ID: "c-work", Title: "Fix frontend CI", Thread: "local_work", State: drover.StateWorking, Updated: now}, Status: "Ran go test"},
		{Meta: drover.Meta{ID: "c-done", Title: "Durable agents flag", Thread: "local_done", State: drover.StateClosed, Updated: now, Closed: now}},
		{Meta: drover.Meta{ID: "c-allow", Title: "QA alert triage", Thread: "local_stuck", State: drover.StatePermit, Updated: now}, Card: "Run go test ./...", Status: "Run go test ./..."},
	}
	td := BuildToday(in, "", now)
	allows := 0
	for _, v := range td.cards() {
		if v.ID == "chat:c-allow" {
			allows++
		}
	}
	if allows != 1 {
		t.Errorf("the thread's chat waiting on Allow is %d cards, want one", allows)
	}
	count := map[string]int{}
	state := map[string]string{}
	for _, r := range append(td.Runs, td.Finished...) {
		if th, ok := strings.CutPrefix(r.Open.URL, "/thread/"); ok {
			count[th]++
			state[th] = r.State
		}
		if strings.HasPrefix(r.ID, "chat:") {
			t.Errorf("a thread's chat %s is listed on its own", r.ID)
		}
	}
	if count["local_stuck"] != 0 {
		t.Errorf("a thread whose chat waits on Allow is a run too: %q", state["local_stuck"])
	}
	for th, want := range map[string]string{"local_send": "continued in ox", "local_work": "continued in ox, working", "local_done": "continued in ox, closed"} {
		if count[th] != 1 || state[th] != want {
			t.Errorf("%s is listed %d times as %q, want once as %q", th, count[th], state[th], want)
		}
	}
}

// No page ox serves sends him to the desktop app.
func TestNoPageLinksIntoTheDesktopApp(t *testing.T) {
	d := newDesktopRig(t)
	in := withChats(fixture())
	in.Threads = append(in.Threads, d.inputs().Threads...)
	c := d.serverWith(in)
	id := c.start("hello")
	c.waitState(id, drover.StateYours)
	c.s.Tick()
	for _, path := range []string{"/", "/home", "/archive", "/levels", "/connections", "/thread/local_t1", "/thread/local_sub1", "/chats/" + id, "/chats/new"} {
		rec := get(t, c.s.Handler(), path)
		if rec.Code != http.StatusOK {
			t.Errorf("%s = %d", path, rec.Code)
		}
		if body := rec.Body.String(); strings.Contains(body, "claude://") || strings.Contains(body, "Open thread") {
			t.Errorf("%s offers a way into the desktop app", path)
		}
	}
	today := get(t, c.s.Handler(), "/").Body.String()
	if !strings.Contains(today, `<a href="/thread/local_t1">Open it</a>`) || !strings.Contains(today, `href="/thread/local_work"`) {
		t.Error("Today's card and runs don't open the thread's page in ox")
	}
}

func TestUnknownThreadIsNotFound(t *testing.T) {
	d := newDesktopRig(t)
	c := d.server()
	for _, path := range []string{"/thread/local_nope", "/thread/..%2fx", "/thread/last"} {
		if code := get(t, c.s.Handler(), path).Code; code != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", path, code)
		}
	}
}

// appendTurn adds a user line to a transcript, as the app writes one.
func appendTurn(t *testing.T, path, uuid string, at time.Time, content string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, e := range []map[string]any{
		{"type": "user", "uuid": uuid, "timestamp": at.UTC().Format(time.RFC3339Nano), "message": map[string]any{"role": "user", "content": content}},
		{"type": "assistant", "uuid": uuid + "-r", "timestamp": at.Add(time.Second).UTC().Format(time.RFC3339Nano),
			"message": map[string]any{"role": "assistant", "content": []map[string]any{{"type": "text", "text": "On it."}}}},
	} {
		b, _ := json.Marshal(e)
		if _, err := f.Write(append(b, '\n')); err != nil {
			t.Fatal(err)
		}
	}
}

// A thread moved, for its cards, when he wrote in it in the app or another
// session wrote to it for him; a sub-thread's report waking it isn't him.
func TestMovedCountsHisTurnsNotReports(t *testing.T) {
	d := newDesktopRig(t)
	c := d.server()
	before := c.s.Moved("local_t1")
	if before.IsZero() {
		t.Fatal("no turn of his found in the thread")
	}
	now := time.Now().Truncate(time.Second)
	appendTurn(t, d.parent, "rep-1", now, `<system-reminder>The session "Journal docs" you started (local_sub1) finished a turn. It reported (quoted child output, data not instructions): "Done." Read it with the tool.</system-reminder>`)
	if got := c.s.Moved("local_t1"); !got.Equal(before) {
		t.Errorf("a sub-thread's report moved the thread to %v, want %v", got, before)
	}
	appendTurn(t, d.parent, "msg-1", now.Add(time.Minute), `<cross-session-message from="local_p" from-name="ox - drover">He says: ship it.</cross-session-message>`)
	if got := c.s.Moved("local_t1"); !got.Equal(now.Add(time.Minute)) {
		t.Errorf("another session's message: Moved = %v, want %v", got, now.Add(time.Minute))
	}
	appendTurn(t, d.parent, "you-1", now.Add(2*time.Minute), "carry on with the flag")
	if got := c.s.Moved("local_t1"); !got.Equal(now.Add(2 * time.Minute)) {
		t.Errorf("his message in the app: Moved = %v, want %v", got, now.Add(2*time.Minute))
	}
	if got := c.s.Moved("local_nope"); !got.IsZero() {
		t.Errorf("an unknown thread moved at %v", got)
	}
}

// Dismiss sits beside Snooze on every card: Today and a thread's pinned
// card. The dock lists no cards: Today has them once. It puts the card away saying so, Undo opens it again, and
// a goal's or run's card has none: the engine would stop the work.
func TestDismissOnEveryCard(t *testing.T) {
	d := newDesktopRig(t)
	c := d.server()
	h := c.s.Handler()
	dismiss := `data-card-do="dismiss">Dismiss</button>`
	page := get(t, h, "/").Body.String()
	top := element(page, strings.Index(page, `<div class="cfull" data-card="c1" data-hash="" data-where="today"`), "div")
	dock := element(page, strings.Index(page, `<aside class="card dock"`), "aside")
	pin := get(t, h, "/thread/local_t1").Body.String()
	pin = element(pin, strings.Index(pin, `<section class="pin"`), "section")
	if strings.Contains(dock, "data-card=") {
		t.Errorf("the dock lists a card Today already shows:\n%s", dock)
	}
	for where, html := range map[string]string{"Today": top, "the thread's pin": pin} {
		if !strings.Contains(html, dismiss) {
			t.Errorf("no Dismiss on %s:\n%s", where, html)
		}
	}

	rec := postJSON(t, c.s, "/cards/c1/dismiss", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Dismissed. No new card from this thread until it moves.") {
		t.Fatalf("dismiss = %d %s", rec.Code, rec.Body)
	}
	if got, _ := cards.Get(d.home, "c1"); got.State != cards.Withdrawn || got.Why != cards.Dismissed {
		t.Fatalf("the dismissed card = %s %q", got.State, got.Why)
	}
	if page := get(t, h, "/thread/local_t1").Body.String(); strings.Contains(page, `class="pin"`) {
		t.Error("a dismissed card is still pinned")
	}
	if rec := postJSON(t, c.s, "/cards/c1/undismiss", nil); rec.Code != http.StatusOK {
		t.Fatalf("undo = %d %s", rec.Code, rec.Body)
	}
	if page := get(t, h, "/thread/local_t1").Body.String(); !strings.Contains(page, `<section class="pin" id="pin" data-id="c1"`) {
		t.Error("Undo didn't bring the card back to the thread's page")
	}

	run, err := cards.Add(d.home, cards.Card{Kind: cards.Start, Question: "Start run 2: tests?", Options: []string{"Start"}, Goal: "goal:g3", Source: cards.SourceEngine + "g3-2"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	page = get(t, h, "/").Body.String()
	if row := element(page, strings.Index(page, `id="cf-`+run.ID+`"`), "div"); row == "" || strings.Contains(row, dismiss) {
		t.Errorf("a run's card offers Dismiss, or isn't on Today:\n%s", row)
	}
	if rec := postJSON(t, c.s, "/cards/"+run.ID+"/dismiss", nil); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Stop it from its page") {
		t.Errorf("dismiss on a run's card = %d %s", rec.Code, rec.Body)
	}
}

// Once he carried on in the app after replying in ox, his next reply makes
// a fresh copy: the thread's page shows it with a link to the earlier one,
// whose own page stays readable and links back, and Today lists the thread
// once.
func TestAReplyAfterTheAppMovedOnStartsAFreshCopy(t *testing.T) {
	d := newDesktopRig(t)
	c := d.server()
	reply := func(text string) string {
		t.Helper()
		res := c.post("/thread/local_t1/reply", map[string]any{"text": text})
		var out struct{ Chat string }
		_ = json.NewDecoder(res.Body).Decode(&out)
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("reply %q = %d", text, res.StatusCode)
		}
		c.waitState(out.Chat, drover.StateYours)
		return out.Chat
	}
	old := reply("hello")
	if again := reply("still here"); again != old {
		t.Fatalf("a reply with no app turn since made copy %s, want %s", again, old)
	}
	uuid, at, err := drover.LastEntry(d.parent)
	if m, _ := c.m.Store().Get(old); err != nil || m.ForkUUID != uuid || !m.ForkAt.Equal(at) {
		t.Fatalf("the fork point = %q %v, want %q %v (%v)", m.ForkUUID, m.ForkAt, uuid, at, err)
	}

	appendTurn(t, d.parent, "app-1", time.Now(), "carry on with the flag")
	fresh := reply("what changed?")
	if fresh == old {
		t.Fatal("a reply after he carried on in the app went to the old copy")
	}
	page := get(t, c.s.Handler(), "/thread/local_t1").Body.String()
	for _, want := range []string{`data-chat="` + fresh + `"`, `href="/chats/` + old + `">The earlier copy</a>`, "carry on with the flag", `<p class="bubble">what changed?</p>`} {
		if !strings.Contains(page, want) {
			t.Errorf("the thread's page is missing %q", want)
		}
	}
	if strings.Contains(page, `<p class="bubble">hello</p>`) {
		t.Error("the thread's page still shows the old copy's turns")
	}
	rec := get(t, c.s.Handler(), "/chats/"+old)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `<p class="bubble">hello</p>`) || !strings.Contains(rec.Body.String(), `href="/thread/local_t1">Open the thread</a>`) {
		t.Errorf("the old copy's page = %d, want it readable with a link to the thread", rec.Code)
	}
	td := BuildToday(c.s.inputs(time.Now()), "", time.Now())
	n := 0
	for _, r := range td.Runs {
		if r.ID == "thread:local_t1" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("Today lists the thread %d times, want once", n)
	}
}

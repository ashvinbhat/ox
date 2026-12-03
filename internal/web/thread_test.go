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
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/asks"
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

// inputs is home with local_t1's question waiting on him.
func (r *desktopRig) inputs() Inputs {
	return Inputs{
		Queue: asks.Queue{Waiting: []asks.Ask{{ID: "question:local_t1", Kind: asks.KindQuestion, Thread: "local_t1", Where: "Journal since flag",
			What: "Call: ship the --since flag now?", Since: time.Now().Add(-time.Hour)}}},
		Threads: []Thread{{ID: "local_t1", Title: "Journal since flag", State: desktop.StateNeedsYou, LastActive: time.Now().Add(-time.Hour)}},
		Stops:   stopList,
	}
}

func (r *desktopRig) server() *chatServer {
	return newChatServer(r.t, r.inputs(), func(s *Server) { s.Desktop = r.src })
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

// The decision a thread waits on is pinned on top with its own actions;
// replying answers it.
func TestThreadPinsTheDecisionWaitingOnHim(t *testing.T) {
	d := newDesktopRig(t)
	c := d.server()
	page := get(t, c.s.Handler(), "/thread/local_t1").Body.String()
	pin := regexp.MustCompile(`(?s)<section class="pin".*?</section>`).FindString(page)
	for _, want := range []string{`data-id="question:local_t1"`, `<span class="chip lavender">Call</span><b class="pin-text">Ship the --since flag now?</b>`,
		`data-pin="drop" data-why="">Not needed</button>`, `data-pin="snooze">Snooze for a day</button>`, "Reply below to answer."} {
		if !strings.Contains(pin, want) {
			t.Errorf("the pin is missing %q:\n%s", want, pin)
		}
	}
	// The page's Not needed goes through home's own action.
	s, rec := actServer(d.inputs())
	s.Desktop = d.src
	_ = get(t, s.Handler(), "/thread/local_t1")
	if res := postAct(t, s.Handler(), s.good(`{"id":"question:local_t1","do":"snooze"}`)); res.Code != http.StatusOK || len(rec.calls) != 1 {
		t.Errorf("snooze from the pin = %d, %v", res.Code, rec.calls)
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
// written, the chat records which thread it continues, and from then on
// home lists the chat in the thread's place.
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
		t.Error("the answered decision is still pinned")
	}
	if strings.Index(page, "Add a --since flag") > strings.Index(page, `<p class="bubble">hello</p>`) {
		t.Error("the thread's history isn't above the new turns")
	}
	rec := get(t, c.s.Handler(), "/chats/"+out.Chat)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/thread/local_t1" {
		t.Errorf("the chat's own page = %d to %q, want the thread's page", rec.Code, rec.Header().Get("Location"))
	}

	h := BuildHome(c.s.inputs(time.Now()), time.Now())
	var rows []string
	for _, it := range append(h.Also, *h.Top) {
		rows = append(rows, it.ID+" "+it.Actions[0].URL)
	}
	if len(rows) != 1 || rows[0] != "chat:"+out.Chat+" /thread/local_t1" {
		t.Errorf("home lists %q, want the chat alone, opening the thread's page", rows)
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
	h := BuildHome(c.s.inputs(time.Now()), time.Now())
	if h.Top != nil || len(h.Running) != 1 || h.Running[0].Status != "Your reply goes when it finishes" {
		t.Errorf("home with a held reply: top %+v, running %+v", h.Top, h.Running)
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

// A thread he continued and its chat are never both on home: the chat
// stands in for the thread's ask, its running row and its Done row.
func TestAThreadAndItsChatAreNeverBothListed(t *testing.T) {
	in := withResolved()
	in.Drover = true
	in.Chats = []drover.Summary{
		{Meta: drover.Meta{ID: "c-send", Title: "Weekly release", Thread: "local_send", State: drover.StateYours, Updated: now}, Status: "Posted"},
		{Meta: drover.Meta{ID: "c-work", Title: "Telegram stops", Thread: "local_work", State: drover.StateWorking, Updated: now}, Status: "Ran go test"},
		{Meta: drover.Meta{ID: "c-done", Title: "Durable agents flag", Thread: "local_done", State: drover.StateClosed, Updated: now, Closed: now}},
		{Meta: drover.Meta{ID: "c-960", Title: "API tests", Thread: "local_960", State: drover.StateClosed, Updated: now, Closed: now}},
	}
	h := BuildHome(in, now)
	count := map[string]int{}
	note := func(id string, acts []Action) {
		for _, a := range acts {
			if strings.HasPrefix(a.URL, "/thread/") {
				count[strings.TrimPrefix(a.URL, "/thread/")]++
				return
			}
		}
		_ = id
	}
	for _, it := range append(h.Also, *h.Top) {
		note(it.ID, it.Actions)
	}
	for _, r := range h.Running {
		note(r.ID, r.Actions)
	}
	for _, d := range h.Done {
		note(d.ID, d.Actions)
	}
	for _, th := range []string{"local_send", "local_work", "local_done", "local_960"} {
		if count[th] != 1 {
			t.Errorf("%s is listed %d times, want once (as its chat)", th, count[th])
		}
	}
	ids := func() []string {
		var out []string
		for _, it := range append(h.Also, *h.Top) {
			out = append(out, it.ID)
		}
		for _, r := range h.Running {
			out = append(out, r.ID)
		}
		for _, d := range h.Done {
			out = append(out, d.ID)
		}
		return out
	}()
	for _, gone := range []string{"question:local_send", "local_work", "done:local_done", "question:local_960"} {
		if slices.Contains(ids, gone) {
			t.Errorf("%s is listed next to its chat", gone)
		}
	}
	for _, want := range []string{"chat:c-send", "chat:c-work", "chat:c-done", "chat:c-960"} {
		if !slices.Contains(ids, want) {
			t.Errorf("%s isn't listed", want)
		}
	}
}

// No page ox serves sends him to the desktop app.
func TestNoPageLinksIntoTheDesktopApp(t *testing.T) {
	d := newDesktopRig(t)
	in := withChats(withResolved())
	in.Queue.Waiting = append(in.Queue.Waiting, d.inputs().Queue.Waiting...)
	c := newChatServer(t, in, func(s *Server) { s.Desktop = d.src })
	id := c.start("hello")
	c.waitState(id, drover.StateYours)
	for _, path := range []string{"/", "/home", "/thread/local_t1", "/thread/local_sub1", "/chats/" + id, "/chats/new"} {
		rec := get(t, c.s.Handler(), path)
		if rec.Code != http.StatusOK {
			t.Errorf("%s = %d", path, rec.Code)
		}
		if body := rec.Body.String(); strings.Contains(body, "claude://") || strings.Contains(body, "Open thread") || strings.Contains(body, "Talk to Drover</button>") {
			t.Errorf("%s still offers a way into the desktop app or the old labels", path)
		}
	}
	if !strings.Contains(get(t, c.s.Handler(), "/").Body.String(), `href="/thread/local_send">Open</a>`) {
		t.Error("home's Open on a thread's ask doesn't open its page in ox")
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

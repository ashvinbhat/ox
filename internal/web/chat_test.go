package web

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/drover"
)

// chatServer is home with Drover chats on testdata's fake claude, served on
// a real port so the fake can reach the permit tool.
type chatServer struct {
	t   *testing.T
	s   *Server
	m   *drover.Manager
	url string
}

func newChatServer(t *testing.T, in Inputs, setup ...func(*Server)) *chatServer {
	t.Helper()
	bin, _ := filepath.Abs("../drover/testdata/fakeclaude")
	hello, _ := filepath.Abs("../drover/testdata/claude-hello.jsonl")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	url := "http://" + ln.Addr().String()
	s, _ := newServer(in)
	s.Now = time.Now
	s.Chats = drover.NewManager(drover.Config{
		Store:     drover.NewStore(t.TempDir()),
		Bin:       bin,
		Dir:       t.TempDir(),
		Env:       append(os.Environ(), "FAKE_OUT="+t.TempDir(), "FAKE_HELLO="+hello),
		PermitURL: url + "/drover/mcp",
		OnChange:  s.Changed,
	})
	for _, f := range setup {
		f(s)
	}
	srv := httptest.NewUnstartedServer(s.Handler())
	srv.Listener.Close()
	srv.Listener = ln
	srv.Start()
	t.Cleanup(func() {
		s.Chats.Shutdown(5 * time.Second)
		srv.Close()
	})
	return &chatServer{t: t, s: s, m: s.Chats, url: url}
}

// post sends a change the way the page does: same origin, with its token.
func (c *chatServer) post(path string, body any) *http.Response {
	c.t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, c.url+path, strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", c.url)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set(TokenHeader, c.s.csrf())
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	return res
}

func (c *chatServer) start(text string) string {
	c.t.Helper()
	res := c.post("/chats", map[string]string{"text": text})
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(res.Body)
		c.t.Fatalf("POST /chats = %d %s", res.StatusCode, b)
	}
	var out struct{ ID, URL string }
	_ = json.NewDecoder(res.Body).Decode(&out)
	if out.URL != "/chats/"+out.ID {
		c.t.Fatalf("POST /chats answered %+v", out)
	}
	return out.ID
}

func (c *chatServer) waitState(id string, want drover.State) {
	c.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		m, _ := c.m.Store().Get(id)
		if m.State == want {
			return
		}
		if time.Now().After(deadline) {
			c.t.Fatalf("chat is %s, want %s", m.State, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type sse struct{ event, data string }

// stream reads a chat's event stream until ctx ends.
func (c *chatServer) stream(ctx context.Context, id string) <-chan sse {
	c.t.Helper()
	return c.streamPath(ctx, "/chats/"+id+"/events")
}

// streamPath reads an event stream until ctx ends.
func (c *chatServer) streamPath(ctx context.Context, path string) <-chan sse {
	c.t.Helper()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, c.url+path, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	if ct := res.Header.Get("Content-Type"); ct != "text/event-stream" {
		c.t.Fatalf("chat events Content-Type = %q", ct)
	}
	out := make(chan sse, 64)
	go func() {
		defer res.Body.Close()
		defer close(out)
		sc := bufio.NewScanner(res.Body)
		sc.Buffer(make([]byte, 0, 1<<16), 1<<22)
		var ev string
		for sc.Scan() {
			line := sc.Text()
			if v, ok := strings.CutPrefix(line, "event: "); ok {
				ev = v
			}
			if v, ok := strings.CutPrefix(line, "data: "); ok {
				out <- sse{ev, v}
			}
		}
	}()
	return out
}

func TestChatStreamsATurnOverSSE(t *testing.T) {
	c := newChatServer(t, fixture())
	id := c.start("hello")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	events := c.stream(ctx, id)
	var sawYou, sawReply, sawDone bool
	for e := range events {
		switch e.event {
		case "block":
			var b struct{ ID, HTML string }
			_ = json.Unmarshal([]byte(e.data), &b)
			if strings.Contains(b.HTML, `<p class="bubble">hello</p>`) {
				sawYou = true
			}
			if strings.Contains(b.HTML, "Oxen are cattle trained as draft animals") {
				sawReply = true
			}
		case "state":
			var s struct{ State string }
			_ = json.Unmarshal([]byte(e.data), &s)
			sawDone = s.State == string(drover.StateYours) && sawReply
		}
		if sawYou && sawReply && sawDone {
			return
		}
	}
	t.Fatalf("stream ended: his message %v, Drover's reply %v, his move %v", sawYou, sawReply, sawDone)
}

func TestPermitCardRoundTripThroughThePage(t *testing.T) {
	for _, d := range []string{drover.Allow, drover.Deny} {
		t.Run(d, func(t *testing.T) {
			c := newChatServer(t, Inputs{})
			id := c.start("permit please")
			c.waitState(id, drover.StatePermit)

			page := get(t, c.s.Handler(), "/chats/"+id).Body.String()
			m := regexp.MustCompile(`data-action="allow" data-card="([0-9a-f]+)"`).FindStringSubmatch(page)
			if m == nil {
				t.Fatalf("the chat page has no Allow once button:\n%s", page)
			}
			for _, want := range []string{"Run this command?", `<pre class="permit-show">touch probe</pre>`, "Make the probe file", ">Deny<"} {
				if !strings.Contains(page, want) {
					t.Errorf("the card is missing %q", want)
				}
			}
			home := get(t, c.s.Handler(), "/").Body.String()
			if !strings.Contains(home, `<h1 class="hero-q">Run this command: touch probe</h1>`) || !strings.Contains(home, `href="/chats/`+id+`">Open</a>`) {
				t.Errorf("home doesn't put the waiting card on top with Open")
			}

			res := c.post("/chats/"+id+"/permits/"+m[1], map[string]string{"decision": d})
			res.Body.Close()
			if res.StatusCode != http.StatusNoContent {
				t.Fatalf("answering the card = %d", res.StatusCode)
			}
			c.waitState(id, drover.StateYours)
			want := map[string]string{drover.Allow: "allowed", drover.Deny: "denied"}[d]
			evs, _ := c.m.Store().Events(id)
			var heard string
			for _, ev := range evs {
				if ev.Kind == drover.KindDrover {
					heard = ev.Text
				}
			}
			if heard != want {
				t.Errorf("Claude heard %q, want %q", heard, want)
			}
			res = c.post("/chats/"+id+"/permits/"+m[1], map[string]string{"decision": d})
			res.Body.Close()
			if res.StatusCode != http.StatusConflict {
				t.Errorf("answering the card again = %d, want 409", res.StatusCode)
			}
		})
	}
}

func TestStopFromThePage(t *testing.T) {
	c := newChatServer(t, Inputs{})
	id := c.start("slow")
	c.waitState(id, drover.StateWorking)
	time.Sleep(100 * time.Millisecond)
	res := c.post("/chats/"+id+"/stop", nil)
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("stop = %d", res.StatusCode)
	}
	c.waitState(id, drover.StateYours)
	if page := get(t, c.s.Handler(), "/chats/"+id).Body.String(); !strings.Contains(page, "You stopped this turn.") {
		t.Errorf("the page doesn't say the turn was stopped")
	}
}

func TestChangesNeedTheirOwnPageAndToken(t *testing.T) {
	c := newChatServer(t, Inputs{})
	body := `{"text":"hello"}`
	cases := []struct {
		name   string
		header map[string]string
	}{
		{"no token", map[string]string{"Origin": c.url, "Sec-Fetch-Site": "same-origin"}},
		{"wrong token", map[string]string{"Origin": c.url, "Sec-Fetch-Site": "same-origin", TokenHeader: "nope"}},
		{"another site", map[string]string{"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site", TokenHeader: c.s.csrf()}},
		{"no origin", map[string]string{TokenHeader: c.s.csrf()}},
		{"another origin, same token", map[string]string{"Origin": "http://localhost:9999", TokenHeader: c.s.csrf()}},
	}
	for _, tc := range cases {
		req, _ := http.NewRequest(http.MethodPost, c.url+"/chats", strings.NewReader(body))
		for k, v := range tc.header {
			req.Header.Set(k, v)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusForbidden {
			t.Errorf("%s: POST /chats = %d, want 403", tc.name, res.StatusCode)
		}
	}
	if chats, _ := c.m.Store().List(); len(chats) != 0 {
		t.Errorf("a refused request made %d chats", len(chats))
	}
	req, _ := http.NewRequest(http.MethodPost, c.url+"/chats", strings.NewReader(body))
	req.Host = "evil.example"
	req.Header.Set("Origin", "http://evil.example")
	req.Header.Set(TokenHeader, c.s.csrf())
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("POST with a foreign Host = %d, want 403", res.StatusCode)
	}
}

// Open on an ask with no conversation of its own starts a Drover chat
// about it; an ask from a thread opens that thread.
func TestOpenStartsAChatAboutAnAskWithNoConversation(t *testing.T) {
	c := newChatServer(t, fixture())
	home := get(t, c.s.Handler(), "/").Body.String()
	for _, want := range []string{`href="/chats/new">New chat</a>`, `<button type="button" class="btn act main" data-talk="review:backend#7155">Open</button>`,
		`<a class="btn act main" href="/thread/local_send">Open</a>`, `id="drover-box"`, `<meta name="ox-token" content="` + c.s.csrf() + `">`} {
		if !strings.Contains(home, want) {
			t.Errorf("home is missing %q", want)
		}
	}
	if strings.Contains(home, `data-talk="question:local_send"`) || strings.Contains(home, "Talk to Drover</button>") {
		t.Error("an ask from a thread offers a second way in: Open is its only one")
	}
	res := c.post("/chats", map[string]string{"ask": "review:backend#7155"})
	defer res.Body.Close()
	var out struct{ ID string }
	_ = json.NewDecoder(res.Body).Decode(&out)
	meta, err := c.m.Store().Get(out.ID)
	if err != nil {
		t.Fatalf("no chat: %v", err)
	}
	if meta.Ask == nil || meta.Ask.Kind != "Review" || meta.Ask.Text != "Load state machines once at startup" || meta.Ask.Link != "https://github.com/CBX1/backend/pull/7155" {
		t.Errorf("the chat's ask = %+v", meta.Ask)
	}
	if meta.State != drover.StateYours || meta.Draft == "" {
		t.Errorf("an ask chat should wait for his first message with a draft: %+v", meta)
	}
	page := get(t, c.s.Handler(), "/chats/"+out.ID).Body.String()
	for _, want := range []string{`<span class="chip sky">Review</span><span class="about-text">Load state machines once at startup</span>`, ">Help me with this.</textarea>"} {
		if !strings.Contains(page, want) {
			t.Errorf("the ask chat page is missing %q", want)
		}
	}
	res2 := c.post("/chats", map[string]string{"ask": "question:gone"})
	res2.Body.Close()
	if res2.StatusCode != http.StatusNotFound {
		t.Errorf("an ask that left home = %d, want 404", res2.StatusCode)
	}
}

// withChats adds a chat in every state to in, with chats running.
func withChats(in Inputs) Inputs {
	in.Drover = true
	in.Chats = []drover.Summary{
		{Meta: drover.Meta{ID: "c-card", Title: "Clean the worktrees", State: drover.StatePermit, Updated: now.Add(-time.Minute)}, Card: "Run this command: ox worktrees prune", Status: "Run this command: ox worktrees prune"},
		{Meta: drover.Meta{ID: "c-work", Title: "Why was QA slow", State: drover.StateWorking, Updated: now}, Status: "Ran ox asks"},
		{Meta: drover.Meta{ID: "c-yours", Title: "what's waiting on me?", State: drover.StateYours, Updated: now.Add(-5 * time.Minute)}, Status: "Five things wait on you"},
		{Meta: drover.Meta{ID: "c-bad", Title: "Sign-in check", State: drover.StateYours, Updated: now}, Status: "Failed to authenticate", Failed: true},
		{Meta: drover.Meta{ID: "c-done", Title: "Docker notes", State: drover.StateClosed, Updated: now, Closed: now}},
	}
	return in
}

func TestHomeShowsChatsByWhoseMoveItIs(t *testing.T) {
	h := BuildHome(withChats(fixture()), now)
	opens := func(acts []Action, id string) bool {
		return len(acts) == 1 && acts[0] == Action{Label: "Open", URL: "/chats/" + id}
	}
	if h.Top == nil || h.Top.ID != "chat:c-card" || !opens(h.Top.Actions, "c-card") || h.Top.Kind != "Allow" || h.Top.Text != "Run this command: ox worktrees prune" {
		t.Fatalf("top = %+v, want the waiting card", h.Top)
	}
	n := len(h.Also)
	if !opens(h.Also[n-2].Actions, "c-yours") || h.Also[n-2].Where != "Drover answered" || h.Also[n-1].Where != "Drover hit a problem" {
		t.Errorf("chats waiting on his reply don't come last: %+v", h.Also[n-2:])
	}
	for _, it := range h.Also[:n-2] {
		if main := it.Actions[0]; main.Label != "Open" || (main.URL == "" && main.Talk != it.ID) {
			t.Errorf("%s actions = %+v, want Open first", it.ID, it.Actions)
		}
	}
	if h.Running[0].ID != "chat:c-work" || !opens(h.Running[0].Actions, "c-work") || h.Running[0].Status != "Ran ox asks" {
		t.Errorf("running = %+v, want the chat at work first", h.Running[0])
	}
	if h.Done[0].ID != "chat:c-done" || !opens(h.Done[0].Actions, "c-done") {
		t.Errorf("done today = %+v, want the closed chat", h.Done)
	}
	if plain := BuildHome(fixture(), now); plain.Also[0].ID != "question:local_call" {
		t.Fatalf("also = %+v", plain.Also)
	}
	for _, it := range BuildHome(fixture(), now).Also {
		for _, a := range it.Actions {
			if a.Talk != "" {
				t.Errorf("%s offers a new chat with no chats running: %+v", it.ID, it.Actions)
			}
		}
	}
}

func TestChatPageForANewChatAndAMissingOne(t *testing.T) {
	c := newChatServer(t, Inputs{})
	page := get(t, c.s.Handler(), "/chats/new").Body.String()
	for _, want := range []string{`<body class="chat-page" data-chat="" data-state="yours">`, `id="say-box"`, "Ask Drover anything.", `href="/">Back to home</a>`} {
		if !strings.Contains(page, want) {
			t.Errorf("new chat page is missing %q", want)
		}
	}
	if rec := get(t, c.s.Handler(), "/chats/no-such-chat"); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "Home lists the open ones") {
		t.Errorf("a missing chat = %d %q, want 404 with a way home", rec.Code, rec.Body.String())
	}
	if rec := get(t, c.s.Handler(), "/chats/..%2f..%2fetc"); rec.Code != http.StatusNotFound {
		t.Errorf("a path-like chat id = %d, want 404", rec.Code)
	}
}

func TestMarkdownEscapesAndLinksHTTPSOnly(t *testing.T) {
	got := string(markdown("**Bold** and `<code>` <script>alert(1)</script>\n\n- one\n- [two](https://example.com/a?b=1&c=2)\n- [bad](javascript:alert(1))\n\n```\n<b>raw</b>\n```\n\n| a | b |\n|---|---|\n| 1 | 2 |"))
	for _, want := range []string{
		"<p><b>Bold</b> and <code>&lt;code&gt;</code> &lt;script&gt;alert(1)&lt;/script&gt;</p>",
		`<li><a href="https://example.com/a?b=1&amp;c=2" target="_blank" rel="noopener noreferrer">two</a></li>`,
		"<li>[bad](javascript:alert(1))</li>",
		"<pre class=\"md-code\"><code>&lt;b&gt;raw&lt;/b&gt;</code></pre>",
		"<tr><th>a</th><th>b</th></tr><tr><td>1</td><td>2</td></tr>",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("markdown is missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "<script>") || strings.Contains(got, `href="javascript`) {
		t.Errorf("markdown let markup through:\n%s", got)
	}
}

func TestChatSaysWhatDroverRunsWithoutAsking(t *testing.T) {
	c := newChatServer(t, Inputs{})
	var opened []string
	c.s.OpenFile = func(path string) error {
		opened = append(opened, path)
		return nil
	}
	path := c.m.SettingsPath()
	page := get(t, c.s.Handler(), "/chats/new").Body.String()
	for _, want := range []string{"Drover runs read-only commands without asking.", "Edit the list", "<code>" + path + "</code>", `data-action="open-settings"`} {
		if !strings.Contains(page, want) {
			t.Errorf("chat page is missing %q", want)
		}
	}
	res := c.post("/drover/settings/open", nil)
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent || len(opened) != 1 || opened[0] != path {
		t.Fatalf("Open the file = %d, opened %v; want %s", res.StatusCode, opened, path)
	}
	if b, err := os.ReadFile(path); err != nil || !strings.Contains(string(b), "Bash(ox asks)") {
		t.Errorf("Open the file didn't write the defaults first: %v %s", err, b)
	}

	c.s.OpenFile = func(string) error { return errors.New("no editor") }
	res = c.post("/drover/settings/open", nil)
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusInternalServerError || !strings.Contains(string(b), "Open it in your editor yourself") {
		t.Errorf("a failed open = %d %q, want a way on", res.StatusCode, b)
	}

	req, _ := http.NewRequest(http.MethodPost, c.url+"/drover/settings/open", strings.NewReader("{}"))
	req.Header.Set("Origin", "https://evil.example")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden || len(opened) != 1 {
		t.Errorf("another site's open = %d, want 403 and nothing opened", res.StatusCode)
	}
}

var cardButtons = regexp.MustCompile(`data-action="(allow|deny|why)" data-card="([0-9a-f]+)"`)

// A waiting card stands open with all three answers; once answered it folds
// into the turn's tool line, which counts what he allowed.
func TestAnsweredCardsFoldOnThePage(t *testing.T) {
	for _, tc := range []struct{ decision, fold, gone string }{
		{drover.Allow, `<b class="yours">1 you allowed</b>`, ""},
		{drover.Deny, `<span class="call-state">you denied it</span>`, ""},
	} {
		t.Run(tc.decision, func(t *testing.T) {
			c := newChatServer(t, Inputs{})
			id := c.start("permit please")
			c.waitState(id, drover.StatePermit)
			page := get(t, c.s.Handler(), "/chats/"+id).Body.String()
			var acts []string
			card := ""
			for _, m := range cardButtons.FindAllStringSubmatch(page, -1) {
				acts, card = append(acts, m[1]), m[2]
			}
			if strings.Join(acts, ",") != "allow,deny,why" || !strings.Contains(page, ">Ask Drover why</button>") || !strings.Contains(page, `<span class="chip peach">Waiting for you</span>`) {
				t.Fatalf("the waiting card offers %v", acts)
			}
			res := c.post("/chats/"+id+"/permits/"+card, map[string]string{"decision": tc.decision})
			res.Body.Close()
			c.waitState(id, drover.StateYours)
			page = get(t, c.s.Handler(), "/chats/"+id).Body.String()
			if strings.Contains(page, `class="permit"`) || strings.Contains(page, "Allowed once") || strings.Contains(page, "permit-done") {
				t.Errorf("the answered card still stands on its own")
			}
			if !strings.Contains(page, tc.fold) || !strings.Contains(page, "<code>touch probe</code>") {
				t.Errorf("the tool line doesn't carry the answer %q and its command", tc.fold)
			}
		})
	}
}

// Ask Drover why sends his question as his message; Claude hears it as the
// card's answer, and the call doesn't run.
func TestAskDroverWhyFromThePage(t *testing.T) {
	c := newChatServer(t, Inputs{})
	id := c.start("permit please")
	c.waitState(id, drover.StatePermit)
	card := cardButtons.FindStringSubmatch(get(t, c.s.Handler(), "/chats/"+id).Body.String())[2]
	res := c.post("/chats/"+id+"/permits/"+card, map[string]string{"decision": "why"})
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("Ask Drover why = %d", res.StatusCode)
	}
	c.waitState(id, drover.StateYours)
	page := get(t, c.s.Handler(), "/chats/"+id).Body.String()
	for _, want := range []string{`<p class="bubble">Why do you want to run that?</p>`, "not run: you asked why", "asked why"} {
		if !strings.Contains(page, want) {
			t.Errorf("the page is missing %q", want)
		}
	}
	res = c.post("/chats/"+id+"/permits/"+card, map[string]string{"decision": "sure"})
	res.Body.Close()
	if res.StatusCode != http.StatusConflict {
		t.Errorf("an unknown answer = %d, want 409", res.StatusCode)
	}
}

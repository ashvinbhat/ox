package web

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/drover"
)

// railInputs is home with a chat in every state, plus a chat that continues
// the desktop chat local_work and one opened about the review ask.
func railInputs() Inputs {
	in := withChats(withResolved())
	for i := range in.Chats {
		in.Chats[i].Created = in.Chats[i].Updated
	}
	in.Chats = append(in.Chats,
		drover.Summary{Meta: drover.Meta{ID: "c-fork", Title: "Telegram stops", State: drover.StateYours, Thread: "local_work", Created: now.Add(-3 * time.Minute), Updated: now}, Status: "Wired"},
		drover.Summary{Meta: drover.Meta{ID: "c-review", Title: "Load state machines", State: drover.StateYours, Created: now.Add(-30 * time.Minute), Updated: now,
			Ask: &drover.Ask{ID: "review:backend#7155", Kind: "Review"}}, Status: "Read it"},
	)
	return in
}

var (
	railLineTag = regexp.MustCompile(`<(a|button)[^>]* class="rl[^"]*" data-id="([^"]+)"[^>]*>`)
	homeItemTag = regexp.MustCompile(`<(?:article|li) class="(?:card hero nav|nav)" data-id="([^"]+)"`)
)

func railIDs(body string) []string {
	var ids []string
	for _, m := range railLineTag.FindAllStringSubmatch(body, -1) {
		ids = append(ids, m[2])
	}
	return ids
}

// NEEDS YOU is home's "your move" and "also needs you": the same items, in
// the same order.
func TestRailNeedsYouMatchesHome(t *testing.T) {
	in := railInputs()
	s, _ := newServer(in)
	home := get(t, s.Handler(), "/").Body.String()
	var want []string
	for _, m := range homeItemTag.FindAllStringSubmatch(home, -1) {
		want = append(want, m[1])
	}
	if len(want) < 5 {
		t.Fatalf("home has %d items; the fixture should give more", len(want))
	}
	rail := get(t, s.Handler(), "/rail").Body.String()
	needs, _, _ := strings.Cut(rail, "CHATS")
	if got := railIDs(needs); !slices.Equal(got, want) {
		t.Errorf("NEEDS YOU = %v\nhome       = %v", got, want)
	}
}

// CHATS are the open chats, Drover's and the desktop app's, by whose move it
// is and then newest first: a line moves when its state does, not when
// another chat writes.
func TestRailChatsGoByWhoseMoveThenNewest(t *testing.T) {
	in := railInputs()
	r := BuildRail(BuildHome(in, now), in)
	type line struct{ id, dot, state, url string }
	var got []line
	for _, l := range r.Chats {
		got = append(got, line{l.ID, l.Dot, l.State, l.Go.URL})
	}
	want := []line{
		{"chat:c-card", dotWaiting, "1 card", "/chats/c-card"},
		{"desktop:local_send", dotWaiting, "needs you", "/thread/local_send"},
		{"desktop:local_call", dotWaiting, "needs you", "/thread/local_call"},
		{"chat:c-work", dotWorking, "working", "/chats/c-work"},
		{"desktop:local_new", dotWorking, "working", "/thread/local_new"},
		{"desktop:local_stuck", dotQuiet, "went quiet", "/thread/local_stuck"},
		{"chat:c-bad", dotAnswered, "hit a problem", "/chats/c-bad"},
		{"chat:c-fork", dotAnswered, "answered", "/thread/local_work"},
		{"chat:c-yours", dotAnswered, "answered", "/chats/c-yours"},
		{"chat:c-review", dotAnswered, "answered", "/chats/c-review"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("CHATS =\n%v\nwant\n%v\n(closed chats, done and in-review desktop chats, and the one he continued in ox stay out)", got, want)
	}
}

// The line that opens the page he's on is marked, and only that one.
func TestRailMarksThePageHeIsOn(t *testing.T) {
	s, _ := newServer(railInputs())
	here := regexp.MustCompile(`<a class="rl here" data-id="([^"]+)" href="([^"]+)" aria-current="page">`)
	for _, tc := range []struct {
		path string
		want []string
	}{
		{"/chats/c-work", []string{"chat:c-work"}},
		{"/chats/c-card", []string{"chat:c-card", "chat:c-card"}},      // its card in NEEDS YOU and the chat
		{"/thread/local_work", []string{"chat:c-fork", "chat:c-fork"}}, // a chat he continued opens on its desktop chat's page
		{"/thread/local_send", []string{"question:local_send", "desktop:local_send"}},
		{"/chats/new", nil},
		{"javascript:alert(1)", nil},
	} {
		body := get(t, s.Handler(), "/rail?here="+tc.path).Body.String()
		var got []string
		for _, m := range here.FindAllStringSubmatch(body, -1) {
			got = append(got, m[1])
			if m[2] != tc.path {
				t.Errorf("%s: marked a line to %s", tc.path, m[2])
			}
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("here=%s marks %v, want %v", tc.path, got, tc.want)
		}
		if n := strings.Count(body, `aria-current="page"`); n != len(tc.want) {
			t.Errorf("here=%s: %d lines carry aria-current", tc.path, n)
		}
	}
}

var talkTag = regexp.MustCompile(`data-talk="([^"]*)"`)

// No dead ends: every line on the rail and every ⌘K result goes somewhere:
// a page home links to, or a new chat about an ask that offers one.
func TestEveryRailLineAndJumpGoesSomewhere(t *testing.T) {
	in := railInputs()
	h := BuildHome(in, now)
	offers := map[string]bool{}
	for _, it := range append([]Item{*h.Top}, h.Also...) {
		if talks(it) {
			offers[it.ID] = true
		}
	}
	r := BuildRail(h, in)
	s, _ := newServer(in)
	body := get(t, s.Handler(), "/rail").Body.String()
	lines := railLineTag.FindAllStringSubmatchIndex(body, -1)
	if len(lines) != len(r.Needs)+len(r.Chats) || len(lines) < 15 {
		t.Fatalf("rail draws %d lines, has %d", len(lines), len(r.Needs)+len(r.Chats))
	}
	talked := 0
	for _, m := range lines {
		el := element(body, m[0], body[m[2]:m[3]])
		href := regexp.MustCompile(`href="([^"]+)"`).FindStringSubmatch(el)
		talk := talkTag.FindStringSubmatch(el)
		switch {
		case href != nil && href[1] != "#" && isLink(strings.ReplaceAll(href[1], "&amp;", "&")):
		case talk != nil && offers[talk[1]]:
			talked++
		default:
			t.Errorf("dead end on the rail:\n%s", el)
		}
	}
	if talked == 0 {
		t.Error("no line opens a new chat: the fixture should have asks with no conversation")
	}

	var metas []drover.Meta
	for _, c := range in.Chats {
		metas = append(metas, c.Meta)
	}
	all := jumps(h, in.Threads, metas)
	if len(all) < 15 {
		t.Fatalf("⌘K searches %d things", len(all))
	}
	for _, j := range all {
		if !(isLink(j.Go.URL) || (j.Go.URL == "" && offers[j.Go.Talk])) {
			t.Errorf("dead end in ⌘K: %+v", j)
		}
	}
}

func TestJumpRanksByMatchThenRecency(t *testing.T) {
	at := func(h int) time.Time { return now.Add(-time.Duration(h) * time.Hour) }
	all := []Jump{
		{Kind: "Chat", Title: "Ignore this", At: at(0), what: jumpChat},
		{Kind: "Chat", Title: "Durable turns retry", At: at(1), what: jumpChat},
		{Kind: "Review", Title: "Release 48 notes", At: at(5), what: jumpAsk},
		{Kind: "Chat", Title: "Release train", At: at(2), what: jumpChat},
		{Kind: "Chat", Title: "Plain", Where: "needs you", At: at(3), what: jumpChat},
		{Kind: "Merge", Title: "Retry once", At: at(2), what: jumpAsk},
	}
	titles := func(js []Jump) []string {
		var out []string
		for _, j := range js {
			out = append(out, j.Title)
		}
		return out
	}
	for _, tc := range []struct {
		q    string
		want []string
	}{
		// At the start, then at a word's start, then inside a word; newer first.
		{"re", []string{"Release train", "Retry once", "Release 48 notes", "Durable turns retry", "Ignore this"}},
		// Every word must match.
		{"turns re", []string{"Durable turns retry"}},
		// Where it's from matches too, below any title match.
		{"needs", []string{"Plain"}},
		// Same score, same time: chats before asks.
		{"RETRY", []string{"Retry once", "Durable turns retry"}},
		{"nothing like it", nil},
		// No words: the most recent.
		{"  ", []string{"Ignore this", "Durable turns retry", "Release train"}},
	} {
		n := 10
		if strings.TrimSpace(tc.q) == "" {
			n = 3
		}
		if got := titles(rankJumps(all, tc.q, n)); !slices.Equal(got, tc.want) {
			t.Errorf("%q = %v, want %v", tc.q, got, tc.want)
		}
	}
}

func TestJumpOpensEachKindWhereHomeWould(t *testing.T) {
	in := railInputs()
	h := BuildHome(in, now)
	var metas []drover.Meta
	for _, c := range in.Chats {
		metas = append(metas, c.Meta)
	}
	by := map[string]Jump{}
	for _, j := range jumps(h, in.Threads, metas) {
		by[j.Title] = j
		if strings.Contains(strings.ToLower(j.Kind+" "+j.Where), "thread") {
			t.Errorf("⌘K says thread: %+v; a desktop chat is a chat", j)
		}
	}
	for title, want := range map[string]Action{
		"Telegram stops":                      {Label: labelOpen, URL: "/thread/local_work"}, // continued in ox: its chat, on the desktop chat's page
		"Load state machines once at startup": {Label: labelOpen, URL: "/chats/c-review"},    // an ask with a chat open about it
		"The memory check left suggestions":   {Label: labelOpen, Talk: "memory"},            // an ask with no conversation
		"Post the text below in #releases?":   {Label: labelOpen, URL: "/thread/local_send"},
		"Yesterday's thread":                  {Label: labelOpen, URL: "/thread/local_yday"},
		"Docker notes":                        {Label: labelOpen, URL: "/chats/c-done"},
	} {
		if j, ok := by[title]; !ok || j.Go != want {
			t.Errorf("%q goes to %+v, want %+v", title, by[title].Go, want)
		}
	}
	if j := by["Docker notes"]; j.Where != "closed" || j.Kind != "Chat" {
		t.Errorf("a closed chat = %+v", j)
	}
	if n := strings.Count(strings.Join(func() []string {
		var ts []string
		for _, j := range jumps(h, in.Threads, metas) {
			ts = append(ts, j.Title)
		}
		return ts
	}(), "\n"), "Telegram stops"); n != 1 {
		t.Errorf("Telegram stops is listed %d times: a desktop chat he continued shows once, as its chat", n)
	}
}

func TestJumpEndpoint(t *testing.T) {
	c := newChatServer(t, fixture())
	id := c.start("hello")
	c.waitState(id, drover.StateYours)
	var out struct{ Results []Jump }
	rec := get(t, c.s.Handler(), "/jump?q=hel")
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("GET /jump = %d %s", rec.Code, rec.Body)
	}
	if len(out.Results) == 0 || out.Results[0].Title != "hello" || out.Results[0].Go.URL != "/chats/"+id {
		t.Errorf("results = %+v, want the chat first", out.Results)
	}
	rec = get(t, c.s.Handler(), "/jump?q=weekly+release")
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if len(out.Results) != 2 || out.Results[0].Title != "Weekly release" || out.Results[0].Go.URL != "/thread/local_send" || out.Results[1].Kind != "Send" {
		t.Errorf("weekly release = %+v, want the desktop chat, then the ask it's from", out.Results)
	}
}

func TestChatPageCarriesTheRailAndJump(t *testing.T) {
	c := newChatServer(t, fixture())
	id := c.start("hello")
	c.waitState(id, drover.StateYours)
	c.s.Tick()
	page := get(t, c.s.Handler(), "/chats/"+id).Body.String()
	for _, want := range []string{
		`<aside class="rail" id="rail" aria-label="Switch">`,
		`data-jump><span>Jump to anything</span>`,
		`href="/chats/new">+ New chat</a>`,
		`<a class="rl here" data-id="chat:` + id + `" href="/chats/` + id + `" aria-current="page">`,
		`<nav class="rail-foot" aria-label="ox"><a href="/">Home</a><a href="/#done-today">Past chats</a></nav>`,
		`class="rail-show" data-rail="show" aria-controls="rail" aria-expanded="false"`,
		`<dialog class="jump" id="jump"`,
		`<script src="/static/railpref.js"></script>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the chat page is missing %s", want)
		}
	}
	if strings.Contains(page, "Connections") {
		t.Error("Connections shows, but there's no such page yet: a dead end")
	}
	home := get(t, c.s.Handler(), "/").Body.String()
	if !strings.Contains(home, `<dialog class="jump" id="jump"`) || !strings.Contains(home, `<script src="/static/jump.js" defer></script>`) {
		t.Error("⌘K isn't on home")
	}
	for _, asset := range []string{"/static/jump.js", "/static/rail.js", "/static/railpref.js"} {
		if rec := get(t, c.s.Handler(), asset); rec.Code != http.StatusOK {
			t.Errorf("%s = %d", asset, rec.Code)
		}
	}
}

// The chat's own stream carries home's version, so the rail stays current
// without a second connection, and a chat moving elsewhere changes it.
func TestChatStreamCarriesHomeVersion(t *testing.T) {
	c := newChatServer(t, fixture())
	id := c.start("hello")
	c.waitState(id, drover.StateYours)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	events := c.stream(ctx, id)
	var first string
	for e := range events {
		if e.event != "version" {
			continue
		}
		if first == "" {
			first = e.data
			other := c.start("permit please") // another chat moves: home and the rail change
			c.waitState(other, drover.StatePermit)
			continue
		}
		if e.data != first {
			rec := get(t, c.s.Handler(), "/rail?here=/chats/"+id)
			if rec.Header().Get("X-Ox-Version") != e.data && rec.Header().Get("X-Ox-Version") == first {
				t.Errorf("the rail is still at %s after the stream said %s", first, e.data)
			}
			if !strings.Contains(rec.Body.String(), "1 card") {
				t.Errorf("the rail doesn't show the other chat's card:\n%s", rec.Body)
			}
			return
		}
	}
	t.Fatalf("the chat's stream sent version %q and then no change", first)
}

// A chat writing doesn't move its line: only its state does.
func TestRailOrderHoldsWhileAChatWrites(t *testing.T) {
	in := railInputs()
	before := BuildRail(BuildHome(in, now), in).Chats
	for i := range in.Chats {
		if in.Chats[i].ID == "c-review" {
			in.Chats[i].Updated = now.Add(time.Hour)
		}
	}
	for i := range in.Threads {
		if in.Threads[i].ID == "local_call" {
			in.Threads[i].Started, in.Threads[i].LastActive = now.Add(-200*time.Hour), now.Add(time.Hour)
		}
	}
	after := BuildRail(BuildHome(in, now), in).Chats
	var a, b []string
	for i := range before {
		a, b = append(a, before[i].ID), append(b, after[i].ID)
	}
	if !slices.Equal(a, b) {
		t.Errorf("the order moved when chats only wrote:\n%v\n%v", a, b)
	}
}

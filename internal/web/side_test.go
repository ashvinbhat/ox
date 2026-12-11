package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/drover"
	"github.com/ashvinbhat/ox/internal/usage"
)

// The side list counts each track's cards and marks the ones with work
// going; Today's count is every card.
func TestSideListCountsEachTrack(t *testing.T) {
	in := fixture()
	side := BuildSide(BuildToday(in, "", now), in.Tracks)
	if side.Count != 5 {
		t.Errorf("Today's count = %d, want 5", side.Count)
	}
	want := []SideTrack{
		{Label: "onboarding", Name: "Onboarding", Count: 1, Working: true, URL: "/?track=onboarding"},
		{Label: "oncall", Name: "On-call", Count: 2, Working: true, URL: "/?track=oncall"},
		{Label: "reviews", Name: "Reviews", Count: 1, URL: "/?track=reviews"},
		{Label: "delight", Name: "Delight", URL: "/?track=delight"},
	}
	if !reflect.DeepEqual(side.Tracks, want) {
		t.Errorf("tracks = %+v\nwant %+v", side.Tracks, want)
	}
}

// The line for the page he's on is marked, on every page; the fragment
// the script swaps in carries Today's version.
func TestSideListMarksThePageHesOn(t *testing.T) {
	s, _ := newServer(fixture())
	h := s.Handler()
	current := regexp.MustCompile(`<a class="rl here" href="([^"]*)" aria-current="page">`)
	for path, want := range map[string]string{"/": "/", "/?track=oncall": "/?track=oncall", "/archive": ""} {
		m := current.FindAllStringSubmatch(get(t, h, path).Body.String(), -1)
		var got []string
		for _, x := range m {
			got = append(got, x[1])
		}
		if want == "" && len(got) != 0 || want != "" && !slices.Equal(got, []string{want}) {
			t.Errorf("%s marks %v, want %q", path, got, want)
		}
	}
	page := get(t, h, "/").Body.String()
	ver := regexp.MustCompile(`class="stack" data-v="([0-9a-f]+)"`).FindStringSubmatch(page)
	rec := get(t, h, "/side?here=%2F%3Ftrack%3Doncall")
	body := rec.Body.String()
	if rec.Code != http.StatusOK || strings.Contains(body, "<html") || !strings.Contains(body, `href="/?track=oncall" aria-current="page"`) {
		t.Errorf("GET /side = %d, want the lines alone with On-call marked:\n%s", rec.Code, body)
	}
	if ver == nil || rec.Header().Get("X-Ox-Version") != ver[1] {
		t.Errorf("the side list's version %q isn't the page's %v", rec.Header().Get("X-Ox-Version"), ver)
	}
	if body := get(t, h, "/side?here=javascript:alert(1)").Body.String(); strings.Contains(body, "aria-current") {
		t.Error("a here that isn't a page of ours marks a line")
	}
}

func TestJumpRanksByMatchThenRecency(t *testing.T) {
	at := func(h int) time.Time { return now.Add(-time.Duration(h) * time.Hour) }
	all := []Jump{
		{Kind: "Chat", Title: "Ignore this", At: at(0), what: jumpChat},
		{Kind: "Chat", Title: "Durable turns retry", At: at(1), what: jumpChat},
		{Kind: "Start", Title: "Release 48 notes", At: at(5), what: jumpCard},
		{Kind: "Chat", Title: "Release train", At: at(2), what: jumpChat},
		{Kind: "Chat", Title: "Plain", Where: "needs you", At: at(3), what: jumpChat},
		{Kind: "Merge", Title: "Retry once", At: at(2), what: jumpCard},
		{Kind: "Track", Title: "Retry desk", what: jumpOther},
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
		// At the start, then at a word's start, then inside a word; newer
		// first; as new, cards before chats.
		{"re", []string{"Retry once", "Release train", "Release 48 notes", "Retry desk", "Durable turns retry", "Ignore this"}},
		// Every word must match.
		{"turns re", []string{"Durable turns retry"}},
		// Where it's from matches too, below any title match.
		{"needs", []string{"Plain"}},
		{"nothing like it", nil},
		// No words: the most recent.
		{"  ", []string{"Ignore this", "Durable turns retry", "Retry once"}},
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

// ⌘K finds cards, chats, runs and tracks, each going where Today would.
func TestJumpGoesWhereTodayWould(t *testing.T) {
	in := fixture()
	in.Chats = []drover.Summary{{Meta: drover.Meta{ID: "c-work", Title: "Fix frontend CI", Thread: "local_work", State: drover.StateWorking, Updated: now}}}
	metas := []drover.Meta{in.Chats[0].Meta, {ID: "c-done", Title: "Docker notes", State: drover.StateClosed, Updated: now}}
	all := jumps(BuildToday(in, "", now), in, metas)
	by := map[string]Jump{}
	n := map[string]int{}
	for _, j := range all {
		by[j.Title] = j
		n[j.Title]++
		if !isLink(j.Go.URL) {
			t.Errorf("%q goes nowhere: %+v", j.Title, j.Go)
		}
		if strings.Contains(strings.ToLower(j.Kind+" "+j.Where), "thread") {
			t.Errorf("⌘K says thread: %+v; a desktop chat is a chat", j)
		}
	}
	for title, want := range map[string]string{
		"Merge dars#843 into main?":                      "/?track=oncall#card-c3",
		"Which Google account gets the durability deck?": "/#card-c5",
		"Fix frontend CI":                                "/thread/local_work",
		"Docker notes":                                   "/chats/c-done",
		"Yesterday's thread":                             "/thread/local_yday",
		"Persona rename 500":                             "/runs/r1",
		"Delight":                                        "/?track=delight",
	} {
		if j, ok := by[title]; !ok || j.Go.URL != want {
			t.Errorf("%q goes to %+v, want %s", title, by[title].Go, want)
		}
	}
	if n["Fix frontend CI"] != 1 {
		t.Errorf("a desktop chat he continued is listed %d times, want once, as its chat", n["Fix frontend CI"])
	}
	if _, ok := by["Ship the page roles behind a flag?"]; ok {
		t.Error("an answered card is in ⌘K")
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
	rec = get(t, c.s.Handler(), "/jump?q=qa+loop")
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if len(out.Results) != 1 || out.Results[0].Go.URL != "/thread/local_send" {
		t.Errorf("qa loop = %+v, want the desktop chat", out.Results)
	}
	rec = get(t, c.s.Handler(), "/jump?q=post+on-call")
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if len(out.Results) != 1 || out.Results[0].Kind != "Send" || out.Results[0].Go.URL != "/?track=oncall#card-c2" {
		t.Errorf("post on-call = %+v, want the Send card", out.Results)
	}
}

// The side list's foot: the archive, Levels and Connections, each with a
// way back; a crew run's own page; a missing run says where to look.
func TestTheSideListsOtherPages(t *testing.T) {
	in := fixture()
	in.Connections = []Connection{
		{Name: "GitHub", What: "PR state, every 10 minutes", State: "working", Detail: "Last worked 3m ago."},
		{Name: "Notion tickets", What: "yoke sync, hourly", State: "broken", Detail: "Failed 11 times in a row: token invalid", Fix: "Check yoke's Notion token."},
	}
	s, _ := newServer(in)
	h := s.Handler()
	for path, wants := range map[string][]string{
		"/archive":                  {"<h1>Archive</h1>", "<b>Ship the page roles behind a flag?</b>", "You answered “Yes” on Today", "Back to Today"},
		"/archive?track=onboarding": {"<h1>Archive: Onboarding</h1>", "Ship the page roles behind a flag?"},
		"/archive?track=oncall":     {"Nothing here yet."},
		"/levels":                   {"<h1>How much ox asks you</h1>", `data-post="/levels/tracks/onboarding" data-level="ahead">Goes ahead unless you stop it</button>`, `<span class="chip grey big">8:30</span><span class="sub">to</span><span class="chip grey big">22:30</span>`, "Always asks, at every level:", "CARDS YOU DIDN'T NEED · 0 THIS WEEK"},
		"/connections":              {"<b>GitHub</b>", `<span class="chip mint">working</span>`, `<span class="fix">Check yoke&#39;s Notion token.</span>`, `<span class="chip rose">broken</span>`},
		"/runs/r1":                  {"<h1>Persona rename 500</h1>", `<span class="chip sky">claude run</span><span class="chip grey">On-call</span>`, `<details class="fold" id="run-steps">`, "What it did · nothing yet"},
		"/runs/r2":                  {"<dt>Report</dt><dd>Swept 14.</dd>"},
	} {
		rec := get(t, h, path)
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s = %d", path, rec.Code)
			continue
		}
		for _, want := range wants {
			if !strings.Contains(rec.Body.String(), want) {
				t.Errorf("%s is missing %q", path, want)
			}
		}
	}
	if rec := get(t, h, "/runs/nope"); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "Today lists the ones going: /") {
		t.Errorf("a missing run = %d %q", rec.Code, rec.Body)
	}
}

var (
	anchors = regexp.MustCompile(`<a\s[^>]*>`)
	buttons = regexp.MustCompile(`<button\s[^>]*>`)
	forms   = regexp.MustCompile(`<form\s[^>]*>`)
	// formsHandled is each form's class and the script that sends it.
	formsHandled = map[string]string{"say": "chat.js", "cfree": "cards.js", "dock-say": "dock.js", "pform": "pages.js", "newtrack-form": "rail.js", "start": "dock.js"}
	hrefOf       = regexp.MustCompile(`\shref="([^"]*)"`)
	stepOf       = regexp.MustCompile(`\sdata-step="([^"]*)"`)
	attrOf       = func(tag, name string) (string, bool) {
		m := regexp.MustCompile(`\s` + name + `(?:="([^"]*)")?[\s>]`).FindStringSubmatch(tag)
		if m == nil {
			return "", false
		}
		return m[1], true
	}
)

// cardDoes are the card actions cards.js handles; chatActions are those a
// chat's page posts, and dockActions those the dock handles in Drover's
// turns.
var (
	cardDoes = []string{"edit", "snooze", "dismiss", "unneeded", "needed", "ask", "brief", "plan", "stop", "open"}
	// cards.js changes a day card's list with these.
	itemDoes = map[string][]string{"data-items-mode": {"reorder", "swap"}, "data-item-do": {"up", "out", "in"}}
	// pages.js posts these to the engine.
	engineDoes = map[string][]string{"data-engine-do": {"stop", "on"}, "data-goal-do": {"park", "unpark", "stop", "reopen"}, "data-run-do": {"stop", "fly", "autopilot"}}
	// pages.js posts a data-post button where it says: one of these.
	postRoutes = []*regexp.Regexp{
		regexp.MustCompile(`^/levels/tracks/[a-z0-9-]+$`),
		regexp.MustCompile(`^/levels/rules/r[0-9]+/undo$`),
		regexp.MustCompile(`^/day/[0-9]{4}-[0-9]{2}-[0-9]{2}/seen$`),
		regexp.MustCompile(`^/cards/c[0-9]+/(undo|keep)$`),
		regexp.MustCompile(`^/drover/acts/[a-z0-9]+/undo$`),
		regexp.MustCompile(`^/thread/local_[A-Za-z0-9_-]+/(unneeded|needed)$`),
	}
	chatActions = []string{"allow", "always", "deny", "why", "retry", "continue", "open-settings", "close", "reopen", "stop", "unqueue", "fresh"}
	dockActions = []string{"allow", "always", "deny", "why", "retry", "continue", "open-settings"}
)

// No dead ends: on every page ox serves, every link goes to a page of
// ours or GitHub in a new tab, every button does something a script on
// the page handles, a button that opens a card opens one that's there,
// and every card has a way to act on it.
func TestNoDeadEnds(t *testing.T) {
	d := newDesktopRig(t)
	in := withChats(fixture())
	in.Threads = append(in.Threads, d.inputs().Threads...)
	in.Connections = []Connection{{Name: "GitHub", State: "broken", Fix: "Check `gh auth status`."}}
	in.Usage = usage.File{
		Windows: []usage.Window{{Plan: usage.Claude, Name: "five_hour", Used: 0.85, Resets: now.Add(time.Hour), Seen: now},
			{Plan: usage.Claude, Name: "seven_day", Used: 0.3, Resets: now.AddDate(0, 0, 3), Seen: now}},
		Spends: []usage.Spend{{Day: usage.Day(now), Kind: usage.KindRun, ID: "r1", USD: 0.4}, {Day: usage.Day(now), Kind: usage.KindRun, ID: "r2", USD: 0.2}},
	}
	c := d.serverWith(in, func(s *Server) { s.Engine = seedGoals(t, s.OxHome) })
	seedRun(t, c.s.OxHome, d.src.Projects, c.s.Home)
	id := c.startWork("permit please")
	c.waitState(id, drover.StatePermit)
	c.s.Tick()
	main := c.post("/drover/say", map[string]string{"text": "hello"})
	main.Body.Close()
	droverTools(t, c)
	ob, oc, past := trackChats(t, c)
	paths := []string{"/", "/?track=onboarding", "/?track=oncall", "/?track=delight", "/archive", "/archive?track=onboarding", "/archive?track=oncall", "/levels", "/connections",
		"/runs/r1", "/runs/r2", "/chats/new", "/chats/" + id, "/chats/" + mainID(c), "/chats/" + ob, "/chats/" + oc, past, "/thread/local_t1", "/thread/local_sub1", "/thread/local_t1?all=1",
		"/goals/g1", "/goals/g2", "/runs/g1-1", "/runs/g1-2", "/runs/g1-3",
		// then with the off switch on, a run flown and a goal stopped
		"off", "/", "/goals/g1", "/runs/g1-1", "/runs/g1-2", "/goals/g2"}
	for _, path := range paths {
		if path == "off" {
			if err := c.s.Engine.StopEverything("today"); err != nil {
				t.Fatal(err)
			}
			if _, err := c.s.Engine.Fly("g1-1"); err != nil {
				t.Fatal(err)
			}
			if err := c.s.Engine.StopRun("g1-2"); err != nil {
				t.Fatal(err)
			}
			if err := c.s.Engine.StopGoal("g2"); err != nil {
				t.Fatal(err)
			}
			c.s.Changed()
			c.s.refreshNow(time.Now())
			continue
		}
		rec := get(t, c.s.Handler(), path)
		if rec.Code != http.StatusOK {
			t.Errorf("%s = %d", path, rec.Code)
			continue
		}
		page := rec.Body.String()
		dead := func(format string, args ...any) { t.Errorf(path+": "+format, args...) }
		deadEnds(t, c.s, path, page)
		onToday := path == "/" || strings.HasPrefix(path, "/?")
		docked := path == "/" || path == "/?track=onboarding"
		if docked && !strings.Contains(page, `data-undo=`) {
			dead("the dock's ✓ line has no Undo")
		}
		for p, wants := range map[string][]string{
			"/":                     {"across every track", "→ Handed to <a href=\"/?track=onboarding\">the Onboarding chat</a>", "Asked <a href=\"/?track=onboarding\">the Onboarding chat</a>"},
			"/?track=onboarding":    {`aria-label="The Onboarding chat"`, "WHAT THIS CHAT KEEPS", `id="dock-new" title=`, "Drover handed this over"},
			"/?track=oncall":        {"Started fresh", "the chat before is in Archive", `id="dock-new" hidden`},
			"/chats/" + ob:          {"This track's chat", `data-action="fresh" title=`},
			"/chats/" + oc:          {"Started fresh", `data-action="fresh" hidden`},
			past:                    {"Read-only", "Back to the chat", ">hello<"},
			"/archive?track=oncall": {"The On-call chat, ", past},
		} {
			if p != path {
				continue
			}
			for _, want := range wants {
				if !strings.Contains(page, want) {
					dead("missing %s", want)
				}
			}
		}
		if onToday && !strings.Contains(page, `<form class="start"`) {
			dead("Today has no Start box")
		}
		if (path == "/") != strings.Contains(page, `id="capacity"`) {
			dead("the capacity line belongs on Today unfiltered, and only there")
		}
		if (docked || path == "/chats/"+mainID(c) || path == "/chats/"+ob) && (!strings.Contains(page, `data-card-do="plan"`) || !strings.Contains(page, `class="planpin"`)) {
			dead("the plan isn't there to Go or change")
		}
	}
}

// deadEnds checks one page: every link goes to a page of ours or GitHub
// in a new tab, every button does something a script on the page
// handles (a data-post button posts to a route ox serves), a button that
// opens a card opens one that's there, and every card has a way to act
// on it.
func deadEnds(t *testing.T, s *Server, path, page string) {
	t.Helper()
	mux := s.routes()
	dead := func(format string, args ...any) { t.Errorf(path+": "+format, args...) }
	onToday := path == "/" || strings.HasPrefix(path, "/?")
	for _, a := range anchors.FindAllString(page, -1) {
		m := hrefOf.FindStringSubmatch(a)
		switch {
		case m == nil:
			dead("a link goes nowhere: %s", a)
		case strings.HasPrefix(m[1], "https://"):
			if !strings.Contains(a, `target="_blank"`) || !strings.Contains(a, `rel="noopener noreferrer"`) {
				dead("a link out doesn't open a new tab: %s", a)
			}
		case !isLink(strings.ReplaceAll(m[1], "&amp;", "&")) && m[1] != "?all=1":
			dead("a link goes to a page ox doesn't serve: %s", a)
		}
	}
	for _, b := range buttons.FindAllString(page, -1) {
		attr := func(name string) (string, bool) { return attrOf(b, name) }
		if do, ok := attr("data-card-do"); ok {
			if !slices.Contains(cardDoes, do) {
				dead("a card button does %q, which nothing handles: %s", do, b)
			}
			continue
		}
		engine := false
		for name, does := range engineDoes {
			if do, ok := attr(name); ok {
				engine = true
				if !slices.Contains(does, do) {
					dead("a button does %q, which pages.js doesn't post: %s", do, b)
				}
			}
		}
		if engine {
			continue
		}
		if post, ok := attr("data-post"); ok {
			_, pattern := mux.Handler(httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7400"+post, nil))
			if pattern == "" || !slices.ContainsFunc(postRoutes, func(r *regexp.Regexp) bool { return r.MatchString(post) }) {
				dead("a button posts to %q, which ox doesn't serve: %s", post, b)
			}
			if lv, ok := attr("data-level"); ok && !slices.Contains([]string{"asks", "ahead", "after"}, lv) {
				dead("a button sets the level %q, which isn't one: %s", lv, b)
			}
			continue
		}
		item := false
		for name, does := range itemDoes {
			if do, ok := attr(name); ok {
				item = true
				if !slices.Contains(does, do) || !strings.Contains(page, `class="cfull"`) {
					dead("a button does %q to a card's list, which cards.js doesn't: %s", do, b)
				}
			}
		}
		if item {
			continue
		}
		if act, ok := attr("data-action"); ok {
			handled := chatActions
			if onToday {
				handled = dockActions
			}
			if !slices.Contains(handled, act) {
				dead("a button does %q, which nothing on the page handles: %s", act, b)
			}
			continue
		}
		if _, ok := attr("data-expand"); ok {
			target, _ := attr("aria-controls")
			if target == "" || !strings.Contains(page, `id="`+target+`"`) || !onToday {
				dead("a button opens %q, which isn't on the page: %s", target, b)
			}
			continue
		}
		found := false
		for _, name := range []string{"data-answer", "data-jump", "data-rail", "data-newtrack", "data-undo", "data-after", "data-copy"} {
			if _, ok := attr(name); ok {
				found = true
			}
		}
		if typ, _ := attr("type"); typ == "submit" {
			found = true
		}
		if v, _ := attr("id"); v == "dock-stop" || v == "dock-about-x" || v == "dock-unqueue" || v == "dock-after" || v == "dock-new" {
			found = true
		}
		if v, _ := attr("class"); v == "toast-undo" {
			found = true
		}
		if !found {
			dead("a button does nothing: %s", b)
		}
	}
	for _, f := range forms.FindAllString(page, -1) {
		class, _ := attrOf(f, "class")
		script := formsHandled[strings.Fields(class + " ?")[0]]
		if script == "" || !strings.Contains(page, `src="/static/`+script+`"`) {
			dead("a form no script on the page sends: %s", f)
		}
		if post, ok := attrOf(f, "data-post"); ok {
			if _, pattern := mux.Handler(httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7400"+post, nil)); pattern == "" {
				dead("a form posts to %q, which ox doesn't serve: %s", post, f)
			}
		}
	}
	// Every step opens: steps.js is on the page, and its URL answers with
	// the step, whose own buttons and links lead somewhere too.
	for _, m := range stepOf.FindAllStringSubmatch(page, -1) {
		url := strings.ReplaceAll(m[1], "&amp;", "&")
		if !strings.Contains(page, `src="/static/steps.js"`) {
			dead("a step no script on the page opens: %s", url)
		}
		rec := get(t, s.Handler(), url)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `<div class="step-open"`) {
			dead("a step opens to %d: %s", rec.Code, url)
			continue
		}
		deadEnds(t, s, url, rec.Body.String())
	}
	for i := strings.Index(page, `<div class="cfull"`); i >= 0; {
		card := element(page, i, "div")
		if !strings.Contains(card, "<button") && !strings.Contains(card, "<form") && !strings.Contains(card, "<a ") {
			dead("a card with nothing to do:\n%s", card)
		}
		next := strings.Index(page[i+1:], `<div class="cfull"`)
		if next < 0 {
			break
		}
		i += 1 + next
	}
}

// A chat's page has the side list, ⌘K and the scripts that run them.
func TestChatPageCarriesTheSideListAndJump(t *testing.T) {
	c := newChatServer(t, fixture())
	id := c.start("hello")
	c.waitState(id, drover.StateYours)
	page := get(t, c.s.Handler(), "/chats/"+id).Body.String()
	for _, want := range []string{
		`<aside class="rail" id="rail" aria-label="Today and tracks">`,
		`data-jump><span>Jump to anything</span>`,
		`<span class="rl-text">On-call</span>`,
		`<nav class="rail-foot" aria-label="More"><a href="/archive">Archive</a><a href="/levels">Levels</a><a href="/connections">Connections</a></nav>`,
		`class="rail-show" data-rail="show" aria-controls="rail" aria-expanded="false"`,
		`<dialog class="jump" id="jump"`,
		`<script src="/static/railpref.js"></script>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the chat page is missing %s", want)
		}
	}
	for _, asset := range []string{"/static/jump.js", "/static/rail.js", "/static/railpref.js", "/static/cards.js", "/static/dock.js", "/static/app.js"} {
		if rec := get(t, c.s.Handler(), asset); rec.Code != http.StatusOK {
			t.Errorf("%s = %d", asset, rec.Code)
		}
	}
}

// The chat's own stream carries Today's version, so the side list stays
// current without a second connection, and a chat moving elsewhere
// changes it.
func TestChatStreamCarriesTodaysVersion(t *testing.T) {
	c := newChatServer(t, Inputs{Tracks: fixture().Tracks})
	id := c.start("hello")
	c.waitState(id, drover.StateYours)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var first string
	for e := range c.stream(ctx, id) {
		if e.event != "version" {
			continue
		}
		if first == "" {
			first = e.data
			other := c.startWork("permit please") // another chat asks: Today and the side list change
			c.waitState(other, drover.StatePermit)
			continue
		}
		if e.data != first {
			rec := get(t, c.s.Handler(), "/side?here=/chats/"+id)
			if rec.Header().Get("X-Ox-Version") == first {
				t.Errorf("the side list is still at %s after the stream said %s", first, e.data)
			}
			if !strings.Contains(rec.Body.String(), `aria-label="1 waiting on you"`) {
				t.Errorf("the side list doesn't count the other chat's card:\n%s", rec.Body)
			}
			return
		}
	}
	t.Fatalf("the chat's stream sent version %q and then no change", first)
}

func mainID(c *chatServer) string {
	m, _ := c.m.Main()
	return m.ID
}

// droverTools puts what Drover's tools leave in the docked chat: a ✓ line
// with Undo and a plan waiting on his Go.
func droverTools(t *testing.T, c *chatServer) {
	t.Helper()
	main, ok := c.m.Main()
	if !ok {
		t.Fatal("no docked chat")
	}
	droverToolsIn(t, c, main)
}

// trackChats are the Onboarding chat, with a ✓ line, a plan and a message
// Drover handed it, Drover's hand-over and question in its own chat, and
// the On-call chat after New chat, its first session in Archive.
func trackChats(t *testing.T, c *chatServer) (ob, oc, past string) {
	t.Helper()
	say := func(track string) drover.Meta {
		t.Helper()
		res := c.post("/drover/say", map[string]string{"text": "hello", "track": track})
		var out struct{ Chat, To string }
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		meta, err := c.m.Store().Get(out.Chat)
		if err != nil || meta.OnTrack() != track {
			t.Fatalf("his words on %s reached %+v (%v)", track, meta, err)
		}
		for deadline := time.Now().Add(10 * time.Second); ; {
			evs, _ := c.m.Store().Events(meta.ID)
			if slices.ContainsFunc(evs, func(ev drover.Event) bool { return ev.Kind == drover.KindEnd }) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("the %s chat never answered", track)
			}
			time.Sleep(20 * time.Millisecond)
		}
		c.waitState(meta.ID, drover.StateYours)
		return meta
	}
	o := say("onboarding")
	droverToolsIn(t, c, o)
	main, _ := c.m.Main()
	now := time.Now()
	if _, err := c.m.Store().Append(main.ID,
		drover.Event{Time: now, Kind: drover.KindHand, ID: o.ID, Track: "onboarding", Text: "Onboarding", Tool: drover.HandTool(false), Context: "Fix the hello flow"},
		drover.Event{Time: now, Kind: drover.KindHeard, ID: o.ID, Track: "onboarding", Text: "The Onboarding chat put up a Start card: Fix the hello flow. It's on Today.", Tool: drover.HandTool(false)},
		drover.Event{Time: now, Kind: drover.KindHand, ID: o.ID, Track: "onboarding", Text: "Onboarding", Tool: drover.HandTool(true), Context: "What's moving?"},
		drover.Event{Time: now, Kind: drover.KindHeard, ID: o.ID, Track: "onboarding", Text: "The Onboarding chat answered.", Context: "The **hello** flow.", Tool: drover.HandTool(true)}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.m.Store().Append(o.ID, drover.Event{Time: now, Kind: drover.KindYou, From: drover.FromDrover, Tool: drover.HandTool(false), Text: "Fix the hello flow", Context: "(Drover handed this over.)"}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(drover.NotePath(c.m.Home(), "onboarding")), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(drover.NotePath(c.m.Home(), "onboarding"), []byte("Repos: backend.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	on := say("oncall")
	asked, err := cards.Add(c.s.OxHome, cards.Card{Kind: cards.Call, Track: "oncall", Where: "the On-call chat", Source: cards.SourceDrover + on.ID, Question: "Page the backend owner?", Options: []string{"Page them", "Wait"}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.m.Store().Append(on.ID, drover.Event{Time: now, Kind: drover.KindAct, ID: "a9", Text: "Kept the track note: who's on call"},
		drover.Event{Time: now, Kind: drover.KindCard, ID: asked.ID}); err != nil {
		t.Fatal(err)
	}
	if res := c.post("/chats/"+on.ID+"/fresh", nil); res.StatusCode != http.StatusOK && res.StatusCode != http.StatusNoContent {
		t.Fatalf("New chat = %d", res.StatusCode)
	}
	pasts := c.m.Store().Pasts(on.ID)
	if len(pasts) != 1 {
		t.Fatalf("On-call's archive = %+v", pasts)
	}
	c.s.Changed()
	c.s.refreshNow(time.Now())
	return o.ID, on.ID, pasts[0].URL()
}

// droverToolsIn is droverTools in any Drover-class chat: Drover's own, or
// a track's.
func droverToolsIn(t *testing.T, c *chatServer, main drover.Meta) {
	t.Helper()
	c.waitState(main.ID, drover.StateYours)
	plan, err := cards.Add(c.s.OxHome, cards.Card{Kind: cards.Start, Label: drover.PlanLabel, Source: cards.SourceDrover + main.ID, Question: "Plan: tidy the memory",
		Steps: []cards.Step{{Text: "Read the audit", Tag: "just reads"}, {Text: "Move 3 memories", Tag: "asks you once"}}, Options: []string{"Go"}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.m.Store().Update(main.ID, time.Now(), func(m *drover.Meta) {
		m.Plan = &drover.Plan{Card: plan.ID, Title: "tidy the memory", Steps: []drover.PlanStep{{Text: "Read the audit", Tag: "reads"}, {Text: "Move 3 memories", Tag: "asks"}}, Created: time.Now()}
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.m.Store().Append(main.ID, drover.Event{Time: time.Now(), Kind: drover.KindAct, ID: "a1", Text: "Snoozed \"Re-review backend#12\" until 09:00 tomorrow"},
		drover.Event{Time: time.Now(), Kind: drover.KindPlan, ID: plan.ID}); err != nil {
		t.Fatal(err)
	}
	c.s.Changed()
	c.s.refreshNow(time.Now())
}

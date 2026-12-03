package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/asks"
)

// withResolved is the fixture plus an ask a bot's merged PR settled: the
// #960 case.
func withResolved() Inputs {
	in := fixture()
	in.Queue.Resolved = []asks.Ask{{ID: "question:local_960", Kind: asks.KindQuestion, Thread: "local_960", Where: "API tests for CHANNEL137",
		What: "Merge: should I merge api-automation#960 now?", Since: now.Add(-9 * 24 * time.Hour), Resolved: "api-automation#960 merged"}}
	in.Named = map[string]asks.PRStatus{"api-automation#960": {Repo: "CBX1/api-automation", Number: 960, State: asks.StateMerged,
		URL: "https://github.com/CBX1/api-automation/pull/960"}}
	return in
}

// element is the element that opens at start, through its matching close
// tag, counting nested elements of the same name.
func element(body string, start int, tag string) string {
	open, end := regexp.MustCompile(`<`+tag+`[\s>]`), "</"+tag+">"
	depth, at := 0, start
	for {
		o := open.FindStringIndex(body[at:])
		c := strings.Index(body[at:], end)
		if c < 0 {
			return body[start:]
		}
		if o != nil && o[0] < c {
			depth++
			at += o[1]
			continue
		}
		depth--
		at += c + len(end)
		if depth == 0 {
			return body[start:at]
		}
	}
}

var (
	navTag = regexp.MustCompile(`<(article|li) [^>]*class="[^"]*\bnav\b[^"]*"[^>]*>`)
	action = regexp.MustCompile(`<(a|button)\b[^>]*class="btn act main"[^>]*(href="(https://|/thread/local_|/chats/[a-z0-9-])[^"]+"|data-act="(snooze|drop)"|data-talk="[^"]+")`)
)

// No dead ends: every card and row on home has an action, the main one
// first, and it does something: a link out or an action the server takes.
func TestEveryItemHasAnAction(t *testing.T) {
	in := withChats(withResolved())
	h := BuildHome(in, now)
	count := 0
	if h.Top != nil {
		count++
		if len(h.Top.Actions) == 0 {
			t.Errorf("top %s has no action", h.Top.ID)
		}
	}
	for _, it := range h.Also {
		count++
		if len(it.Actions) == 0 {
			t.Errorf("row %s has no action", it.ID)
		}
	}
	for _, r := range h.Running {
		count++
		if len(r.Actions) == 0 {
			t.Errorf("running %s has no action", r.ID)
		}
	}
	for _, d := range h.Done {
		count++
		if len(d.Actions) == 0 {
			t.Errorf("done %s has no action", d.ID)
		}
	}

	s, _ := newServer(in)
	body := get(t, s.Handler(), "/").Body.String()
	navs := navTag.FindAllStringSubmatchIndex(body, -1)
	if len(navs) != count {
		t.Fatalf("page has %d items, home has %d: every item is a .nav", len(navs), count)
	}
	for _, m := range navs {
		el := element(body, m[0], body[m[2]:m[3]])
		if !action.MatchString(el) {
			t.Errorf("dead end, no main action in:\n%s", el)
		}
	}
}

func TestActionsByKind(t *testing.T) {
	h := BuildHome(withResolved(), now)
	labels := func(acts []Action) string {
		var out []string
		for _, a := range acts {
			out = append(out, a.Label)
		}
		return strings.Join(out, ", ")
	}
	got := map[string]string{h.Top.ID: labels(h.Top.Actions)}
	for _, it := range h.Also {
		got[it.ID] = labels(it.Actions)
	}
	for _, r := range h.Running {
		got["run:"+r.ID] = labels(r.Actions)
	}
	for _, d := range h.Done {
		got[d.ID] = labels(d.Actions)
	}
	want := map[string]string{
		"question:local_send": "Open, Not needed, Snooze for a day",
		"question:local_call": "Open, Not needed, Snooze for a day",
		"review:backend#7155": "Open on GitHub, Snooze for a day, Not needed",
		"merge:ox#61":         "Open, Open on GitHub",
		"memory":              "Snooze for a day",
		"recap":               "Snooze for a day",
		"run:local_work":      "Open",
		"run:local_stuck":     "Open",
		"done:local_done":     "Open",
		"question:local_960":  "Open, api-automation#960, Clear",
		"question:local_old":  "Open, Not needed, Snooze for a day",
		"done:local_review":   "Open",
		"run:local_new":       "Open",
	}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("%s actions = %q, want %q", id, got[id], w)
		}
	}

	// With chats running, an ask with no conversation of its own opens a
	// new chat about it; an ask from a thread still opens the thread.
	in := withResolved()
	in.Drover = true
	h = BuildHome(in, now)
	talk := map[string]bool{}
	for _, it := range append(h.Also, *h.Top) {
		got[it.ID] = labels(it.Actions)
		talk[it.ID] = it.Actions[0].Talk == it.ID
	}
	for id, w := range map[string]string{
		"review:backend#7155": "Open, Open on GitHub, Snooze for a day, Not needed",
		"memory":              "Open, Snooze for a day",
		"recap":               "Open, Snooze for a day",
		"question:local_send": "Open, Not needed, Snooze for a day",
		"merge:ox#61":         "Open, Open on GitHub",
	} {
		if got[id] != w {
			t.Errorf("with chats, %s actions = %q, want %q", id, got[id], w)
		}
		if wantTalk := !strings.HasPrefix(id, "question:") && id != "merge:ox#61"; talk[id] != wantTalk {
			t.Errorf("with chats, %s opens a new chat = %v, want %v", id, talk[id], wantTalk)
		}
	}
}

func TestResolvedAskShowsInDoneToday(t *testing.T) {
	h := BuildHome(withResolved(), now)
	if len(h.Done) == 0 || h.Done[0].ID != "question:local_960" || h.Done[0].Status != "resolved: api-automation#960 merged" ||
		h.Done[0].Title != "API tests for CHANNEL137" {
		t.Fatalf("done = %+v, want the resolved ask first", h.Done)
	}
	if pr := h.Done[0].Actions[1]; pr.URL != "https://github.com/CBX1/api-automation/pull/960" || !pr.NewTab {
		t.Errorf("PR action = %+v", pr)
	}
	for _, it := range append(h.Also, *h.Top) {
		if it.ID == "question:local_960" {
			t.Error("a resolved ask still needs him")
		}
	}
	if !strings.HasPrefix(h.DoneNames, "API tests for CHANNEL137, ") {
		t.Errorf("done names = %q", h.DoneNames)
	}
}

func TestThreadLinksReachThePage(t *testing.T) {
	s, _ := newServer(withResolved())
	body := get(t, s.Handler(), "/").Body.String()
	if !strings.Contains(body, `<a class="btn act main" href="/thread/local_send">Open</a>`) {
		t.Error("the top card's link to its thread isn't on the page")
	}
	if strings.Contains(body, "ZgotmplZ") || strings.Contains(body, `href="#"`) {
		t.Error("a link was blanked")
	}
	for u, want := range map[string]bool{
		"/thread/local_abc-1":                        true,
		"/chats/20261202-101500-abc123":              true,
		"https://github.com/CBX1/backend/pull/1":     true,
		"/thread/local_x/../../act":                  false,
		"/thread/last":                               false,
		"claude://code/continue?session=local_abc-1": false,
		"claude://code/new?q=rm":                     false,
		"javascript:alert(1)":                        false,
		"http://github.com/CBX1/backend/pull/1":      false,
	} {
		if got := href(u) != "#"; got != want {
			t.Errorf("href(%q) passes = %v, want %v", u, got, want)
		}
	}
}

// recorder is an Act that keeps its calls.
type recorder struct {
	mu    sync.Mutex
	calls []string
	err   error
}

func (r *recorder) act(do, id, reason string, _ time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, do+" "+id+" "+reason)
	return r.err
}

func actServer(in Inputs) (*Server, *recorder) {
	s, _ := newServer(in)
	rec := &recorder{}
	s.Act = rec.act
	return s, rec
}

type req struct {
	origin, token, ctype, site, host, body string
}

func (s *Server) good(body string) req {
	return req{origin: "http://127.0.0.1:7400", token: s.csrf(), ctype: "application/json", body: body}
}

func postAct(t *testing.T, h http.Handler, r req) *httptest.ResponseRecorder {
	t.Helper()
	q := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7400/act", strings.NewReader(r.body))
	if r.host != "" {
		q.Host = r.host
	}
	for k, v := range map[string]string{"Origin": r.origin, TokenHeader: r.token, "Content-Type": r.ctype, "Sec-Fetch-Site": r.site} {
		if v != "" {
			q.Header.Set(k, v)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, q)
	return rec
}

func TestActSnoozesDropsAndUndoes(t *testing.T) {
	s, calls := actServer(withResolved())
	h := s.Handler()
	for _, c := range []struct{ body, call string }{
		{`{"id":"question:local_call","do":"drop","reason":"answered in Slack"}`, "drop question:local_call answered in Slack"},
		{`{"id":"memory","do":"snooze"}`, "snooze memory "},
		{`{"id":"review:backend#7155","do":"snooze"}`, "snooze review:backend#7155 "},
		{`{"id":"question:local_960","do":"drop"}`, "drop question:local_960 "},
		{`{"id":"question:local_call","do":"undrop"}`, "undrop question:local_call "},
		{`{"id":"question:local_gone","do":"unsnooze"}`, "unsnooze question:local_gone "},
	} {
		rec := postAct(t, h, s.good(c.body))
		if rec.Code != http.StatusOK {
			t.Errorf("%s = %d %s", c.body, rec.Code, rec.Body.String())
			continue
		}
		var out struct{ Ver string }
		if json.Unmarshal(rec.Body.Bytes(), &out) != nil || out.Ver == "" {
			t.Errorf("%s answered %q, want the new version", c.body, rec.Body.String())
		}
	}
	want := []string{"drop question:local_call answered in Slack", "snooze memory ", "snooze review:backend#7155 ",
		"drop question:local_960 ", "undrop question:local_call ", "unsnooze question:local_gone "}
	if strings.Join(calls.calls, "|") != strings.Join(want, "|") {
		t.Errorf("calls = %q\nwant    %q", calls.calls, want)
	}
}

// Actions come only from home itself: a page on another site, or one that
// never got the token, can't snooze or drop anything.
func TestActRefusesCrossSiteRequests(t *testing.T) {
	s, calls := actServer(fixture())
	h := s.Handler()
	body := `{"id":"memory","do":"snooze"}`
	bad := map[string]req{
		"no origin":         {token: s.csrf(), ctype: "application/json", body: body},
		"another site":      {origin: "http://evil.example", token: s.csrf(), ctype: "application/json", body: body},
		"another port":      {origin: "http://127.0.0.1:9999", token: s.csrf(), ctype: "application/json", body: body},
		"https origin":      {origin: "https://127.0.0.1:7400", token: s.csrf(), ctype: "application/json", body: body},
		"null origin":       {origin: "null", token: s.csrf(), ctype: "application/json", body: body},
		"cross-site fetch":  {origin: "http://127.0.0.1:7400", site: "cross-site", token: s.csrf(), ctype: "application/json", body: body},
		"no token":          {origin: "http://127.0.0.1:7400", ctype: "application/json", body: body},
		"wrong token":       {origin: "http://127.0.0.1:7400", token: strings.Repeat("0", 64), ctype: "application/json", body: body},
		"a plain form post": {origin: "http://127.0.0.1:7400", token: s.csrf(), ctype: "application/x-www-form-urlencoded", body: body},
		"rebound host name": {origin: "http://evil.example:7400", host: "evil.example:7400", token: s.csrf(), ctype: "application/json", body: body},
	}
	for name, r := range bad {
		if rec := postAct(t, h, r); rec.Code < 400 {
			t.Errorf("%s = %d, want refused", name, rec.Code)
		}
	}
	if len(calls.calls) != 0 {
		t.Errorf("refused requests acted: %q", calls.calls)
	}
	if rec := postAct(t, h, s.good(body)); rec.Code != http.StatusOK {
		t.Errorf("home's own request = %d %s", rec.Code, rec.Body.String())
	}
}

func TestActOnlyWhatTheItemOffers(t *testing.T) {
	s, calls := actServer(fixture())
	h := s.Handler()
	for body, code := range map[string]int{
		`{"id":"merge:ox#61","do":"drop"}`:            http.StatusConflict,   // a merge offers GitHub only
		`{"id":"memory","do":"drop"}`:                 http.StatusConflict,   // memory offers a snooze
		`{"id":"question:local_nope","do":"snooze"}`:  http.StatusConflict,   // not on home
		`{"id":"question:local_call","do":"archive"}`: http.StatusBadRequest, // no such action
		`{"id":"../../etc/passwd","do":"undrop"}`:     http.StatusBadRequest, // not an ask id
		`not json`: http.StatusBadRequest,
		`{"id":"memory","do":"snooze","reason":"` + strings.Repeat("x", 5000) + `"}`: http.StatusBadRequest,
	} {
		if rec := postAct(t, h, s.good(body)); rec.Code != code {
			t.Errorf("%.60s = %d, want %d", body, rec.Code, code)
		}
	}
	if len(calls.calls) != 0 {
		t.Errorf("refused requests acted: %q", calls.calls)
	}
	calls.err = errors.New("disk full")
	if rec := postAct(t, h, s.good(`{"id":"memory","do":"snooze"}`)); rec.Code != http.StatusInternalServerError {
		t.Errorf("a failed save = %d, want 500", rec.Code)
	}
}

func TestActOffWithoutAnActor(t *testing.T) {
	s, _ := newServer(fixture())
	if rec := postAct(t, s.Handler(), s.good(`{"id":"memory","do":"snooze"}`)); rec.Code != http.StatusNotFound {
		t.Errorf("POST /act with no Act = %d, want 404", rec.Code)
	}
}

func TestPageCarriesTheToken(t *testing.T) {
	s, _ := newServer(fixture())
	body := get(t, s.Handler(), "/").Body.String()
	if !strings.Contains(body, `<meta name="ox-token" content="`+s.csrf()+`">`) || len(s.csrf()) != 64 {
		t.Error("the page doesn't carry this server's token")
	}
	frag := get(t, s.Handler(), "/home").Body.String()
	if strings.Contains(frag, s.csrf()) {
		t.Error("the fragment repeats the token")
	}
	other, _ := newServer(fixture())
	if other.csrf() == s.csrf() {
		t.Error("two servers share a token")
	}
}

// The selected row's ring is drawn above the row's own hover fill.
func TestSelectedRingSitsOnTop(t *testing.T) {
	s, _ := newServer(fixture())
	css := get(t, s.Handler(), "/static/app.css").Body.String()
	ring := regexp.MustCompile(`(?s)\.list \.nav\.sel::after[^{]*\{[^}]*z-index: 1;[^}]*pointer-events: none;[^}]*box-shadow: inset 0 0 0 2px var\(--primary\);`)
	if !ring.MatchString(css) {
		t.Error("the selected ring isn't an overlay above the row")
	}
	if regexp.MustCompile(`(?m)^\.nav\.sel \{ box-shadow`).MatchString(css) {
		t.Error("the ring is back on the row itself, under its hover fill")
	}
}

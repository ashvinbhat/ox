package web

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/asks"
)

// fake is a data source a test can change between loads.
type fake struct {
	mu sync.Mutex
	in Inputs
}

func (f *fake) load(time.Time) Inputs {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.in
}

func (f *fake) set(in Inputs) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.in = in
}

func newServer(in Inputs) (*Server, *fake) {
	f := &fake{in: in}
	s := New(f.load)
	s.Now = func() time.Time { return now }
	return s, f
}

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7400"+path, nil))
	return rec
}

func TestHomePageShowsLayoutA(t *testing.T) {
	s, _ := newServer(fixture())
	rec := get(t, s.Handler(), "/")
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("GET / = %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	body := rec.Body.String()
	order := []string{
		`<svg class="mark"`, ">Home<", `<button type="button" class="find" data-jump><span>Jump to a chat or an ask</span>`, "⌘K",
		"YOUR MOVE", `<span class="chip peach">Send</span>`, "from Weekly release",
		"Post the text below in #releases?", `<blockquote class="quote">Release 48 is live in prod. Full notes in Notion.</blockquote>`,
		"ALSO NEEDS YOU", `<span class="chip lavender">Call</span>`, `<span class="where">Segment export review</span>`,
		"DROVER IS ON IT", `<b class="run-title">Telegram stops</b> <span class="run-status">wiring button taps to the stop gate</span>`,
		"Done today", `<span class="done-names">Docker research, Durable agents flag</span>`,
		`<summary>Shortcuts</summary>`,
	}
	at := 0
	for _, want := range order {
		i := strings.Index(body[at:], want)
		if i < 0 {
			t.Fatalf("page is missing %q after byte %d", want, at)
		}
		at += i + len(want)
	}
	for _, gone := range []string{"New chat", "Send it", "Talk to Drover"} {
		if strings.Contains(body, gone) {
			t.Errorf("page shows %q, out of this slice", gone)
		}
	}
}

// Every link to GitHub opens a new tab without handing it this page.
func TestExternalLinksOpenSafely(t *testing.T) {
	s, _ := newServer(fixture())
	body := get(t, s.Handler(), "/").Body.String()
	links := regexp.MustCompile(`<a [^>]*href="https://github\.com[^"]*"[^>]*>`).FindAllString(body, -1)
	if len(links) < 3 {
		t.Fatalf("found %d GitHub links, want the peeks' and the top card's", len(links))
	}
	for _, a := range links {
		if !strings.Contains(a, `target="_blank"`) || !strings.Contains(a, `rel="noopener noreferrer"`) {
			t.Errorf("link %s doesn't open a new tab with rel=noopener noreferrer", a)
		}
	}
}

func TestRowsCarryNoFigures(t *testing.T) {
	s, _ := newServer(fixture())
	body := get(t, s.Handler(), "/").Body.String()
	rows := regexp.MustCompile(`(?s)<button type="button" class="row peek-toggle"[^>]*>(.*?)</button>`).FindAllStringSubmatch(body, -1)
	if len(rows) != 6 {
		t.Fatalf("found %d rows, want 6", len(rows))
	}
	figures := regexp.MustCompile(`#\d|\d+ (suggestion|decision|day|hour|minute)`)
	for _, r := range rows {
		if figures.MatchString(r[1]) {
			t.Errorf("row carries a figure: %s", r[1])
		}
	}
	if !strings.Contains(body, "<li>Waiting 9 days</li>") {
		t.Error("the review's peek doesn't say how long it waited")
	}
}

func TestAskTextIsEscaped(t *testing.T) {
	s, _ := newServer(Inputs{Queue: asks.Queue{Waiting: []asks.Ask{
		{ID: "question:x", Kind: asks.KindQuestion, What: `<script>alert("x")</script> ok?`, Where: "<b>t</b>", Since: now},
	}}})
	body := get(t, s.Handler(), "/").Body.String()
	if strings.Contains(body, "<script>alert") || strings.Contains(body, "<b>t</b>") {
		t.Error("ask text reached the page unescaped")
	}
}

func TestEmptyHome(t *testing.T) {
	s, _ := newServer(Inputs{Problems: []string{"PR state is 2h old: gh auth login"}})
	body := get(t, s.Handler(), "/").Body.String()
	if !strings.Contains(body, "Nothing needs you.") {
		t.Error("an empty queue doesn't say nothing needs him")
	}
	for _, gone := range []string{"ALSO NEEDS YOU", "DROVER IS ON IT", "Done today"} {
		if strings.Contains(body, gone) {
			t.Errorf("empty home shows %q", gone)
		}
	}
	if !strings.Contains(body, `<p class="note">PR state is 2h old: gh auth login</p>`) {
		t.Error("a failing job isn't noted")
	}
}

func TestFragmentAndAssets(t *testing.T) {
	s, _ := newServer(fixture())
	h := s.Handler()
	frag := get(t, h, "/home")
	if frag.Code != http.StatusOK || strings.Contains(frag.Body.String(), "<html") || !strings.Contains(frag.Body.String(), `class="stack" data-v="`) {
		t.Errorf("GET /home = %d, want the main fragment alone", frag.Code)
	}
	for path, typ := range map[string]string{"/static/app.css": "text/css", "/static/app.js": "javascript", "/static/icon.svg": "image/svg+xml"} {
		rec := get(t, h, path)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), typ) {
			t.Errorf("GET %s = %d %s", path, rec.Code, rec.Header().Get("Content-Type"))
		}
	}
	if rec := get(t, h, "/static/"); rec.Code != http.StatusNotFound {
		t.Errorf("GET /static/ = %d, want 404, not a file listing", rec.Code)
	}
	if rec := get(t, h, "/nope"); rec.Code != http.StatusNotFound {
		t.Errorf("GET /nope = %d, want 404", rec.Code)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7400/", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST / = %d, want 405: only /act takes a POST", rec.Code)
	}
}

func TestSecurityHeaders(t *testing.T) {
	s, _ := newServer(fixture())
	rec := get(t, s.Handler(), "/")
	for k, want := range map[string]string{
		"Content-Security-Policy": "script-src 'self'",
		"X-Content-Type-Options":  "nosniff",
		"X-Frame-Options":         "DENY",
		"Referrer-Policy":         "no-referrer",
	} {
		if !strings.Contains(rec.Header().Get(k), want) {
			t.Errorf("%s = %q, want %q in it", k, rec.Header().Get(k), want)
		}
	}
}

// A page on another site can resolve its own name to 127.0.0.1; its requests
// carry that name and are refused.
func TestForeignHostIsRefused(t *testing.T) {
	s, _ := newServer(fixture())
	h := s.Handler()
	for _, host := range []string{"evil.example", "evil.example:7400", "192.168.1.20:7400"} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "YOUR MOVE") {
			t.Errorf("Host %s = %d, want 403 with no page", host, rec.Code)
		}
	}
	for _, host := range []string{"127.0.0.1:7400", "localhost:7400", "[::1]:7400", "localhost"} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("Host %s = %d, want 200", host, rec.Code)
		}
	}
	s.AllowRemote = true
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Host = "192.168.1.20:7400"
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("with --allow-remote, Host 192.168.1.20 = %d, want 200", rec.Code)
	}
}

// The stream sends home's version on connect and again when the data
// changes; ages passing alone send nothing.
func TestEventsPushAChange(t *testing.T) {
	s, f := newServer(fixture())
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	s.Tick()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/events", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if ct := res.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("Content-Type = %q", ct)
	}
	events := make(chan string, 4)
	go func() {
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			if v, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
				events <- v
			}
		}
		close(events)
	}()
	next := func() string {
		select {
		case v, ok := <-events:
			if !ok {
				t.Fatal("stream ended")
			}
			return v
		case <-ctx.Done():
			t.Fatal("no event")
		}
		return ""
	}
	first := next()
	page := get(t, s.Handler(), "/").Body.String()
	if !strings.Contains(page, `data-v="`+first+`"`) {
		t.Fatalf("connect sent %q, not the page's version", first)
	}

	s.Now = func() time.Time { return now.Add(10 * time.Minute) }
	s.Tick()
	in := fixture()
	in.Queue.Waiting = in.Queue.Waiting[1:]
	f.set(in)
	s.Tick()
	second := next()
	if second == first {
		t.Fatalf("change sent the same version %q", second)
	}
	page = get(t, s.Handler(), "/home").Body.String()
	if !strings.Contains(page, `data-v="`+second+`"`) || strings.Contains(page, "Weekly release") {
		t.Errorf("after the change the fragment is at another version or still shows the old top ask")
	}
}

func TestServeStopsWithItsContext(t *testing.T) {
	s, _ := newServer(fixture())
	s.Every = time.Hour
	ln, err := Listen("127.0.0.1:0", false)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, ln) }()

	res, err := http.Get("http://" + ln.Addr().String() + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	_, _ = bufio.NewReader(res.Body).ReadString('\n')
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Serve = %v, want nil on shutdown", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Serve didn't stop with an event stream open")
	}
	_, _ = io.Copy(io.Discard, res.Body)
}

// The version follows what the page shows, not the clock: ages passing alone
// don't refresh an open page.
func TestVersionIgnoresAges(t *testing.T) {
	s, _ := newServer(fixture())
	_, before := s.view(now)
	_, after := s.view(now.Add(10 * time.Minute))
	if before != after {
		t.Errorf("version moved from %s to %s with only time passing", before, after)
	}
}

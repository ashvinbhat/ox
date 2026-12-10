package web

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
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
	s.Home = os.TempDir()
	return s, f
}

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7400"+path, nil))
	return rec
}

// Every link to GitHub opens a new tab without handing it this page.
func TestExternalLinksOpenSafely(t *testing.T) {
	s, _ := newServer(fixture())
	body := get(t, s.Handler(), "/").Body.String()
	links := regexp.MustCompile(`<a [^>]*href="https://github\.com[^"]*"[^>]*>`).FindAllString(body, -1)
	if len(links) < 3 {
		t.Fatalf("found %d GitHub links, want the Merge's, the Start's and the PR runs'", len(links))
	}
	for _, a := range links {
		if !strings.Contains(a, `target="_blank"`) || !strings.Contains(a, `rel="noopener noreferrer"`) {
			t.Errorf("link %s doesn't open a new tab with rel=noopener noreferrer", a)
		}
	}
}

// A card's link and thread come from whoever raised it: only an https page
// or a real thread id reaches the page as a link.
func TestUnsafeLinksNeverReachThePage(t *testing.T) {
	for u, want := range map[string]string{
		"https://github.com/ashvinbhat/ox/pull/64": "https://github.com/ashvinbhat/ox/pull/64",
		"/thread/local_abc-123":                    "/thread/local_abc-123",
		"javascript:alert(1)":                      "#",
		"http://example.com":                       "#",
		"/thread/..%2Fchats":                       "#",
		"/thread/local_a/b":                        "#",
		"//example.com":                            "#",
	} {
		if got := string(href(u)); got != want {
			t.Errorf("href(%q) = %q, want %q", u, got, want)
		}
	}
	in := fixture()
	in.Cards = []cards.Card{{ID: "c1", Kind: cards.Merge, State: cards.Open, Question: "Merge ox#64?", Goal: "pr:ox#64", Link: "javascript:alert(1)", Thread: `local_x"><b>`, Created: now}}
	body := get(t, newServerHandler(in), "/").Body.String()
	if strings.Contains(body, "javascript:") || strings.Contains(body, `href="/thread/local_x`) {
		t.Errorf("Today links a card's unsafe link or thread:\n%s", body)
	}
}

func newServerHandler(in Inputs) http.Handler {
	s, _ := newServer(in)
	return s.Handler()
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
		t.Errorf("POST / = %d, want 405: a card's change has its own path", rec.Code)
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

// The stream sends Today's version on connect and again when the data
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
	in.Cards = slices.DeleteFunc(in.Cards, func(c cards.Card) bool { return c.ID == "c2" })
	f.set(in)
	s.Tick()
	second := next()
	if second == first {
		t.Fatalf("change sent the same version %q", second)
	}
	page = get(t, s.Handler(), "/home").Body.String()
	if !strings.Contains(page, `data-v="`+second+`"`) || strings.Contains(page, sendText) {
		t.Errorf("after the change the fragment is at another version or still shows the old top card")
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

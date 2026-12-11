package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ashvinbhat/ox/internal/drover"
	"github.com/ashvinbhat/ox/internal/engine"
	"github.com/ashvinbhat/ox/internal/levels"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

var pages = template.Must(template.New("").Funcs(template.FuncMap{"href": href, "md": markdown, "sideLine": sideLine, "short": short, "cardIn": cardIn,
	"offIn": offIn, "rstepsIn": rstepsIn, "sideGoalsIn": sideGoalsIn, "zoneWords": func(h levels.Hours) string { return h.ZoneWords() }}).ParseFS(templateFS, "templates/*.html"))

// href lets a link through to the page only when home makes links like it:
// https pages, chats' and threads' pages on this server; anything else
// becomes "#".
func href(u string) template.URL {
	if !isLink(u) {
		return "#"
	}
	return template.URL(u)
}

// Every is how often the server reloads the data and tells open pages when
// it changed.
const Every = 20 * time.Second

// keepAlive is how often an idle event stream gets a comment line, so a
// closed tab is noticed and its stream ends.
const keepAlive = 25 * time.Second

// csp lets the page load its own script and styles plus Google Fonts, and
// nothing else: no inline script, no framing.
const csp = "default-src 'self'; script-src 'self'; style-src 'self' https://fonts.googleapis.com; " +
	"font-src https://fonts.gstatic.com; img-src 'self'; connect-src 'self'; " +
	"base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// Server serves Today. Load is called for every check for changes; Refresh,
// when set, starts the PR state refresh if it's due. OxHome is where the
// cards and tracks.yaml are: answering a card and + New track write there.
// Chats, when set, runs Drover chats: their pages, the docked Drover chat,
// and the answers that go back to a chat. Desktop, when set, opens desktop
// threads in ox: their pages, and with Chats a reply that continues one.
type Server struct {
	Load        func(now time.Time) Inputs
	Refresh     func(now time.Time)
	OxHome      string
	Now         func() time.Time
	Every       time.Duration
	AllowRemote bool
	Chats       *drover.Manager
	OpenFile    func(path string) error // opens a file in his editor; nil means open -t
	OpenApp     func(name string) error // opens a Mac app for a Do card; nil means open -a
	Desktop     *ThreadSource
	// Home is his home folder, for ~ in an opened step's paths; empty
	// means the real one.
	Home string
	// Engine, when set, runs goals: the buttons on goals' and runs' pages,
	// the off switch, and his answers to the engine's cards.
	Engine *engine.Engine
	// ClosePR closes a run's PR and deletes its branch, on his Discard
	// only; nil means Discard says it can't here. The engine never closes
	// a PR.
	ClosePR func(ctx context.Context, url string) error

	logCache

	mu    sync.Mutex
	ver   string
	last  *shot // the last build, for the side list, ⌘K and the pages
	subs  map[chan string]struct{}
	nudge *time.Timer

	deliverMu     sync.Mutex
	deliverLogged map[string]bool

	tokenOnce sync.Once
	token     string
}

// New returns a server over load, checking for changes every Every.
func New(load func(now time.Time) Inputs) *Server {
	return &Server{Load: load, Now: time.Now, Every: Every}
}

// Handler routes the page, its fragment, the event stream and the assets,
// behind the guards.
func (s *Server) Handler() http.Handler { return s.guard(s.routes()) }

// routes is every route ox serve answers.
func (s *Server) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.page)
	mux.HandleFunc("GET /home", s.fragment)
	mux.HandleFunc("GET /dock", s.dockFragment)
	mux.HandleFunc("GET /events", s.events)
	mux.HandleFunc("GET /jump", s.jump)
	mux.HandleFunc("GET /side", s.sideFragment)
	s.pageRoutes(mux)
	s.levelRoutes(mux)
	s.goalRoutes(mux)
	s.cardRoutes(mux)
	s.stepRoutes(mux)
	if s.Chats != nil {
		s.chatRoutes(mux)
		s.droverRoutes(mux)
	}
	if s.Desktop != nil {
		s.threadRoutes(mux)
	}
	files := http.FileServerFS(staticFS)
	mux.HandleFunc("GET /static/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		files.ServeHTTP(w, r)
	})
	return mux
}

// Serve answers on ln until ctx ends, checking for changes in the background.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		// Event streams end with ctx, so Shutdown doesn't wait on them.
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	go s.Watch(ctx)
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shut); err != nil {
		return err
	}
	if err := <-errc; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Watch starts the PR refresh when due, reloads, and tells open pages when
// home changed, every s.Every until ctx ends.
func (s *Server) Watch(ctx context.Context) {
	go s.watchQueued(ctx.Done())
	t := time.NewTicker(s.Every)
	defer t.Stop()
	for {
		s.Tick()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Changed tells open home pages soon that a chat moved, without waiting for
// the next round. Calls close together make one update.
func (s *Server) Changed() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nudge != nil {
		return
	}
	s.nudge = time.AfterFunc(300*time.Millisecond, func() {
		s.mu.Lock()
		s.nudge = nil
		s.mu.Unlock()
		_, ver := s.view(s.Now())
		s.publish(ver)
	})
}

// Tick is one round of Watch: the refresh, a rebuild, and any answer that
// hasn't reached its asker yet.
func (s *Server) Tick() {
	now := s.Now()
	if s.Refresh != nil {
		s.Refresh(now)
	}
	_, ver := s.view(now)
	s.publish(ver)
	s.DeliverPending(now)
}

// guard refuses requests addressed to another host name and sets the
// security headers every response carries.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.AllowRemote && !loopbackHost(r.Host) {
			http.Error(w, "ox serve answers on localhost only", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

// pageData is what the page template renders: the side list, then one of
// Today (with the Drover dock), the archive, levels, connections, a crew
// run, a goal or a goal's run. Token goes in the page's head for the
// script to send with each action.
type pageData struct {
	Page        string // today, archive, levels, connections, run, goal or goalrun
	Title       string
	Token       string
	Ver         string
	Side        sideData
	Today       *Today
	Dock        *dockData
	Chats       bool
	Archive     *archiveData
	Levels      *levelsData
	Connections []Connection
	Run         *runData
	Goal        *goalData
	GoalRun     *runPageData
}

// pageData starts a page: its title, the side list marking here.
func (s *Server) pageData(sh shot, title, here string) pageData {
	return pageData{Title: title, Token: s.csrf(), Ver: sh.ver, Side: sideData{Side: sh.side, Here: here, Ver: sh.ver}, Chats: s.Chats != nil}
}

// trackOf is the track ?track= names, or "" for all of Today.
func trackOf(r *http.Request, in Inputs) string {
	t := r.URL.Query().Get("track")
	for _, tr := range in.Tracks {
		if tr.Label == t {
			return t
		}
	}
	return ""
}

func (s *Server) page(w http.ResponseWriter, r *http.Request) {
	now := s.Now()
	sh := s.build(now)
	track := trackOf(r, sh.in)
	t := BuildToday(sh.in, track, now)
	here := "/"
	title := "Today"
	if track != "" {
		here, title = trackURL(track), t.TrackName
	}
	d := s.pageData(sh, title, here)
	d.Page, d.Today = "today", &t
	d.Dock = s.dock(sh, now, track)
	s.render(w, "page", d)
}

// fragment is Today's main column, for the script to swap in.
func (s *Server) fragment(w http.ResponseWriter, r *http.Request) {
	now := s.Now()
	sh := s.cached(now)
	t := BuildToday(sh.in, trackOf(r, sh.in), now)
	d := s.pageData(sh, "Today", "")
	d.Today = &t
	s.render(w, "today", d)
}

func (s *Server) render(w http.ResponseWriter, name string, data any) {
	var buf bytes.Buffer
	if err := pages.ExecuteTemplate(&buf, name, data); err != nil {
		log.Printf("ox serve: render %s: %v", name, err)
		http.Error(w, "render failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = buf.WriteTo(w)
}

// shot is one build of what the pages show: Today unfiltered, the side
// list, what they were built from, and their version.
type shot struct {
	today Today
	side  Side
	in    Inputs
	ver   string
}

// view builds Today and its version: a hash of what Today and the side
// list show, ages aside, so a page refreshes only when something on it
// changed.
func (s *Server) view(now time.Time) (Today, string) {
	sh := s.build(now)
	return sh.today, sh.ver
}

func (s *Server) build(now time.Time) shot {
	in := s.inputs(now)
	t := BuildToday(in, "", now)
	sh := shot{today: t, side: BuildSide(t, in.Tracks), in: in}
	b, _ := json.Marshal(struct {
		Today Today
		Side  Side
		Goals any
		Live  map[string]engine.Live
	}{sh.today, sh.side, in.Goals, in.Live})
	sum := sha256.Sum256(b)
	sh.ver = hex.EncodeToString(sum[:8])
	s.mu.Lock()
	s.last = &sh
	s.mu.Unlock()
	return sh
}

// cached is the last build, or a new one if there's none yet. Building
// reads every thread file, so moving between pages draws from this; the
// version stream says when it's out of date.
func (s *Server) cached(now time.Time) shot {
	s.mu.Lock()
	last := s.last
	s.mu.Unlock()
	if last != nil {
		return *last
	}
	return s.build(now)
}

// inputs is what Today is built from: the loaded data and the chats.
func (s *Server) inputs(now time.Time) Inputs {
	in := s.Load(now)
	if s.Engine != nil {
		in.Live = s.Engine.Working()
		in.Engine = true
	}
	if s.Chats != nil {
		in.Chats = chatSummaries(s.Chats, now)
		in.Drover = true
	}
	return in
}

// version is Today's version now, for a page's first version event.
func (s *Server) version() string {
	s.mu.Lock()
	ver := s.ver
	s.mu.Unlock()
	if ver == "" {
		ver = s.cached(s.Now()).ver
	}
	return ver
}

// jump answers ⌘K: what matches ?q=, best first, each with where Enter
// goes.
func (s *Server) jump(w http.ResponseWriter, r *http.Request) {
	now := s.Now()
	sh := s.cached(now)
	var metas []drover.Meta
	if s.Chats != nil {
		metas, _ = s.Chats.Store().List()
	}
	q := r.URL.Query().Get("q")
	if len(q) > 200 {
		q = q[:200]
	}
	out := rankJumps(jumps(sh.today, sh.in, metas), q, jumpMax)
	writeJSON(w, map[string]any{"results": out})
}

// events streams the version of home: once on connect, then on each change.
// The page fetches the fragment when the version differs from its own.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	ch := s.subscribe()
	defer s.unsubscribe(ch)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	send := func(ver string) bool {
		_, err := fmt.Fprintf(w, "event: version\ndata: %s\n\n", ver)
		fl.Flush()
		return err == nil
	}
	s.mu.Lock()
	ver := s.ver
	s.mu.Unlock()
	if ver == "" {
		_, ver = s.view(s.Now())
	}
	if !send(ver) {
		return
	}
	ping := time.NewTicker(keepAlive)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ver := <-ch:
			if !send(ver) {
				return
			}
		case <-ping.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			fl.Flush()
		}
	}
}

func (s *Server) subscribe() chan string {
	ch := make(chan string, 1)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.subs == nil {
		s.subs = map[chan string]struct{}{}
	}
	s.subs[ch] = struct{}{}
	return ch
}

func (s *Server) unsubscribe(ch chan string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.subs, ch)
}

// publish sends a new version to every stream. A stream that hasn't taken
// the last one gets this one instead: only the latest matters.
func (s *Server) publish(ver string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ver == s.ver {
		return
	}
	s.ver = ver
	for ch := range s.subs {
		select {
		case <-ch:
		default:
		}
		ch <- ver
	}
}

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

	"github.com/ashvinbhat/ox/internal/asks"
	"github.com/ashvinbhat/ox/internal/drover"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

var pages = template.Must(template.New("").Funcs(template.FuncMap{"href": href, "md": markdown, "railLine": railLine}).ParseFS(templateFS, "templates/*.html"))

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

// Server serves home. Load is called for every page and every check for
// changes; Refresh, when set, starts the PR state refresh if it's due; Act,
// when set, snoozes or drops an ask, or undoes either. Chats, when set, runs
// Drover chats: their pages, home's New chat and Drover box, and Talk to
// Drover on each ask. Desktop, when set, opens desktop threads in ox: their
// pages, and with Chats a reply that continues one.
type Server struct {
	Load        func(now time.Time) Inputs
	Refresh     func(now time.Time)
	Act         func(do, id, reason string, now time.Time) error
	Now         func() time.Time
	Every       time.Duration
	AllowRemote bool
	Chats       *drover.Manager
	OpenFile    func(path string) error // opens a file in his editor; nil means open -t
	Desktop     *ThreadSource

	logCache

	mu    sync.Mutex
	ver   string
	last  *shot // the last build, for checking an action and drawing the rail
	subs  map[chan string]struct{}
	nudge *time.Timer

	tokenOnce sync.Once
	token     string
}

// New returns a server over load, checking for changes every Every.
func New(load func(now time.Time) Inputs) *Server {
	return &Server{Load: load, Now: time.Now, Every: Every}
}

// Handler routes the page, its fragment, the event stream and the assets.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.page)
	mux.HandleFunc("GET /home", s.fragment)
	mux.HandleFunc("GET /events", s.events)
	mux.HandleFunc("GET /jump", s.jump)
	mux.HandleFunc("GET /rail", s.railFragment)
	if s.Chats != nil {
		s.chatRoutes(mux)
	}
	if s.Desktop != nil {
		s.threadRoutes(mux)
	}
	mux.HandleFunc("POST /act", s.mutating(s.act))
	files := http.FileServerFS(staticFS)
	mux.HandleFunc("GET /static/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		files.ServeHTTP(w, r)
	})
	return s.guard(mux)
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

// Tick is one round of Watch.
func (s *Server) Tick() {
	now := s.Now()
	if s.Refresh != nil {
		s.Refresh(now)
	}
	_, ver := s.view(now)
	s.publish(ver)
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

// pageData is what the templates render. Token goes in the page's head for
// the script to send with each action. Chats turns on New chat, the Drover
// box and Talk to Drover.
type pageData struct {
	Home  Home
	Ver   string
	Token string
	Chats bool
}

func (s *Server) page(w http.ResponseWriter, r *http.Request) {
	h, ver := s.view(s.Now())
	s.render(w, "page", pageData{Home: h, Ver: ver, Token: s.csrf(), Chats: s.Chats != nil})
}

// actMax bounds an action's body.
const actMax = 4 << 10

type actRequest struct {
	ID     string `json:"id"`
	Do     string `json:"do"`
	Reason string `json:"reason"`
}

// act snoozes or drops an ask shown on home, or undoes that; mutating has
// checked the request came from home. A snooze or drop must be one the item
// offers.
func (s *Server) act(w http.ResponseWriter, r *http.Request) {
	if s.Act == nil {
		http.NotFound(w, r)
		return
	}
	var req actRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, actMax)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if !asks.ValidID(req.ID) {
		http.Error(w, "unknown ask", http.StatusBadRequest)
		return
	}
	now := s.Now()
	switch req.Do {
	case asks.DoSnooze, asks.DoDrop:
		if !offers(s.shown(now), req.ID, req.Do) {
			http.Error(w, "that ask isn't on home any more", http.StatusConflict)
			return
		}
	case asks.DoUnsnooze, asks.DoUndrop:
	default:
		http.Error(w, "unknown action", http.StatusBadRequest)
		return
	}
	if err := s.Act(req.Do, req.ID, req.Reason, now); err != nil {
		log.Printf("ox serve: %s %s: %v", req.Do, req.ID, err)
		http.Error(w, "couldn't save that", http.StatusInternalServerError)
		return
	}
	_, ver := s.view(now)
	s.publish(ver)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]string{"ver": ver})
}

// offers says whether an item on home offers the action.
func offers(h Home, id, do string) bool {
	has := func(acts []Action) bool {
		for _, a := range acts {
			if a.Do == do {
				return true
			}
		}
		return false
	}
	if h.Top != nil && h.Top.ID == id && has(h.Top.Actions) {
		return true
	}
	for _, it := range h.Also {
		if it.ID == id && has(it.Actions) {
			return true
		}
	}
	for _, d := range h.Done {
		if d.ID == id && has(d.Actions) {
			return true
		}
	}
	return false
}

// fragment is the part of the page that changes, for the script to swap in.
func (s *Server) fragment(w http.ResponseWriter, r *http.Request) {
	h, ver := s.view(s.Now())
	s.render(w, "main", pageData{Home: h, Ver: ver, Token: s.csrf(), Chats: s.Chats != nil})
}

func (s *Server) render(w http.ResponseWriter, name string, data pageData) {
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

// shot is one build of what the pages show: home, the rail beside each
// chat, the threads ⌘K searches, and their version.
type shot struct {
	home    Home
	rail    Rail
	threads []Thread
	ver     string
}

// view builds home and its version: a hash of what home and the rail show,
// ages aside, so a page refreshes only when something on it changed.
func (s *Server) view(now time.Time) (Home, string) {
	sh := s.build(now)
	return sh.home, sh.ver
}

func (s *Server) build(now time.Time) shot {
	in := s.inputs(now)
	h := BuildHome(in, now)
	sh := shot{home: h, rail: BuildRail(h, in), threads: in.Threads}
	b, _ := json.Marshal(struct {
		Home Home
		Rail Rail
	}{sh.home, sh.rail})
	sum := sha256.Sum256(b)
	sh.ver = hex.EncodeToString(sum[:8])
	s.mu.Lock()
	s.last = &sh
	s.mu.Unlock()
	return sh
}

// cached is the last build, or a new one if there's none yet. Building
// reads every thread file, so moving between chats draws from this; the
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

// inputs is what home is built from: the loaded data and the chats.
func (s *Server) inputs(now time.Time) Inputs {
	in := s.Load(now)
	if s.Chats != nil {
		in.Chats = chatSummaries(s.Chats, now)
		in.Drover = true
	}
	return in
}

// version is home's version now, for a page's first version event.
func (s *Server) version() string {
	s.mu.Lock()
	ver := s.ver
	s.mu.Unlock()
	if ver == "" {
		ver = s.cached(s.Now()).ver
	}
	return ver
}

// shown is the home view last built, which the page acting on it came from.
// Building one reads every thread file, so an action checks this one.
func (s *Server) shown(now time.Time) Home { return s.cached(now).home }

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
	out := rankJumps(jumps(sh.home, sh.threads, metas), q, jumpMax)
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

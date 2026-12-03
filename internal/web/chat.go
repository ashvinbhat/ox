package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/ashvinbhat/ox/internal/drover"
)

// chatData is what the chat page renders, the rail beside it included.
type chatData struct {
	Token    string
	ID       string
	Title    string
	Draft    string
	State    drover.State
	Ask      *drover.Ask
	AskTone  string
	Blocks   []drover.Block
	Settings string // Drover's settings file, ~ for home
	// A desktop thread's page: its id and history, above the chat that
	// continues it once he has replied.
	ThreadID string
	Thread   *threadData
	Rail     railData
}

// chatRoutes adds the chat pages, their actions and the permit tool's MCP
// endpoint. The endpoint answers only a running chat's own claude, by its
// token; it isn't a page, so it takes no page token.
func (s *Server) chatRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /chats/new", s.newChat)
	mux.HandleFunc("GET /chats/{id}", s.chatPage)
	mux.HandleFunc("GET /chats/{id}/events", s.chatEvents)
	mux.HandleFunc("POST /chats", s.mutating(s.createChat))
	mux.HandleFunc("POST /chats/{id}/{action}", s.mutating(s.chatAction))
	mux.HandleFunc("POST /chats/{id}/permits/{card}", s.mutating(s.decide))
	mux.HandleFunc("POST /drover/settings/open", s.mutating(s.openSettings))
	mux.Handle("/drover/mcp", s.Chats.PermitHandler())
}

// openSettings opens Drover's settings file in his editor, writing the
// defaults first if it isn't there yet.
func (s *Server) openSettings(w http.ResponseWriter, r *http.Request) {
	path := s.Chats.SettingsPath()
	if _, err := drover.EnsureSettings(path); err != nil {
		http.Error(w, "Couldn't make Drover's settings file: "+err.Error(), http.StatusInternalServerError)
		return
	}
	open := s.OpenFile
	if open == nil {
		open = openInEditor
	}
	if err := open(path); err != nil {
		http.Error(w, fmt.Sprintf("Couldn't open %s: %v. Open it in your editor yourself.", tilde(path), err), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// openInEditor opens a file in the Mac's text editor, or the desktop's
// default app elsewhere.
func openInEditor(path string) error {
	if runtime.GOOS == "darwin" {
		return exec.Command("open", "-t", path).Run()
	}
	return exec.Command("xdg-open", path).Run()
}

// tilde writes a path under his home with ~.
func tilde(path string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return path
	}
	if rest, ok := strings.CutPrefix(path, home+string(filepath.Separator)); ok {
		return "~/" + rest
	}
	return path
}

func (s *Server) newChat(w http.ResponseWriter, r *http.Request) {
	s.renderChat(w, chatData{Token: s.csrf(), State: drover.StateYours, Settings: tilde(s.Chats.SettingsPath()), Rail: s.rail("/chats/new")})
}

// rail is the rail as last built, marking the line that opens here, the
// page he's on.
func (s *Server) rail(here string) railData {
	sh := s.cached(s.Now())
	return railData{Rail: sh.rail, Here: here, Ver: sh.ver}
}

// railFragment is the rail's lists, for a page to swap in when home's
// version moves. ?here= is the page's path, to mark its line.
func (s *Server) railFragment(w http.ResponseWriter, r *http.Request) {
	here := r.URL.Query().Get("here")
	if !isLink(here) {
		here = ""
	}
	d := s.rail(here)
	var buf bytes.Buffer
	if err := pages.ExecuteTemplate(&buf, "rail", d); err != nil {
		log.Printf("ox serve: render rail: %v", err)
		http.Error(w, "render failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("X-Ox-Version", d.Ver)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = buf.WriteTo(w)
}

func (s *Server) chatPage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	meta, err := s.Chats.Store().Get(id)
	if err != nil {
		http.Error(w, "There's no such chat. Home lists the open ones: /", http.StatusNotFound)
		return
	}
	if meta.Thread != "" && s.Desktop != nil {
		// A thread's chat shows on the thread's page, under its history.
		http.Redirect(w, r, threadURL(meta.Thread), http.StatusSeeOther)
		return
	}
	evs, _ := s.Chats.Store().Events(id)
	d := chatData{Token: s.csrf(), ID: meta.ID, Title: meta.Title, Draft: meta.Draft, State: meta.State, Ask: meta.Ask, Blocks: drover.Blocks(evs, meta.State), Settings: tilde(s.Chats.SettingsPath()), Rail: s.rail("/chats/" + meta.ID)}
	if meta.Ask != nil {
		d.AskTone = tones[meta.Ask.Kind]
		if d.AskTone == "" {
			d.AskTone = toneGrey
		}
	}
	s.renderChat(w, d)
}

func (s *Server) renderChat(w http.ResponseWriter, d chatData) {
	var buf bytes.Buffer
	if err := pages.ExecuteTemplate(&buf, "chat", d); err != nil {
		log.Printf("ox serve: render chat: %v", err)
		http.Error(w, "render failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = buf.WriteTo(w)
}

// chatEvents streams a chat: every block on connect, then each block whose
// HTML changed, and the chat's state when it changes. The page swaps
// blocks in by id, so a reconnect just redraws. Home's version rides along,
// so the rail beside the chat stays current on the same stream.
func (s *Server) chatEvents(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := s.Chats.Store().Get(id); err != nil {
		http.NotFound(w, r)
		return
	}
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	changed, cancel := s.Chats.Subscribe(id)
	defer cancel()
	versions := s.subscribe()
	defer s.unsubscribe(versions)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")

	sent := map[string]string{}
	lastState := ""
	send := func(event string, v any) error {
		b, _ := json.Marshal(v)
		_, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		return err
	}
	push := func() error {
		meta, err := s.Chats.Store().Get(id)
		if err != nil {
			return err
		}
		evs, err := s.Chats.Store().Events(id)
		if err != nil {
			return err
		}
		for _, b := range drover.View(evs, meta.State, s.Chats.Draft(id)) {
			var buf bytes.Buffer
			if err := pages.ExecuteTemplate(&buf, "block", b); err != nil {
				return err
			}
			if sent[b.ID] == buf.String() {
				continue
			}
			sent[b.ID] = buf.String()
			if err := send("block", map[string]string{"id": b.ID, "html": buf.String()}); err != nil {
				return err
			}
		}
		state := string(meta.State)
		if state != lastState {
			lastState = state
			if err := send("state", map[string]string{"state": state, "title": meta.Title}); err != nil {
				return err
			}
		}
		fl.Flush()
		return nil
	}
	if push() != nil {
		return
	}
	if send("version", s.version()) != nil {
		return
	}
	fl.Flush()
	ping := time.NewTicker(keepAlive)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-changed:
			if push() != nil {
				return
			}
			// While Drover writes, changes come many times a second:
			// draw at most every so often, the latest each time.
			select {
			case <-r.Context().Done():
				return
			case <-time.After(150 * time.Millisecond):
			}
		case ver := <-versions:
			if send("version", ver) != nil {
				return
			}
			fl.Flush()
		case <-ping.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			fl.Flush()
		}
	}
}

// createChat starts a chat with his first message, or opens one about an
// ask from home, its input box holding a first line he can send or change.
func (s *Server) createChat(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Text string `json:"text"`
		Ask  string `json:"ask"`
	}
	if err := readJSON(r, &in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var meta drover.Meta
	var err error
	switch {
	case in.Ask != "":
		ask, ok := s.findAsk(in.Ask)
		if !ok {
			http.Error(w, "That ask isn't on home any more. Reload home.", http.StatusNotFound)
			return
		}
		meta, err = s.Chats.Open(ask, "Help me with this.")
	case strings.TrimSpace(in.Text) != "":
		meta, err = s.Chats.Start(in.Text, nil)
	default:
		http.Error(w, "Write something for Drover first.", http.StatusBadRequest)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"id": meta.ID, "url": "/chats/" + meta.ID})
}

// findAsk is an ask on home now, as a chat carries it.
func (s *Server) findAsk(id string) (drover.Ask, bool) {
	now := s.Now()
	in := s.inputs(now)
	h := BuildHome(in, now)
	var items []Item
	if h.Top != nil {
		items = append(items, *h.Top)
	}
	items = append(items, h.Also...)
	for _, it := range items {
		if it.ID != id || !talks(it) {
			continue
		}
		a := drover.Ask{ID: it.ID, Kind: it.Kind, Text: it.Text, Where: it.Where, Thread: it.Thread, Link: it.Link}
		if it.Quote != "" {
			a.Facts = append(a.Facts, "Text to send: "+it.Quote)
		}
		a.Facts = append(a.Facts, it.Waited)
		for _, l := range it.Peek {
			a.Facts = append(a.Facts, l.Text)
		}
		return a, true
	}
	return drover.Ask{}, false
}

// talks says whether home offers Talk to Drover on an item: every ask does
// while chats run, a chat itself doesn't.
func talks(it Item) bool {
	for _, a := range it.Actions {
		if a.Talk == it.ID {
			return true
		}
	}
	return false
}

// chatAction is one of the chat's buttons: send, stop, close, reopen,
// retry or continue.
func (s *Server) chatAction(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var err error
	switch r.PathValue("action") {
	case "send":
		var in struct {
			Text string `json:"text"`
		}
		if err := readJSON(r, &in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		err = s.Chats.Send(id, in.Text)
	case "stop":
		err = s.Chats.Stop(id)
	case "close":
		err = s.Chats.Close(id)
	case "reopen":
		err = s.Chats.Reopen(id)
	case "retry":
		err = s.Chats.Retry(id)
	case "continue":
		err = s.Chats.Send(id, "Continue where you left off.")
	default:
		http.NotFound(w, r)
		return
	}
	answerErr(w, err)
}

// decide answers a permission card.
func (s *Server) decide(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Decision string `json:"decision"`
	}
	if err := readJSON(r, &in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	answerErr(w, s.Chats.Decide(r.PathValue("id"), r.PathValue("card"), in.Decision))
}

func answerErr(w http.ResponseWriter, err error) {
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, drover.ErrBusy), errors.Is(err, drover.ErrGone):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, os.ErrNotExist):
		http.Error(w, "There's no such chat.", http.StatusNotFound)
	default:
		http.Error(w, err.Error(), http.StatusBadRequest)
	}
}

func readJSON(r *http.Request, v any) error {
	body, err := io.ReadAll(io.LimitReader(r.Body, 256<<10))
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	if err := json.Unmarshal(body, v); err != nil {
		return errors.New("the request isn't JSON")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

// chatSummaries are the chats home shows: open ones, and those closed today.
func chatSummaries(m *drover.Manager, now time.Time) []drover.Summary {
	metas, _ := m.Store().List()
	y, mo, d := now.Date()
	start := time.Date(y, mo, d, 0, 0, 0, 0, now.Location())
	var out []drover.Summary
	for _, meta := range metas {
		if meta.State == drover.StateClosed && meta.Closed.Before(start) {
			continue
		}
		evs, _ := m.Store().Events(meta.ID)
		out = append(out, drover.Summarize(meta, evs))
	}
	drover.SortRecent(out)
	return out
}

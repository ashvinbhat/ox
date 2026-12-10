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
	Side     sideData
	// RunURL is the run he flies in this chat: its page, where he hands it
	// back to autopilot.
	RunURL string
	// Steer: he can write while the chat works or a card waits, every
	// chat. Queued is what he held for the end of the turn. Plan is the
	// plan pinned on top.
	Steer  bool
	Queued string
	Plan   planPin
	// Copies link a thread's ox copies: Earlier is the copy a fresh one
	// took over from, shown on the thread's page; Later the thread's page,
	// shown on that earlier copy's own page.
	Earlier string
	Later   string
	// Fresh: the chat starts fresh each morning and on New chat (Drover's
	// own and each track's); CanFresh, it has something to start from.
	// Track is the track whose chat this is.
	Fresh     bool
	CanFresh  bool
	Track     string
	TrackName string
}

// chatRoutes adds the chat pages, their actions and the permit tool's MCP
// endpoint. The endpoint answers only a running chat's own claude, by its
// token; it isn't a page, so it takes no page token.
func (s *Server) chatRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /chats/new", s.newChat)
	mux.HandleFunc("GET /chats/{id}", s.chatPage)
	mux.HandleFunc("GET /chats/{id}/events", s.chatEvents)
	mux.HandleFunc("GET /chats/{id}/past/{stamp}", s.pastPage)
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
	s.renderChat(w, chatData{Token: s.csrf(), State: drover.StateYours, Settings: tilde(s.Chats.SettingsPath()), Side: s.side("/chats/new"), Steer: true, Plan: planPin{ID: "plan"}})
}

// side is the side list as last built, marking the line that opens here,
// the page he's on.
func (s *Server) side(here string) sideData {
	sh := s.cached(s.Now())
	return sideData{Side: sh.side, Here: here, Ver: sh.ver}
}

// sideFragment is the side list's lines, for a page to swap in when
// Today's version moves. ?here= is the page's path, to mark its line.
func (s *Server) sideFragment(w http.ResponseWriter, r *http.Request) {
	here := r.URL.Query().Get("here")
	if !isLink(here) {
		here = ""
	}
	d := s.side(here)
	var buf bytes.Buffer
	if err := pages.ExecuteTemplate(&buf, "sidelines", d); err != nil {
		log.Printf("ox serve: render the side list: %v", err)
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
		http.Error(w, "There's no such chat. Today lists the open ones: /", http.StatusNotFound)
		return
	}
	if meta.Thread != "" && meta.Next == "" && s.Desktop != nil {
		// A thread's chat shows on the thread's page, under its history.
		http.Redirect(w, r, threadURL(meta.Thread), http.StatusSeeOther)
		return
	}
	evs, _ := s.Chats.Store().Events(id)
	d := chatData{Token: s.csrf(), ID: meta.ID, Title: meta.Title, Draft: meta.Draft, State: meta.State, Ask: meta.Ask, Blocks: drover.Blocks(evs, meta.State), Settings: tilde(s.Chats.SettingsPath()), Side: s.side("/chats/" + meta.ID), RunURL: runURL(meta.Run),
		Steer: true, Plan: pinOf("plan", meta.Plan), Fresh: drover.Rolls(meta), Track: meta.OnTrack(), TrackName: s.trackName(meta.OnTrack())}
	for _, ev := range evs {
		d.CanFresh = d.CanFresh || ev.Kind == drover.KindYou
	}
	if meta.Next != "" {
		d.Later = threadURL(meta.Thread)
	}
	if d.Steer {
		d.Queued = meta.Queued
	}
	s.fillRaised(d.Blocks)
	stepLinks(d.Blocks, "/chats/"+meta.ID)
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
	lastPin := ""
	fresh := ""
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
		// The chat started fresh: the page drops the session before, and
		// gets every block of the new one.
		if f := meta.Fresh.String(); f != fresh {
			if fresh != "" {
				if err := send("reset", map[string]string{}); err != nil {
					return err
				}
				clear(sent)
			}
			fresh = f
		}
		blocks := drover.View(evs, meta.State, s.Chats.Draft(id))
		s.fillRaised(blocks)
		stepLinks(blocks, "/chats/"+id)
		for _, b := range blocks {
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
		pin, err := renderPin(pinOf("plan", meta.Plan))
		if err != nil {
			return err
		}
		if pin != lastPin {
			lastPin = pin
			if err := send("plan", map[string]string{"html": pin}); err != nil {
				return err
			}
		}
		queued := meta.Queued
		state := string(meta.State) + "\x00" + queued + "\x00" + meta.Title
		if state != lastState {
			lastState = state
			if err := send("state", map[string]string{"state": string(meta.State), "title": meta.Title, "queued": queued}); err != nil {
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
			// A card raised here may have been answered on Today.
			if push() != nil {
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

// createChat starts a chat with his first message.
func (s *Server) createChat(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Text string `json:"text"`
	}
	if err := readJSON(r, &in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(in.Text) == "" {
		http.Error(w, "Write something for Drover first.", http.StatusBadRequest)
		return
	}
	meta, err := s.Chats.Start(in.Text, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"id": meta.ID, "url": "/chats/" + meta.ID})
}

// chatAction is one of the chat's buttons: send (while Drover works, it
// reads it before its next step, or after the turn), unqueue, stop,
// close, reopen, retry or continue.
func (s *Server) chatAction(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var err error
	switch r.PathValue("action") {
	case "send":
		var in struct {
			Text  string `json:"text"`
			After bool   `json:"after"`
		}
		if err := readJSON(r, &in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		how := drover.HowNow
		if in.After {
			how = drover.HowAfter
		}
		context := ""
		if stopWords(in.Text) && s.Engine != nil {
			if err := s.Engine.StopEverything("drover"); err != nil {
				http.Error(w, "Couldn't stop everything: "+err.Error(), http.StatusInternalServerError)
				return
			}
			s.Changed()
			context = stopContext
		}
		err = s.Chats.Tell(id, in.Text, context, how)
	case "unqueue":
		err = s.Chats.Unqueue(id)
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
	case "fresh":
		_, err = s.Chats.NewChat(id)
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

// chatSummaries are the chats Today shows: open ones, and those closed today.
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

// pastData is a chat's past session, read-only.
type pastData struct {
	Token  string
	Title  string
	Why    string
	Back   string
	Blocks []drover.Block
	Side   sideData
}

// pastPage is a session a chat started fresh from, as it ended: read-only,
// with the way back to the chat. Its cards still answer from here.
func (s *Server) pastPage(w http.ResponseWriter, r *http.Request) {
	id, stamp := r.PathValue("id"), r.PathValue("stamp")
	p, err := s.Chats.Store().Past(id, stamp)
	if err != nil {
		http.Error(w, "There's no such session. Archive lists them: /archive", http.StatusNotFound)
		return
	}
	evs, _ := s.Chats.Store().PastEvents(id, stamp)
	blocks := drover.Blocks(evs, drover.StateYours)
	s.fillRaised(blocks)
	stepLinks(blocks, "/chats/"+id+"/past/"+stamp)
	// A past session only reads: its ✓ lines lose Undo and the cards it
	// raised show as lines. What still waits is on Today and in the chat.
	for i := range blocks {
		if blocks[i].Turn == nil {
			continue
		}
		var keep []drover.Part
		for _, part := range blocks[i].Turn.Parts {
			if part.Card != nil {
				continue // its process ended: nothing waits on that call now
			}
			part.Latest = false
			if part.Act != nil && !part.Act.Undone {
				act := *part.Act
				act.ID = ""
				part.Act = &act
			}
			if rc, ok := part.Raised.(raisedCard); ok && rc.Done == "" {
				rc.Done = "open on Today"
				part.Raised = rc
			}
			keep = append(keep, part)
		}
		blocks[i].Turn.Parts = keep
	}
	names := trackNames(s.cached(s.Now()).in.Tracks)
	d := pastData{Token: s.csrf(), Title: pastTitle(p, names), Why: pastWhy(p), Back: "/chats/" + id, Blocks: blocks, Side: s.side("/archive")}
	var buf bytes.Buffer
	if err := pages.ExecuteTemplate(&buf, "past", d); err != nil {
		log.Printf("ox serve: render a past session: %v", err)
		http.Error(w, "render failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = buf.WriteTo(w)
}

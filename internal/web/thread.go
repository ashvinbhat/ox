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
	"sync"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/desktop"
	"github.com/ashvinbhat/ox/internal/drover"
)

// A desktop thread opens in ox as a chat: its history from the session's
// transcript, read-only and uncluttered, and a reply box that continues it.
// The first reply forks the thread's Claude session into a Drover chat, so
// the thread's own transcript is never written; from then on that one chat
// stands in the thread's place everywhere ox lists it.

// ThreadSource is where ox reads desktop threads: the app's thread files
// and Claude Code's transcripts.
type ThreadSource struct {
	Dir      string // desktop.DefaultDir()
	Projects string // drover.ProjectsDir()
}

// shownTurns is how many of a thread's turns its page shows before "Show
// earlier".
const shownTurns = 10

// busyQuiet is how long a transcript stays still before a thread that went
// quiet mid-turn counts as stopped.
const busyQuiet = 2 * time.Minute

// queueEvery is how often held replies check whether their thread stopped.
const queueEvery = 3 * time.Second

// threadData is what a thread's page adds to a chat page.
type threadData struct {
	History []histBlock
	Earlier int       // turns left out above
	All     bool      // every turn is shown
	Pin     *CardView // the card waiting on him
	Busy    bool      // the thread is in the middle of a turn
	Queued  string    // his reply, held until the turn ends
	thread  string    // the thread's id, where its steps open
}

// histBlock is one turn of a thread's history as the page draws it.
type histBlock struct {
	ID      string
	From    drover.From
	Who     string
	Text    string
	Images  int
	Reports []reportView
	Fold    string
	Steps   []histStep
	Final   string
	Working bool
	Stopped bool
}

// reportView is a sub-thread's report: its title, its whole last message
// when ox can read it, and a link to open it.
type reportView struct {
	Title, Text, URL string
}

func (s *Server) threadRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /thread/{id}", s.threadPage)
	mux.HandleFunc("GET /thread/{id}/events", s.threadEvents)
	if s.Chats != nil {
		mux.HandleFunc("POST /thread/{id}/reply", s.mutating(s.threadReply))
		mux.HandleFunc("POST /thread/{id}/unqueue", s.mutating(s.threadUnqueue))
	}
}

// thread reads a desktop thread by its id, archived or not.
func (s *Server) thread(id string) (desktop.Session, bool) {
	if s.Desktop == nil || !threadID.MatchString(id) {
		return desktop.Session{}, false
	}
	sess, err := desktop.Get(s.Desktop.Dir, id)
	return sess, err == nil
}

// fork is the chat that continues a thread, if he has replied to it here.
func (s *Server) fork(id string) (drover.Meta, bool) {
	if s.Chats == nil {
		return drover.Meta{}, false
	}
	return s.Chats.Store().ForThread(id)
}

// historyLog is the transcript reader for a session, kept across requests
// so each read takes only what was added.
func (s *Server) historyLog(session string, sub bool) *drover.HistoryLog {
	if s.Desktop == nil {
		return nil
	}
	path, err := drover.FindTranscript(s.Desktop.Projects, session)
	if err != nil {
		return nil
	}
	s.logMu.Lock()
	defer s.logMu.Unlock()
	if s.logs == nil {
		s.logs = map[string]*drover.HistoryLog{}
	}
	l := s.logs[path]
	if l == nil {
		l = &drover.HistoryLog{Path: path, Sub: sub}
		s.logs[path] = l
	}
	return l
}

// Moved is when a desktop thread last had a turn in the app opened by his
// words or by another session writing to it for him (a parent passing
// his answer on), from its transcript; zero when ox can't read it. A
// sub-thread's report waking its parent isn't him, so it doesn't count.
func (s *Server) Moved(id string) time.Time {
	sess, ok := s.thread(id)
	if !ok || sess.CLISessionID == "" {
		return time.Time{}
	}
	l := s.historyLog(sess.CLISessionID, sess.Parent() != "")
	if l == nil {
		return time.Time{}
	}
	turns, _, _ := l.Read()
	for i := len(turns) - 1; i >= 0; i-- {
		if turns[i].From == drover.FromYou || turns[i].From == drover.FromMessage {
			return turns[i].Start
		}
	}
	return time.Time{}
}

// busy says whether a thread is in the middle of a turn: the app says it's
// working, or it went quiet mid-turn but its transcript moved lately.
func busy(sess desktop.Session, modified, now time.Time) bool {
	switch sess.State(now) {
	case desktop.StateWorking:
		return true
	case desktop.StateStuck:
		return now.Sub(modified) < busyQuiet
	}
	return false
}

// threadView reads a thread's turns and whether it's mid-turn.
func (s *Server) threadView(sess desktop.Session, all bool, now time.Time) (threadData, []drover.HistoryTurn) {
	d, turns, _ := s.threadRead(sess, all, now)
	return d, turns
}

// threadRead is threadView, and when the transcript last changed. Readers
// are shared between pages, so each page compares the time, not Read's
// changed flag.
func (s *Server) threadRead(sess desktop.Session, all bool, now time.Time) (threadData, []drover.HistoryTurn, time.Time) {
	var d threadData
	var turns []drover.HistoryTurn
	var modified time.Time
	if l := s.historyLog(sess.CLISessionID, sess.Parent() != ""); l != nil {
		turns, _, _ = l.Read()
		modified = l.Modified()
	}
	d.Busy = busy(sess, modified, now)
	d.All, d.thread = all, sess.ID
	return d, turns, modified
}

// blocks lays out a thread's turns for its page: the last shownTurns of
// them unless all, a report's whole text read from its sub-thread.
func (s *Server) blocks(d *threadData, turns []drover.HistoryTurn) {
	if !d.All && len(turns) > shownTurns {
		d.Earlier = len(turns) - shownTurns
		turns = turns[d.Earlier:]
	}
	d.History = nil
	for i, t := range turns {
		b := histBlock{ID: "h-" + t.ID, From: t.From, Who: t.Who, Text: t.Text, Images: t.Images, Fold: t.Fold(), Steps: threadSteps(d.thread, t.Steps), Final: t.Final, Stopped: t.Stopped}
		if t.ID == "" {
			b.ID = fmt.Sprintf("h-%d", d.Earlier+i)
		}
		for _, r := range t.Reports {
			b.Reports = append(b.Reports, s.report(r, t.Start))
		}
		if d.Busy && i == len(turns)-1 {
			b.Working = true
		}
		d.History = append(d.History, b)
	}
}

// report is a sub-thread's report: the parent only got its start, so the
// whole of it comes from the sub-thread's last words before the report
// arrived.
func (s *Server) report(r drover.Report, at time.Time) reportView {
	v := reportView{Title: r.Title, Text: r.Text, URL: threadURL(r.Session)}
	if !r.Cut {
		return v
	}
	sub, ok := s.thread(r.Session)
	if !ok {
		return v
	}
	l := s.historyLog(sub.CLISessionID, true)
	if l == nil {
		return v
	}
	turns, _, _ := l.Read()
	for i := len(turns) - 1; i >= 0; i-- {
		if turns[i].End.After(at.Add(time.Minute)) || turns[i].Final == "" {
			continue
		}
		v.Text = turns[i].Final
		break
	}
	return v
}

// pin is the card a thread waits on, as Today shows it.
func (s *Server) pin(id string, now time.Time) *CardView {
	for _, v := range s.cached(now).today.cards() {
		if v.Thread == id && !v.Chat {
			v := v
			return &v
		}
	}
	return nil
}

func (s *Server) threadPage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sess, ok := s.thread(id)
	if !ok {
		http.Error(w, "There's no such chat. Today lists the open ones: /", http.StatusNotFound)
		return
	}
	now := s.Now()
	td, turns := s.threadView(sess, r.URL.Query().Get("all") == "1", now)
	s.blocks(&td, turns)
	d := chatData{Token: s.csrf(), Title: sess.Title, State: drover.StateYours, ThreadID: id, Thread: &td, Side: s.side(threadURL(id)), Steer: true}
	if d.Title == "" {
		d.Title = "Untitled chat"
	}
	if s.Chats != nil {
		d.Settings = tilde(s.Chats.SettingsPath())
	}
	if meta, ok := s.fork(id); ok {
		evs, _ := s.Chats.Store().Events(meta.ID)
		d.ID, d.State, d.Draft, td.Queued = meta.ID, meta.State, meta.Draft, meta.Queued
		d.Blocks = drover.Blocks(evs, meta.State)
		stepLinks(d.Blocks, "/chats/"+meta.ID)
		if meta.Prev != "" {
			d.Earlier = "/chats/" + meta.Prev
		}
	} else {
		td.Pin = s.pin(id, now)
	}
	s.renderChat(w, d)
}

// threadEvents streams a thread's page: its turns as the transcript grows,
// then the chat that continues it, and the page's state when it changes.
// Blocks are swapped in by id, as on a chat's page. Today's version rides
// along for the side list.
func (s *Server) threadEvents(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.thread(id); !ok {
		http.NotFound(w, r)
		return
	}
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	all := r.URL.Query().Get("all") == "1"

	sent := map[string]string{}
	lastState := ""
	lastBusy, drawn := false, false
	var lastMod time.Time
	var changed <-chan struct{}
	var cancel func()
	defer func() {
		if cancel != nil {
			cancel()
		}
	}()
	send := func(event string, v any) error {
		b, _ := json.Marshal(v)
		_, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		return err
	}
	block := func(id, name string, v any) error {
		var buf bytes.Buffer
		if err := pages.ExecuteTemplate(&buf, name, v); err != nil {
			return err
		}
		if sent[id] == buf.String() {
			return nil
		}
		sent[id] = buf.String()
		return send("block", map[string]string{"id": id, "html": buf.String()})
	}
	// push draws what changed. A poll redraws the history only when the
	// transcript grew or the turn started or ended; a chat's change always
	// does.
	push := func(force bool) error {
		sess, ok := s.thread(id)
		if !ok {
			return errors.New("thread gone")
		}
		now := s.Now()
		td, turns, mod := s.threadRead(sess, all, now)
		if force || !mod.Equal(lastMod) || td.Busy != lastBusy || !drawn {
			lastBusy, lastMod, drawn = td.Busy, mod, true
			s.blocks(&td, turns)
			for _, b := range td.History {
				if err := block(b.ID, "hturn", b); err != nil {
					return err
				}
			}
		}
		st := map[string]any{"state": string(drover.StateYours), "busy": td.Busy}
		if meta, ok := s.fork(id); ok {
			if changed == nil {
				changed, cancel = s.Chats.Subscribe(meta.ID)
			}
			evs, err := s.Chats.Store().Events(meta.ID)
			if err != nil {
				return err
			}
			blocks := drover.View(evs, meta.State, s.Chats.Draft(meta.ID))
			stepLinks(blocks, "/chats/"+meta.ID)
			for _, b := range blocks {
				if err := block(b.ID, "block", b); err != nil {
					return err
				}
			}
			st["state"], st["chat"], st["queued"] = string(meta.State), meta.ID, meta.Queued
		}
		b, _ := json.Marshal(st)
		if string(b) != lastState {
			lastState = string(b)
			if err := send("state", st); err != nil {
				return err
			}
		}
		fl.Flush()
		return nil
	}
	if push(true) != nil {
		return
	}
	versions := s.subscribe()
	defer s.unsubscribe(versions)
	if send("version", s.version()) != nil {
		return
	}
	fl.Flush()
	poll := time.NewTicker(time.Second)
	defer poll.Stop()
	ping := time.NewTicker(keepAlive)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-changed:
			if push(true) != nil {
				return
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(150 * time.Millisecond):
			}
		case <-poll.C:
			if push(false) != nil {
				return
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

// threadReply continues a thread with his message. A thread in the middle
// of a turn is never forked: the reply is refused, or held until the turn
// ends when he asked for that.
func (s *Server) threadReply(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var in struct {
		Text  string `json:"text"`
		Queue bool   `json:"queue"`
		After bool   `json:"after"`
	}
	if err := readJSON(r, &in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if meta, ok := s.fork(id); ok && meta.Started && !s.movedPast(id, meta) {
		// The chat that continues it takes his words as any chat does:
		// while it works, before its next step or after; while a card
		// waits, as his answer to it.
		how := drover.HowNow
		if in.After {
			how = drover.HowAfter
		}
		if err := s.Chats.Tell(meta.ID, in.Text, "", how); err != nil {
			answerErr(w, err)
			return
		}
		held := false
		if now, err := s.Chats.Store().Get(meta.ID); err == nil {
			held = in.After && now.Queued != ""
		}
		s.replied(id, s.Now())
		s.Changed()
		writeJSON(w, map[string]any{"chat": meta.ID, "queued": held})
		return
	}
	meta, held, err := s.continueThread(id, in.Text, in.Queue, s.Now())
	switch {
	case errors.Is(err, os.ErrNotExist):
		http.Error(w, "There's no such chat.", http.StatusNotFound)
		return
	case errors.Is(err, errNoSession), errors.Is(err, errThreadBusy):
		http.Error(w, err.Error(), http.StatusConflict)
		return
	case err != nil:
		answerErr(w, err)
		return
	}
	s.replied(id, s.Now())
	s.Changed()
	writeJSON(w, map[string]any{"chat": meta.ID, "queued": held})
}

// movedPast says whether the thread moved on in the app past ox's idle
// copy of it: his reply then goes to a fresh copy (continueThread), not
// to the old one. A copy at work takes his words as they come.
func (s *Server) movedPast(id string, meta drover.Meta) bool {
	if meta.State == drover.StateWorking || meta.State == drover.StatePermit {
		return false
	}
	sess, ok := s.thread(id)
	if !ok {
		return false
	}
	l := s.historyLog(sess.CLISessionID, sess.Parent() != "")
	if l == nil {
		return false
	}
	turns, _, _ := l.Read()
	return drover.MovedOn(meta, sess.CLISessionID, turns)
}

// replied withdraws the cards a thread raised once he replies to it in ox:
// his reply is the answer they waited on. A Merge card stays: a reply
// never merges.
func (s *Server) replied(thread string, now time.Time) {
	if s.OxHome == "" {
		return
	}
	all, err := cards.Load(s.OxHome)
	if err != nil {
		return
	}
	for _, c := range all {
		if c.State == cards.Open && c.Thread == thread && c.Raised() && c.Kind != cards.Merge {
			if _, err := cards.Withdraw(s.OxHome, c.ID, "you replied to the thread in ox", now); err != nil {
				log.Printf("ox serve: withdraw card %s: %v", c.ID, err)
			}
		}
	}
}

// threadUnqueue takes back a held reply.
func (s *Server) threadUnqueue(w http.ResponseWriter, r *http.Request) {
	meta, ok := s.fork(r.PathValue("id"))
	if !ok {
		http.Error(w, "There's no reply waiting.", http.StatusNotFound)
		return
	}
	err := s.Chats.Unqueue(meta.ID)
	s.Changed()
	answerErr(w, err)
}

// sendQueued sends each held reply whose thread has stopped.
func (s *Server) sendQueued(now time.Time) {
	if s.Chats == nil || s.Desktop == nil {
		return
	}
	chats, _ := s.Chats.Store().List()
	for _, c := range chats {
		if c.Queued == "" || c.Thread == "" {
			continue
		}
		sess, ok := s.thread(c.Thread)
		if !ok {
			continue
		}
		td, _ := s.threadView(sess, false, now)
		if td.Busy {
			continue
		}
		if err := s.Chats.SendQueued(c.ID); err != nil {
			log.Printf("ox serve: send the reply held for %s: %v", c.Thread, err)
		}
		s.Changed()
	}
}

// watchQueued sends held replies soon after their threads stop.
func (s *Server) watchQueued(done <-chan struct{}) {
	t := time.NewTicker(queueEvery)
	defer t.Stop()
	for {
		select {
		case <-done:
			return
		case <-t.C:
			s.sendQueued(s.Now())
		}
	}
}

// logCache keeps transcript readers by path, shared by every page.
type logCache struct {
	logMu sync.Mutex
	logs  map[string]*drover.HistoryLog
}

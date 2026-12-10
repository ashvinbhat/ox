package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/ashvinbhat/ox/internal/crew"
	"github.com/ashvinbhat/ox/internal/drover"
	"github.com/ashvinbhat/ox/internal/livepath"
)

// Every step on a chat's, a thread's or a run's page opens: the exact
// input, what came back, the diff for an edit and why it ran, then the
// lines the CLI wrote, folded. The page carries one line per step; GET
// …/steps/<call> is the step opened, loaded when he opens it
// (static/steps.js), so a long output never rides on the page. drover's
// Guard keeps secrets out of every one.

// callID is a tool_use id as Claude writes it.
var callID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func (s *Server) stepRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /runs/{id}/steps/{n}", s.runStep)
	if s.Chats != nil {
		mux.HandleFunc("GET /chats/{id}/steps/{call}", s.chatStep)
		mux.HandleFunc("GET /chats/{id}/past/{stamp}/steps/{call}", s.pastStep)
	}
	if s.Desktop != nil {
		mux.HandleFunc("GET /thread/{id}/steps/{call}", s.threadStep)
	}
}

// home is his home folder, for ~ in a step's paths.
func (s *Server) home() string {
	if s.Home != "" {
		return s.Home
	}
	h, _ := livepath.Home()
	return h
}

// projects is where Claude keeps its transcripts, "" when ox doesn't read
// them.
func (s *Server) projects() string {
	if s.Desktop == nil {
		return ""
	}
	return s.Desktop.Projects
}

func noStep(w http.ResponseWriter) {
	http.Error(w, "There's no such step on this page.", http.StatusNotFound)
}

func (s *Server) chatStep(w http.ResponseWriter, r *http.Request) {
	id, call := r.PathValue("id"), r.PathValue("call")
	meta, err := s.Chats.Store().Get(id)
	if err != nil || !callID.MatchString(call) {
		noStep(w)
		return
	}
	evs, _ := s.Chats.Store().Events(id)
	d, ok := s.Chats.Step(meta, evs, meta.Session, call)
	if !ok {
		noStep(w)
		return
	}
	s.renderStep(w, d)
}

func (s *Server) pastStep(w http.ResponseWriter, r *http.Request) {
	id, stamp, call := r.PathValue("id"), r.PathValue("stamp"), r.PathValue("call")
	meta, err := s.Chats.Store().Get(id)
	if err != nil || !callID.MatchString(call) {
		noStep(w)
		return
	}
	p, err := s.Chats.Store().Past(id, stamp)
	if err != nil {
		noStep(w)
		return
	}
	evs, _ := s.Chats.Store().PastEvents(id, stamp)
	d, ok := s.Chats.Step(meta, evs, p.Session, call)
	if !ok {
		noStep(w)
		return
	}
	s.renderStep(w, d)
}

func (s *Server) threadStep(w http.ResponseWriter, r *http.Request) {
	id, call := r.PathValue("id"), r.PathValue("call")
	sess, ok := s.thread(id)
	if !ok || !callID.MatchString(call) {
		noStep(w)
		return
	}
	path, err := drover.FindTranscript(s.Desktop.Projects, sess.CLISessionID)
	if err != nil {
		noStep(w)
		return
	}
	d, ok := drover.TranscriptStep(path, call, drover.NewGuard(s.home(), s.OxHome, sess.Cwd))
	if !ok {
		noStep(w)
		return
	}
	s.renderStep(w, d)
}

func (s *Server) runStep(w http.ResponseWriter, r *http.Request) {
	e, ok := s.crewRun(r.PathValue("id"))
	if !ok {
		noStep(w)
		return
	}
	evs, _ := e.Events()
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 0 || n >= len(evs) || len(evs[n].Raw) == 0 {
		noStep(w)
		return
	}
	s.renderStep(w, s.runDetail(e, evs, n))
}

// crewRun is the crew run behind a run's page: a goal's run, or a crew run
// of its own.
func (s *Server) crewRun(id string) (crew.Entry, bool) {
	if s.OxHome == "" || runURL(id) == "" {
		return crew.Entry{}, false
	}
	sh := s.cached(s.Now())
	want := ""
	for _, g := range sh.in.Goals {
		for _, run := range g.Runs {
			if run.ID == id {
				want = run.Crew
			}
		}
	}
	for _, c := range sh.in.Crew {
		if c.ID == id {
			want = c.ID
		}
	}
	if want == "" {
		return crew.Entry{}, false
	}
	e, err := crew.NewStore(s.OxHome).Get(want)
	if err != nil || e.ID != want {
		return crew.Entry{}, false
	}
	return e, true
}

// runDetail is a run's event opened. A Claude call is read whole from
// Claude's transcript of the run's session, else from the run's own
// lines; any other agent's line shows as it is.
func (s *Server) runDetail(e crew.Entry, evs []crew.Event, n int) drover.Detail {
	g := drover.NewGuard(s.home(), s.OxHome, e.Worktree)
	ev := evs[n]
	if id := callOf(evs, n); id != "" {
		if path := transcriptFor(s.projects(), sessionBefore(evs, n)); path != "" {
			if d, ok := drover.TranscriptStep(path, id, g); ok {
				return d
			}
		}
		var use, result []byte
		for _, x := range evs {
			uses, results := drover.LineCalls(x.Raw)
			if use == nil && contains(uses, id) {
				use = x.Raw
			}
			if result == nil && contains(results, id) {
				result = x.Raw
			}
		}
		if result == nil {
			_, result, _ = drover.FindCallIn(filepath.Join(e.Dir, "stream.jsonl"), id)
		}
		if use != nil {
			d := drover.FromLines(use, result, id)
			d.RawFrom = drover.FromRunStream
			g.Keep(&d)
			return d
		}
	}
	d := drover.EventDetail(string(ev.Kind), ev.Text, ev.Raw)
	d.RawFrom = drover.FromRunStream
	g.Keep(&d)
	return d
}

// callOf is the Claude call a run's event is about: the tool_use its line
// makes (the k-th, for the k-th event from one line) or the tool_result
// it answers.
func callOf(evs []crew.Event, n int) string {
	uses, results := drover.LineCalls(evs[n].Raw)
	k := 0
	for j := n - 1; j >= 0 && bytes.Equal(evs[j].Raw, evs[n].Raw); j-- {
		k++
	}
	switch {
	case k < len(uses):
		return uses[k]
	case len(uses) > 0:
		return uses[len(uses)-1]
	case len(results) > 0:
		return results[0]
	}
	return ""
}

// sessionBefore is the Claude session a run's event belongs to: the one
// its last start line names.
func sessionBefore(evs []crew.Event, n int) string {
	for j := n; j >= 0; j-- {
		if evs[j].Kind != crew.KindStart {
			continue
		}
		var l struct {
			Session string `json:"session_id"`
		}
		if json.Unmarshal(evs[j].Raw, &l) == nil && l.Session != "" {
			return l.Session
		}
	}
	return ""
}

func transcriptFor(projects, session string) string {
	if projects == "" || session == "" {
		return ""
	}
	p, err := drover.FindTranscript(projects, session)
	if err != nil {
		return ""
	}
	return p
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// renderStep writes a step opened, the fragment steps.js puts in its fold.
func (s *Server) renderStep(w http.ResponseWriter, d drover.Detail) {
	var buf bytes.Buffer
	if err := pages.ExecuteTemplate(&buf, "step", d); err != nil {
		log.Printf("ox serve: render a step: %v", err)
		http.Error(w, "render failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = buf.WriteTo(w)
}

// stepLinks gives each call in a chat's blocks the URL it opens at: base
// is the chat's page, or a past session's.
func stepLinks(blocks []drover.Block, base string) {
	for _, b := range blocks {
		if b.Turn == nil {
			continue
		}
		for _, p := range b.Turn.Parts {
			if p.Tools == nil {
				continue
			}
			for _, c := range p.Tools.Calls {
				if c.Opens() && callID.MatchString(c.Key()) {
					c.Step = base + "/steps/" + c.Key()
				}
			}
		}
	}
}

// histStep is a step of a thread's turn as the page draws it.
type histStep struct {
	drover.Step
	URL string
}

// threadSteps gives a thread's steps the URL each opens at.
func threadSteps(thread string, steps []drover.Step) []histStep {
	out := make([]histStep, 0, len(steps))
	for _, st := range steps {
		h := histStep{Step: st}
		if st.Tool != "" && callID.MatchString(st.ID) {
			h.URL = threadPath + thread + "/steps/" + st.ID
		}
		out = append(out, h)
	}
	return out
}

// runStepRow is one event of a run, as its page lists it.
type runStepRow struct {
	N    int
	When string
	What string // its kind, in words
	Text string
	URL  string // "" for ox's own lines: nothing more to open
}

// runStepMax keeps a run's step list to a page: the latest ones.
const runStepMax = 400

// runStepWords names a run's event kinds in its list.
var runStepWords = map[crew.Kind]string{
	crew.KindStart: "Started", crew.KindRead: "Read", crew.KindRun: "Ran", crew.KindEdit: "Edited",
	crew.KindBlocked: "Refused", crew.KindTests: "Tests", crew.KindNote: "Said", crew.KindDone: "Done",
	crew.KindError: "Failed", crew.KindStep: "Step done", crew.KindAsk: "Asked you",
}

// runSteps lists a run's events, each opening at the run's page.
func runSteps(evs []crew.Event, runID string, loc *time.Location) (rows []runStepRow, left int) {
	from := 0
	if len(evs) > runStepMax {
		from = len(evs) - runStepMax
	}
	for i := from; i < len(evs); i++ {
		ev := evs[i]
		row := runStepRow{N: i, When: ev.Time.In(loc).Format("15:04"), What: runStepWords[ev.Kind], Text: clip(drover.Masked(ev.Text), 200)}
		if row.What == "" {
			row.What = string(ev.Kind)
		}
		if len(ev.Raw) > 0 {
			row.URL = fmt.Sprintf("/runs/%s/steps/%d", runID, i)
		}
		rows = append(rows, row)
	}
	return rows, from
}

// stepsLine is a run's step list folded.
func stepsLine(rows []runStepRow, left int) string {
	n := len(rows) + left
	if n == 0 {
		return "What it did · nothing yet"
	}
	line := fmt.Sprintf("What it did · %d %s", n, plural(n, "step", "steps"))
	if left > 0 {
		line += fmt.Sprintf(", the last %d here", len(rows))
	}
	return line
}

// rstepsIn is a run's step list for its fold: the fold's id, its line
// and its rows.
func rstepsIn(id, line string, rows []runStepRow) struct {
	ID, Line string
	Rows     []runStepRow
} {
	return struct {
		ID, Line string
		Rows     []runStepRow
	}{id, line, rows}
}

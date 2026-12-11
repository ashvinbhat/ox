package web

import (
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/drover"
	"github.com/ashvinbhat/ox/internal/goals"
	"github.com/ashvinbhat/ox/internal/tracks"
)

// The side list's other pages: the archive (cards answered or withdrawn,
// chats closed, goals closed), levels (levels.go), connections (what ox reaches, and
// whether it works), and a crew run's page. Each has the side list and a
// way back to Today.

func (s *Server) pageRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /archive", s.archivePage)
	mux.HandleFunc("GET /levels", s.levelsPage)
	mux.HandleFunc("GET /connections", s.connectionsPage)
	mux.HandleFunc("GET /runs/{id}", s.runPage)
}

// ArchiveRow is a card that's done with, or a closed chat.
type ArchiveRow struct {
	Kind      string
	Tone      string
	TrackName string
	Text      string
	Outcome   string
	When      string
	Open      Action
	Reopen    string // a closed goal's id, for Reopen
	at        time.Time
}

// archiveMax keeps the archive to a page.
const archiveMax = 100

// buildArchive lists cards answered or withdrawn and chats closed, newest
// first, filtered to a track when one is named.
func buildArchive(in Inputs, chats []drover.Meta, pasts []drover.Past, track string, now time.Time) []ArchiveRow {
	names := trackNames(in.Tracks)
	var out []ArchiveRow
	for _, c := range in.Cards {
		if c.State == cards.Open || (track != "" && c.Track != track) {
			continue
		}
		r := ArchiveRow{Kind: string(c.Kind), Tone: tones[string(c.Kind)], TrackName: names[c.Track], Text: c.Question, at: c.Updated}
		switch c.State {
		case cards.Answered:
			r.Outcome = "You answered " + quoteWord(c.Answer) + " " + c.WhereWords()
			if !c.AnsweredAt.IsZero() {
				r.at = c.AnsweredAt
			}
		default:
			r.Outcome = "Withdrawn"
			if c.Why != "" {
				r.Outcome += ": " + c.Why
			}
		}
		if !c.Unneeded.IsZero() {
			r.Outcome += ". You didn't need to be asked"
		}
		if c.ByOx() {
			r.Outcome = "ox answered " + quoteWord(c.Answer) + ", " + strings.TrimPrefix(c.WhereWords(), "by ox, ")
			if !c.Undone.IsZero() {
				r.Outcome += ". You undid it"
			}
		}
		r.Outcome += "."
		if u := threadURL(c.Thread); u != "" {
			r.Open = Action{Label: labelOpen, URL: u}
		} else if isWeb(c.Link) {
			r.Open = Action{Label: labelGitHub, URL: c.Link, NewTab: true}
		}
		out = append(out, r)
	}
	for _, g := range in.Goals {
		if g.State != goals.Closed || (track != "" && g.Track != track) {
			continue
		}
		r := ArchiveRow{Kind: "Goal", Tone: toneLavender, TrackName: names[g.Track], Text: g.Title,
			Outcome: "Closed: " + orDefault(g.Why, "you closed it") + ". Its branches and notes are kept.", Open: Action{Label: labelOpen, URL: goalURL(g.ID)}, at: g.Updated}
		if in.Engine {
			r.Reopen = g.ID
		}
		out = append(out, r)
	}
	if track == "" {
		for _, c := range chats {
			if c.State != drover.StateClosed {
				continue
			}
			out = append(out, ArchiveRow{Kind: "Chat", Tone: toneLavender, Text: c.Title, Outcome: "Chat closed.", Open: openChat(c), at: c.Closed})
		}
	}
	for _, p := range pasts {
		if track != "" && p.Track != track {
			continue
		}
		out = append(out, ArchiveRow{Kind: "Chat", Tone: toneLavender, TrackName: names[p.Track], Text: pastTitle(p, names),
			Outcome: pastWhy(p), Open: Action{Label: labelOpen, URL: p.URL()}, at: p.To})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].at.After(out[j].at) })
	if len(out) > archiveMax {
		out = out[:archiveMax]
	}
	for i := range out {
		out[i].When = waited(now.Sub(out[i].at))
	}
	return out
}

func quoteWord(s string) string { return "“" + clip(s, 80) + "”" }

// pastTitle names a chat's past session: whose chat, and from when.
func pastTitle(p drover.Past, names map[string]string) string {
	who := "Drover's chat"
	if name := names[p.Track]; name != "" {
		who = "The " + name + " chat"
	} else if !p.Main {
		who = orDefault(p.Title, "A chat")
	}
	return who + ", " + p.From.Local().Format("2 Jan 15:04") + " to " + p.To.Local().Format("2 Jan 15:04")
}

// pastWhy is why a session ended.
func pastWhy(p drover.Past) string {
	if p.Why == drover.FreshNew {
		return "You started a new chat."
	}
	return "It started fresh at the start of your day."
}

func (s *Server) archivePage(w http.ResponseWriter, r *http.Request) {
	now := s.Now()
	sh := s.cached(now)
	track := r.URL.Query().Get("track")
	names := trackNames(sh.in.Tracks)
	if _, ok := names[track]; !ok {
		track = ""
	}
	var chats []drover.Meta
	var pasts []drover.Past
	if s.Chats != nil {
		chats, _ = s.Chats.Store().List()
		for _, c := range chats {
			pasts = append(pasts, s.Chats.Store().Pasts(c.ID)...)
		}
	}
	d := s.pageData(sh, "Archive", "/archive")
	d.Page = "archive"
	d.Archive = &archiveData{Rows: buildArchive(sh.in, chats, pasts, track, now), Track: track, TrackName: names[track]}
	s.render(w, "page", d)
}

// archiveData is the archive page's content.
type archiveData struct {
	Rows      []ArchiveRow
	Track     string
	TrackName string
}

func (s *Server) connectionsPage(w http.ResponseWriter, r *http.Request) {
	sh := s.cached(s.Now())
	d := s.pageData(sh, "Connections", "/connections")
	d.Page, d.Connections = "connections", sh.in.Connections
	s.render(w, "page", d)
}

func (s *Server) runPage(w http.ResponseWriter, r *http.Request) {
	now := s.Now()
	sh := s.cached(now)
	id := r.PathValue("id")
	for _, g := range sh.in.Goals {
		for _, run := range g.Runs {
			if run.ID == id {
				s.goalRunPage(w, r, sh, g, run)
				return
			}
		}
	}
	for _, c := range sh.in.Crew {
		if c.ID != id {
			continue
		}
		c := c
		d := s.pageData(sh, clip(c.Goal, 60), runURL(c.ID))
		d.Page = "run"
		d.Run = &runData{CrewRun: c, TrackName: trackNames(sh.in.Tracks)[c.Track], Began: waited(now.Sub(c.Started))}
		if !c.Ended.IsZero() {
			d.Run.Ended = waited(now.Sub(c.Ended))
		}
		var cost spent
		if e, ok := s.crewRun(c.ID); ok {
			evs, _ := e.Events()
			d.Run.Steps, d.Run.left = runSteps(evs, c.ID, now.Location())
			cost.crew(c.Agent, evs)
		}
		d.Run.Cost = cost.line()
		d.Run.StepsLine = stepsLine(d.Run.Steps, d.Run.left)
		s.render(w, "page", d)
		return
	}
	http.Error(w, "There's no such run. Today lists the ones going: /", http.StatusNotFound)
}

// runData is a crew run's page.
type runData struct {
	CrewRun
	TrackName string
	Began     string
	Ended     string
	Steps     []runStepRow
	StepsLine string
	Cost      string // what its turns cost
	left      int
}

// addTrack appends a track to tracks.yaml, keeping the file as it was.
func (s *Server) addTrack(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name  string `json:"name"`
		Terms string `json:"terms"`
		Goal  string `json:"goal"`
	}
	if err := readJSON(r, &in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if s.OxHome == "" {
		http.NotFound(w, r)
		return
	}
	t, err := tracks.Add(s.OxHome, tracks.Track{Name: in.Name, Goal: in.Goal, Match: strings.Split(in.Terms, ",")})
	if err != nil {
		http.Error(w, sentence(err.Error())+".", http.StatusBadRequest)
		return
	}
	ver := s.refreshNow(s.Now())
	writeJSON(w, map[string]string{"label": t.Label(), "url": trackURL(t.Label()), "ver": ver})
}

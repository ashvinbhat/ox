package web

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/levels"
	"github.com/ashvinbhat/ox/internal/tracks"
)

// The Levels page: how much ox asks him, per track; his hours; the off
// switch; and the cards he said ox didn't need to ask, each with "Undo
// that". And the day's own routes: an evening note's Got it, and a goal
// he closed on Friday reopened from the archive.

func (s *Server) levelRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /levels/tracks/{label}", s.mutating(s.setLevel))
	mux.HandleFunc("POST /levels/hours", s.mutating(s.setHours))
	mux.HandleFunc("POST /levels/rules/{id}/undo", s.mutating(s.undoRule))
	mux.HandleFunc("POST /day/{day}/seen", s.mutating(s.daySeen))
}

// levelsData is the Levels page.
type levelsData struct {
	Tracks     []levelRow
	Hours      levels.Hours
	HoursText  string
	From, Till string // his hours as the page shows them: 8:30, 22:30
	Off        *offView
	Engine     bool
	Suggest    []CardView // earned trust's open cards
	Rules      []ruleRow
	Week       int // rules made this week
	Always     []string
}

type levelRow struct {
	Label, Name string
	Level       tracks.Level
	Choices     []levelChoice
}

type levelChoice struct {
	Value tracks.Level
	Words string
	On    bool
}

type ruleRow struct {
	ID, Question, TrackName, Now, Made string
	Skipped                            int
}

// alwaysAsks is what asks at every level, as the page lists it.
var alwaysAsks = []string{"Sends as you", "Merges", "Deletes", "Anything on prod", "Spending money"}

func buildLevels(in Inputs, now time.Time) levelsData {
	h := in.Levels.HoursOr()
	d := levelsData{Hours: h, HoursText: h.Words(), From: clockWords(h.Start), Till: clockWords(h.End), Off: offOf(in.Off, now), Engine: in.Engine, Always: alwaysAsks}
	names := trackNames(in.Tracks)
	for _, t := range in.Tracks {
		r := levelRow{Label: t.Label, Name: t.Name, Level: t.Level}
		if r.Level == "" {
			r.Level = tracks.Asks
		}
		for _, l := range tracks.Levels {
			r.Choices = append(r.Choices, levelChoice{Value: l, Words: l.Words(), On: l == r.Level})
		}
		d.Tracks = append(d.Tracks, r)
	}
	for _, c := range cards.Active(in.Cards, now) {
		if strings.HasPrefix(c.Source, cards.SourceDay+"trust-") {
			d.Suggest = append(d.Suggest, cardView(c, in.Cards, names, now))
		}
	}
	week := now.Add(-7 * 24 * time.Hour)
	for i := len(in.Levels.Rules) - 1; i >= 0; i-- {
		r := in.Levels.Rules[i]
		if r.Made.After(week) {
			d.Week++
		}
		d.Rules = append(d.Rules, ruleRow{ID: r.ID, Question: r.Question, TrackName: orDefault(names[r.Track], r.Track), Now: r.Now,
			Made: waited(now.Sub(r.Made)), Skipped: r.Skipped})
	}
	return d
}

// clockWords is 08:30 as people say it: 8:30.
func clockWords(c string) string {
	if len(c) == 5 && c[0] == '0' {
		return c[1:]
	}
	return c
}

func (s *Server) levelsPage(w http.ResponseWriter, r *http.Request) {
	now := s.Now()
	sh := s.cached(now)
	d := s.pageData(sh, "Levels", "/levels")
	ld := buildLevels(sh.in, now)
	d.Page, d.Levels = "levels", &ld
	s.render(w, "page", d)
}

// setLevel sets a track's level in tracks.yaml.
func (s *Server) setLevel(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Level string `json:"level"`
	}
	if err := readJSON(r, &in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	l, ok := tracks.ParseLevel(in.Level)
	if !ok {
		http.Error(w, "A level is asks, ahead or after.", http.StatusBadRequest)
		return
	}
	t, err := tracks.SetLevel(s.OxHome, r.PathValue("label"), l)
	if err != nil {
		http.Error(w, sentence(err.Error())+".", http.StatusBadRequest)
		return
	}
	if s.Engine != nil {
		s.Engine.Kick()
	}
	said := fmt.Sprintf("%s: %s.", t.Name, l.Words())
	switch l {
	case tracks.Ahead:
		said += " Its cards count down 15 minutes in your hours, then go unless you stop them."
	case tracks.After:
		said += " ox goes with Drover's pick and lists it in the evening note, with Undo."
	}
	writeJSON(w, map[string]string{"said": said, "ver": s.refreshNow(s.Now())})
}

// setHours sets his hours.
func (s *Server) setHours(w http.ResponseWriter, r *http.Request) {
	var in levels.Hours
	if err := readJSON(r, &in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if in.Zone == "" {
		st, _ := levels.Load(s.OxHome)
		in.Zone = st.HoursOr().Zone
	}
	h, err := levels.SetHours(s.OxHome, in, s.Now())
	if err != nil {
		http.Error(w, sentence(err.Error())+".", http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]string{"said": "Your hours: " + h.Words() + ".", "ver": s.refreshNow(s.Now())})
}

var ruleID = regexp.MustCompile(`^r[0-9]{1,9}$`)

// undoRule takes back a "Didn't need to ask me": that kind asks again.
func (s *Server) undoRule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !ruleID.MatchString(id) {
		http.Error(w, "There's no such rule.", http.StatusNotFound)
		return
	}
	now := s.Now()
	rule, err := levels.UndoRule(s.OxHome, id, now)
	if err != nil {
		http.Error(w, sentence(err.Error())+".", http.StatusNotFound)
		return
	}
	if c, err := cards.Get(s.OxHome, rule.Card); err == nil && !c.Unneeded.IsZero() {
		_, _ = cards.Unneeded(s.OxHome, c.ID, false, now)
	}
	writeJSON(w, map[string]string{"said": "That kind asks you again: " + clip(rule.Question, 80), "ver": s.refreshNow(now)})
}

var dayKey = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)

// daySeen folds the evening note away: his Got it.
func (s *Server) daySeen(w http.ResponseWriter, r *http.Request) {
	day := r.PathValue("day")
	if !dayKey.MatchString(day) {
		http.Error(w, "There's no such day.", http.StatusNotFound)
		return
	}
	now := s.Now()
	err := levels.Change(s.OxHome, now, func(st *levels.State) error {
		st.SetDay(day, func(d *levels.DayCards) { d.Seen = now.UTC() })
		return nil
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"said": "Folded away. The archive keeps every card.", "ver": s.refreshNow(now)})
}

// undoAuto undoes ox's own answer to a card, the way the card's Undo
// says: an engine's start stops what started; any other card comes back
// for his answer, and whoever asked hears that.
func (s *Server) undoAuto(id string, now time.Time) (string, error) {
	c, err := cards.Get(s.OxHome, id)
	if err != nil {
		return "", err
	}
	if !c.ByOx() || !c.Undone.IsZero() {
		return "", errors.New("ox didn't answer this on its own, or it's undone already")
	}
	if strings.HasPrefix(c.Source, cards.SourceEngine) && c.Kind == cards.Start {
		if s.Engine == nil {
			return "", errors.New("goals don't run here")
		}
		if err := s.Engine.UndoAuto(c); err != nil {
			return "", err
		}
		return "Undone: stopped what it started. Nothing merges.", nil
	}
	delivered := !c.Delivered.IsZero()
	c, err = cards.Reopen(s.OxHome, id, fmt.Sprintf("You undid ox's answer %q: answer it yourself.", c.Answer), false, now)
	if err != nil {
		return "", err
	}
	said := "Undone: the card is back for your answer."
	if delivered {
		if err := s.takeBack(c, now); err != nil {
			said += " Couldn't tell whoever asked: " + err.Error()
		} else {
			said += " Whoever asked was told."
		}
	}
	return said, nil
}

// takeBack tells whoever asked that ox's answer is taken back.
func (s *Server) takeBack(c cards.Card, now time.Time) error {
	msg := fmt.Sprintf("Ashvin undid ox's automatic answer to card %s (%q). Don't act on it; wait for his own answer on the card.", c.ID, c.Question)
	switch {
	case c.Thread != "":
		if s.Chats == nil || s.Desktop == nil {
			return errors.New("chats don't run here")
		}
		_, _, err := s.continueThread(c.Thread, msg, true, now)
		return err
	case strings.HasPrefix(c.Source, cards.SourceDrover):
		if s.Chats == nil {
			return errors.New("chats don't run here")
		}
		return s.Chats.Send(strings.TrimPrefix(c.Source, cards.SourceDrover), msg)
	case strings.HasPrefix(c.Source, cards.SourceAsk):
		if s.Chats == nil {
			return errors.New("chats don't run here")
		}
		_, err := s.Chats.Say(msg, "")
		return err
	}
	return nil
}

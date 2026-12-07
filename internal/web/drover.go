package web

import (
	"bytes"
	"errors"
	"net/http"
	"regexp"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/drover"
	"github.com/ashvinbhat/ox/internal/goals"
)

// Drover's typed tools on the page: Undo on a ✓ line, the cards a tool
// raised (answered right in the chat, as on Today), and the plan pinned on
// top of the chat with its steps live.

func (s *Server) droverRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /drover/acts/{id}/undo", s.mutating(s.undoAct))
}

var actID = regexp.MustCompile(`^a[0-9]{1,9}$`)

// undoAct puts back what a ✓ line did.
func (s *Server) undoAct(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !actID.MatchString(id) {
		http.Error(w, "There's no such action.", http.StatusNotFound)
		return
	}
	a, err := s.Chats.Undo(id)
	switch {
	case errors.Is(err, drover.ErrNoAct):
		http.Error(w, "There's no such action. ox keeps 30 days of them.", http.StatusNotFound)
		return
	case err != nil:
		http.Error(w, sentence(err.Error())+".", http.StatusConflict)
		return
	}
	writeJSON(w, map[string]string{"said": "Undone: " + a.Line + ".", "ver": s.refreshNow(s.Now())})
}

// raisedCard is a card a tool raised, in the chat: answerable while it's
// open, one line once it isn't.
type raisedCard struct {
	V    CardView
	Done string
}

// fillRaised puts each raised card in its chat as it stands now.
func (s *Server) fillRaised(blocks []drover.Block) {
	var all []cards.Card
	var gs []goals.Goal
	loaded := false
	now := s.Now()
	for _, b := range blocks {
		if b.Turn == nil {
			continue
		}
		for i := range b.Turn.Parts {
			p := &b.Turn.Parts[i]
			if p.CardID == "" {
				continue
			}
			if !loaded {
				all, _ = cards.Load(s.OxHome)
				if f, err := goals.Load(s.OxHome); err == nil {
					gs = f.Goals
				}
				loaded = true
			}
			for _, c := range all {
				if c.ID != p.CardID {
					continue
				}
				v := cardView(c, all, nil, now)
				goalCard(&v, c.Source, gs)
				p.Raised = raisedCard{V: v, Done: raisedDone(c)}
			}
		}
	}
}

func raisedDone(c cards.Card) string {
	switch c.State {
	case cards.Answered:
		return "You answered: " + c.Answer
	case cards.Withdrawn:
		if c.Why != "" {
			return "Withdrawn: " + c.Why
		}
		return "Withdrawn"
	}
	return ""
}

// raisedIDs are the cards a tool raised in these blocks.
func raisedIDs(blocks []drover.Block) map[string]bool {
	out := map[string]bool{}
	for _, b := range blocks {
		if b.Turn == nil {
			continue
		}
		for _, p := range b.Turn.Parts {
			if p.CardID != "" {
				out[p.CardID] = true
			}
		}
	}
	return out
}

// planPin is a chat's plan pinned on top: while it waits on his Go, and
// while it's under way.
type planPin struct {
	ID    string // the element's id: plan on a chat's page, dock-plan in the dock
	Title string
	Wait  bool
	Done  int
	Steps []planStep
}

type planStep struct {
	N    int
	Text string
	Tag  string
	Mark string // "", working, done, skipped, stopped
	Note string
}

func pinOf(id string, p *drover.Plan) planPin {
	pin := planPin{ID: id}
	if !p.Waiting() && !p.Live() {
		return pin
	}
	pin.Title, pin.Wait = p.Title, p.Waiting()
	for i, st := range p.Steps {
		if st.State == drover.StepDone || st.State == drover.StepSkipped {
			pin.Done++
		}
		pin.Steps = append(pin.Steps, planStep{N: i + 1, Text: st.Text, Tag: drover.TagWords(st.Tag), Mark: st.State, Note: st.Note})
	}
	return pin
}

// renderPin is a plan pin's HTML, for the stream.
func renderPin(pin planPin) (string, error) {
	var buf bytes.Buffer
	err := pages.ExecuteTemplate(&buf, "planpin", pin)
	return buf.String(), err
}

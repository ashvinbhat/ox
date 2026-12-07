package web

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ashvinbhat/ox/internal/drover"
)

// The Drover dock: the one Drover chat beside Today, every track's. It
// shows the chat's last turns, the cards waiting on him (each answerable
// right there), and a box to talk to Drover. The full chat is its page.

// dockTurns is how many of the chat's last blocks the dock shows.
const dockTurns = 8

// dockCards is how many cards the dock lists before "more on Today".
const dockCards = 3

// dockData is what the dock renders.
type dockData struct {
	Chat   string // the docked chat's id, "" before he first talks to Drover
	State  drover.State
	Blocks []drover.Block
	Cards  []CardView
	More   int
	Token  string
	Plan   planPin
	Queued string
}

// dock lays out the dock from the last build and the docked chat.
func (s *Server) dock(sh shot, now time.Time) *dockData {
	if s.Chats == nil {
		return nil
	}
	d := &dockData{State: drover.StateYours, Token: s.csrf(), Plan: planPin{ID: "dock-plan"}}
	if meta, ok := s.Chats.Main(); ok {
		d.Chat, d.State, d.Queued = meta.ID, meta.State, meta.Queued
		d.Plan = pinOf("dock-plan", meta.Plan)
		evs, _ := s.Chats.Store().Events(meta.ID)
		blocks := drover.Blocks(evs, meta.State)
		if len(blocks) > dockTurns {
			blocks = blocks[len(blocks)-dockTurns:]
		}
		s.fillRaised(blocks)
		d.Blocks = blocks
	}
	// A card raised in the dock's own chat shows there, not twice.
	inChat := raisedIDs(d.Blocks)
	n := 0
	for _, v := range sh.today.cards() {
		if v.Chat || inChat[v.ID] {
			continue
		}
		n++
		if len(d.Cards) < dockCards {
			d.Cards = append(d.Cards, v)
		}
	}
	d.More = n - len(d.Cards)
	return d
}

// dockFragment is the dock's cards, for the script to swap in when
// Today's version moves.
func (s *Server) dockFragment(w http.ResponseWriter, r *http.Request) {
	now := s.Now()
	d := s.dock(s.cached(now), now)
	if d == nil {
		http.NotFound(w, r)
		return
	}
	s.render(w, "dockcards", d)
}

// sayIn is the one way his words reach Drover from a page: the dock, and
// Today's Start box (start). track is the track he's on, "" for none;
// Drover hears it, and the plan card or goal his words start goes under
// it. Today that's the docked chat for every track.
func (s *Server) sayIn(track, text, context string, how drover.How, start bool) (drover.Meta, error) {
	name := ""
	if track != "" {
		for _, t := range s.cached(s.Now()).in.Tracks {
			if t.Label == track {
				name = t.Name
			}
		}
		if name == "" {
			return drover.Meta{}, fmt.Errorf("There's no track %q.", track)
		}
	}
	return s.Chats.SayIn(track, text, strings.TrimSpace(context+"\n\n"+trackContext(track, name, start)), how)
}

// trackContext tells Drover where he wrote from, with the track's short
// name, the one its tools take.
func trackContext(label, name string, start bool) string {
	switch {
	case start && name != "":
		return fmt.Sprintf("He typed this in Today's Start box, on the %s track (short name %s): new work to start there. Answer as you do for new work: a plan for a multi-step ask, crew for a PR. Nothing runs before his Go. The plan's card and a goal you start go under %s without naming it.", name, label, name)
	case start:
		return "He typed this in Today's Start box, on no track: new work to start. Answer as you do for new work: a plan for a multi-step ask, crew for a PR. Nothing runs before his Go."
	case name != "":
		return fmt.Sprintf("He's looking at the %s track (short name %s). A plan or a goal from this goes under it unless he names another track.", name, label)
	}
	return ""
}

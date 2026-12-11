package web

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ashvinbhat/ox/internal/drover"
)

// The dock: on Today, Drover's chat, above every track; on a track's
// page, that track's own chat, with its note folded under "What this chat
// keeps". It shows the chat's last turns and a box to talk to it. The
// cards are in the page beside it, once: the dock lists none of its own.
// The full chat is its page.

// dockTurns is how many of the chat's last blocks the dock shows.
const dockTurns = 8

// dockData is what the dock renders.
type dockData struct {
	Chat   string // the docked chat's id, "" before he first talks to it
	State  drover.State
	Blocks []drover.Block
	Token  string
	Plan   planPin
	Queued string
	// A track's page: the track, its note and when it changed, and
	// whether New chat has something to start fresh from.
	Track     string
	TrackName string
	Note      string
	NoteWhen  string
	Fresh     bool
}

// dock lays out the dock from the last build: Drover's chat on Today
// (track ""), or the track's chat on its page.
func (s *Server) dock(sh shot, now time.Time, track string) *dockData {
	if s.Chats == nil {
		return nil
	}
	d := &dockData{State: drover.StateYours, Token: s.csrf(), Plan: planPin{ID: "dock-plan"}}
	var meta drover.Meta
	var ok bool
	if name := trackNameIn(sh.in, track); name != "" {
		d.Track, d.TrackName = track, name
		meta, ok = s.Chats.Store().ForTrack(track)
		note, at := drover.ReadNote(s.Chats.Home(), track)
		d.Note = strings.TrimSpace(note)
		if d.Note != "" {
			d.NoteWhen = "updated " + waited(now.Sub(at))
		}
	} else {
		meta, ok = s.Chats.Main()
	}
	if ok {
		d.Chat, d.State, d.Queued = meta.ID, meta.State, meta.Queued
		d.Plan = pinOf("dock-plan", meta.Plan)
		evs, _ := s.Chats.Store().Events(meta.ID)
		for _, ev := range evs {
			d.Fresh = d.Fresh || ev.Kind == drover.KindYou
		}
		blocks := drover.Blocks(evs, meta.State)
		if len(blocks) > dockTurns {
			blocks = blocks[len(blocks)-dockTurns:]
		}
		s.fillRaised(blocks)
		stepLinks(blocks, "/chats/"+meta.ID)
		d.Blocks = blocks
	}
	return d
}

// trackNameIn is a track's name in a build's inputs, "" when there's no
// such track.
func trackNameIn(in Inputs, label string) string {
	if label == "" {
		return ""
	}
	for _, t := range in.Tracks {
		if t.Label == label {
			return t.Name
		}
	}
	return ""
}

// dockFragment is the dock's cards, for the script to swap in when
// Today's version moves.
func (s *Server) dockFragment(w http.ResponseWriter, r *http.Request) {
	now := s.Now()
	sh := s.cached(now)
	d := s.dock(sh, now, trackOf(r, sh.in))
	if d == nil {
		http.NotFound(w, r)
		return
	}
	s.render(w, "dockcards", d)
}

// sayIn is the one way his words reach a chat from a page: the dock and
// Today's Start box (start). On a track's page (track) they go to that
// track's chat, made the first time; on Today with no track, to Drover,
// which hands work on to a track's chat. pick is the track he picked in
// Today's Start box: Drover hears it.
func (s *Server) sayIn(track, pick, text, context string, how drover.How, start bool) (drover.Meta, error) {
	if track != "" {
		pick = ""
	}
	for _, l := range []string{track, pick} {
		if l != "" && s.trackName(l) == "" {
			return drover.Meta{}, fmt.Errorf("There's no track %q.", l)
		}
	}
	return s.Chats.SayIn(track, text, strings.TrimSpace(context+"\n\n"+trackContext(track, pick, s.trackName(pick), start)), how)
}

// trackName is a track's name, "" when there's no such track.
func (s *Server) trackName(label string) string {
	return trackNameIn(s.cached(s.Now()).in, label)
}

// trackContext tells the chat where he wrote from. A track's chat knows
// its track; Drover hears the track he picked, with its short name, the
// one hand_to_track takes.
func trackContext(track, pick, name string, start bool) string {
	switch {
	case track != "" && start:
		return "He typed this in the Start box on this track's page: new work to start here. One line asking for a change to a repo is a quick: quick with his line, which starts as this track's level says. A fuller ask: a plan for a multi-step ask, crew for a brief he wrote."
	case track != "":
		return ""
	case start && pick != "":
		return fmt.Sprintf("He typed this in Today's Start box and picked the %s track (short name %s): new work for it. One line asking for a change to a repo is a quick: quick with his line and track %s. Anything else goes to that track's chat with hand_to_track.", name, pick, pick)
	case start:
		return "He typed this in Today's Start box, on no track: new work. One line asking for a change to a repo is a quick: quick with his line; ox picks the track, so never ask him which. Anything else goes to the chat of the track it belongs to with hand_to_track, the closest when none fits."
	}
	return ""
}

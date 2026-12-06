package web

import (
	"net/url"

	"github.com/ashvinbhat/ox/internal/goals"
)

// Side is the list beside every page: Today with how many cards wait on
// him, then each track from tracks.yaml with its own count and a dot when
// something in it is at work. A click filters Today to the track. Every
// line goes somewhere.
type Side struct {
	Count  int         `json:"count"`
	Tracks []SideTrack `json:"tracks,omitempty"`
	Goals  []SideGoal  `json:"goals,omitempty"` // goals on no track of tracks.yaml
}

// SideTrack is one track's line.
type SideTrack struct {
	Label   string `json:"label"`
	Name    string `json:"name"`
	Count   int    `json:"count"`
	Working bool   `json:"working,omitempty"`
	URL     string `json:"url"`
	// Goals are the track's open goals, each a line under it.
	Goals []SideGoal `json:"goals,omitempty"`
}

// SideGoal is an open goal's line under its track: its page, and a dot
// when one of its runs is at work.
type SideGoal struct {
	Track   string `json:"track,omitempty"`
	Title   string `json:"title"`
	URL     string `json:"url"`
	Working bool   `json:"working,omitempty"`
}

// sideGoals are the goals still open, active or parked.
func sideGoals(gs []goals.Goal) []SideGoal {
	var out []SideGoal
	for _, g := range gs {
		if g.State != goals.Active && g.State != goals.Parked {
			continue
		}
		sg := SideGoal{Track: g.Track, Title: g.Title, URL: goalURL(g.ID)}
		for _, r := range g.Runs {
			if r.State == goals.Working || r.State == goals.Checking || r.State == goals.Flying {
				sg.Working = true
			}
		}
		if sg.URL != "" {
			out = append(out, sg)
		}
	}
	return out
}

// BuildSide counts what each track holds from Today unfiltered: the cards
// waiting on him, and whether a run in it is at work.
func BuildSide(t Today, ts []Track) Side {
	s := Side{Count: t.Count}
	count := map[string]int{}
	for _, v := range t.cards() {
		count[v.Track]++
	}
	working := map[string]bool{}
	for _, r := range t.Runs {
		if r.Dot == dotWorking {
			working[r.Track] = true
		}
	}
	byTrack := map[string][]SideGoal{}
	known := map[string]bool{}
	for _, tr := range ts {
		known[tr.Label] = true
	}
	for _, g := range t.Goals {
		if known[g.Track] {
			byTrack[g.Track] = append(byTrack[g.Track], g)
		} else {
			s.Goals = append(s.Goals, g)
		}
	}
	for _, tr := range ts {
		s.Tracks = append(s.Tracks, SideTrack{Label: tr.Label, Name: tr.Name, Count: count[tr.Label], Working: working[tr.Label], URL: trackURL(tr.Label), Goals: byTrack[tr.Label]})
	}
	return s
}

// cards are the rows waiting on him, the one on top first.
func (t Today) cards() []CardView {
	var out []CardView
	if t.Move != nil {
		out = append(out, *t.Move)
	}
	return append(out, t.Also...)
}

// trackURL is Today filtered to a track.
func trackURL(label string) string { return "/?track=" + url.QueryEscape(label) }

// sideData is what the side list's template renders: the list, the page
// he's on (its path, which the line opening it carries too), and the
// version it was built at.
type sideData struct {
	Side Side
	Here string
	Ver  string
}

// sideLine is a line as its template draws it: Here when it opens the page
// he's on.
func sideLine(u, here string) bool { return here != "" && u == here }

package web

import (
	"net/url"
)

// Side is the list beside every page: Today with how many cards wait on
// him, then each track from tracks.yaml with its own count and a dot when
// something in it is at work. A click filters Today to the track. Every
// line goes somewhere.
type Side struct {
	Count  int         `json:"count"`
	Tracks []SideTrack `json:"tracks,omitempty"`
}

// SideTrack is one track's line.
type SideTrack struct {
	Label   string `json:"label"`
	Name    string `json:"name"`
	Count   int    `json:"count"`
	Working bool   `json:"working,omitempty"`
	URL     string `json:"url"`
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
	for _, tr := range ts {
		s.Tracks = append(s.Tracks, SideTrack{Label: tr.Label, Name: tr.Name, Count: count[tr.Label], Working: working[tr.Label], URL: trackURL(tr.Label)})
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

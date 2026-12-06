package web

import (
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/ashvinbhat/ox/internal/desktop"
	"github.com/ashvinbhat/ox/internal/drover"
)

// Jump is one thing ⌘K can open: a card, a chat (Drover's or the desktop
// app's, they're the same to him), a run or a track. Kind is its chip
// ("Chat", "Run", "Track", or the card's own kind); Where is the muted
// context after it. Go is what Enter does.
type Jump struct {
	Kind  string    `json:"kind"`
	Tone  string    `json:"tone"`
	Title string    `json:"title"`
	Where string    `json:"where,omitempty"`
	Go    Action    `json:"go"`
	At    time.Time `json:"-"` // when it last moved, for ranking
	what  int       // cards, then chats, then the rest: the order a tie falls in
}

const (
	jumpCard = iota
	jumpChat
	jumpOther
)

// jumpMax is how many results the box shows.
const jumpMax = 12

// jumps is everything ⌘K searches: the cards on Today, every Drover chat,
// open or closed; the desktop app's chats, but those he continued here,
// which their Drover chat stands for; crew runs and tracks. Nothing goes
// in without somewhere to go.
func jumps(t Today, in Inputs, chats []drover.Meta) []Jump {
	var out []Jump
	for _, v := range t.cards() {
		if v.Chat {
			continue // listed as its chat
		}
		out = append(out, Jump{Kind: v.Kind, Tone: v.Tone, Title: v.Question, Where: v.TrackName, Go: Action{Label: labelOpen, URL: cardURL(v)}, At: v.Since, what: jumpCard})
	}
	forked := map[string]bool{}
	for _, c := range chats {
		if c.Thread != "" {
			forked[c.Thread] = true
		}
		out = append(out, Jump{Kind: "Chat", Tone: toneLavender, Title: c.Title, Where: chatWhere(c.State), Go: openChat(c), At: c.Updated, what: jumpChat})
	}
	for _, th := range in.Threads {
		u := threadURL(th.ID)
		if u == "" || forked[th.ID] {
			continue
		}
		out = append(out, Jump{Kind: "Chat", Tone: toneLavender, Title: th.Title, Where: stateWords(th.State), Go: Action{Label: labelOpen, URL: u}, At: th.LastActive, what: jumpChat})
	}
	mine := goalCrew(in.Goals)
	for _, g := range in.Goals {
		state, _ := goalState(g, in.Off.On, in.Live)
		if u := goalURL(g.ID); u != "" {
			out = append(out, Jump{Kind: "Goal", Tone: toneLavender, Title: g.Title, Where: state, Go: Action{Label: labelOpen, URL: u}, At: g.Updated, what: jumpOther})
		}
		for _, r := range g.Runs {
			if u := runURL(r.ID); u != "" {
				out = append(out, Jump{Kind: "Run", Tone: toneSky, Title: r.Title, Where: g.Title + ": " + runLine(r, in.Off.On), Go: Action{Label: labelOpen, URL: u}, At: r.Created, what: jumpOther})
			}
		}
	}
	for _, c := range in.Crew {
		if mine[c.ID] {
			continue // listed as its goal's run
		}
		if u := runURL(c.ID); u != "" {
			out = append(out, Jump{Kind: "Run", Tone: toneSky, Title: c.Goal, Where: c.Agent + " run, " + c.State, Go: Action{Label: labelOpen, URL: u}, At: c.Started, what: jumpOther})
		}
	}
	for _, tr := range in.Tracks {
		out = append(out, Jump{Kind: "Track", Tone: toneGrey, Title: tr.Name, Go: Action{Label: labelOpen, URL: trackURL(tr.Label)}, what: jumpOther})
	}
	return out
}

// cardURL is where a card opens: Today, at the card.
func cardURL(v CardView) string {
	if v.Track != "" {
		return trackURL(v.Track) + "#card-" + v.ID
	}
	return "/#card-" + v.ID
}

// stateWords is a desktop chat's state as ⌘K says it.
func stateWords(s desktop.State) string {
	if s == desktop.StateStuck {
		return "went quiet"
	}
	return string(s)
}

func chatWhere(s drover.State) string {
	switch s {
	case drover.StatePermit:
		return "card waiting"
	case drover.StateWorking:
		return "working"
	case drover.StateClosed:
		return "closed"
	}
	return ""
}

// rankJumps orders what matches q: the best match first, then the most
// recent, then cards before chats before the rest. Every word of q must match
// the title or where it's from. An empty q lists the most recent.
func rankJumps(all []Jump, q string, n int) []Jump {
	words := strings.Fields(strings.ToLower(q))
	type scored struct {
		Jump
		score int
	}
	var hits []scored
	for _, j := range all {
		title, where := strings.ToLower(j.Title), strings.ToLower(j.Where+" "+j.Kind)
		score := 0
		for _, w := range words {
			s := matchScore(title, w)
			if s == 0 && strings.Contains(where, w) {
				s = 1
			}
			if s == 0 {
				score = -1
				break
			}
			score += s
		}
		if score < 0 {
			continue
		}
		hits = append(hits, scored{j, score})
	}
	sort.SliceStable(hits, func(a, b int) bool {
		x, y := hits[a], hits[b]
		if x.score != y.score {
			return x.score > y.score
		}
		if !x.At.Equal(y.At) {
			return x.At.After(y.At)
		}
		return x.what < y.what
	})
	out := make([]Jump, 0, min(n, len(hits)))
	for i := 0; i < len(hits) && i < n; i++ {
		out = append(out, hits[i].Jump)
	}
	return out
}

// matchScore is how well a word matches a title: 4 at its start, 3 at the
// start of one of its words, 2 inside a word, 0 not at all.
func matchScore(title, w string) int {
	if strings.HasPrefix(title, w) {
		return 4
	}
	best := 0
	for i := strings.Index(title, w); i >= 0; {
		s := 2
		if r := []rune(title[:i]); len(r) > 0 && !unicode.IsLetter(r[len(r)-1]) && !unicode.IsDigit(r[len(r)-1]) {
			s = 3
		}
		best = max(best, s)
		next := strings.Index(title[i+1:], w)
		if next < 0 {
			break
		}
		i += 1 + next
	}
	return best
}

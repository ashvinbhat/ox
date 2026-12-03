package web

import (
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/ashvinbhat/ox/internal/drover"
)

// Jump is one thing ⌘K can open: a chat (Drover's or the desktop app's,
// they're the same to him) or an ask. Kind is its chip ("Chat", or the
// ask's own kind); Where is the muted context after it. Go is what Enter
// does.
type Jump struct {
	Kind  string    `json:"kind"`
	Tone  string    `json:"tone"`
	Title string    `json:"title"`
	Where string    `json:"where,omitempty"`
	Go    Action    `json:"go"`
	At    time.Time `json:"-"` // when it last moved, for ranking
	what  int       // chats, then asks: the order a tie falls in
}

const (
	jumpChat = iota
	jumpAsk
)

// jumpMax is how many results the box shows.
const jumpMax = 12

// jumps is everything ⌘K searches: every Drover chat, open or closed; the
// desktop app's chats, but those he continued here, which their Drover chat
// stands for; and the asks on home. Nothing goes in without somewhere to go.
func jumps(h Home, threads []Thread, chats []drover.Meta) []Jump {
	var out []Jump
	forked := map[string]bool{}
	open := map[string]drover.Meta{}
	for _, c := range chats {
		if c.Thread != "" {
			forked[c.Thread] = true
		}
		if c.Ask != nil && c.State != drover.StateClosed {
			open[c.Ask.ID] = c
		}
		out = append(out, Jump{Kind: "Chat", Tone: toneLavender, Title: c.Title, Where: chatWhere(c.State), Go: openChat(c)[0], At: c.Updated, what: jumpChat})
	}
	for _, t := range threads {
		u := threadURL(t.ID)
		if u == "" || forked[t.ID] {
			continue
		}
		out = append(out, Jump{Kind: "Chat", Tone: toneLavender, Title: t.Title, Where: stateWords(t.State), Go: Action{Label: labelOpen, URL: u}, At: t.LastActive, what: jumpChat})
	}
	var items []Item
	if h.Top != nil {
		items = append(items, *h.Top)
	}
	items = append(items, h.Also...)
	for _, it := range items {
		if _, ok := cutChat(it.ID); ok {
			continue // listed as its chat
		}
		out = append(out, Jump{Kind: it.Kind, Tone: it.Tone, Title: it.Text, Where: it.Where, Go: goTo(it, open), At: it.Since, what: jumpAsk})
	}
	return out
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
// recent, then chats before asks. Every word of q must match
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

package web

import (
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/ashvinbhat/ox/internal/desktop"
	"github.com/ashvinbhat/ox/internal/drover"
)

// Rail is the list beside every chat, so moving between things never means
// going home first: what needs him, the same items in the same order as
// home's "your move" and "also needs you", then his open chats, Drover's
// and the desktop app's alike. Every line goes somewhere on a click.
type Rail struct {
	Needs []RailLine `json:"needs,omitempty"`
	Chats []RailLine `json:"chats,omitempty"`
}

// RailLine is one line of the rail. Dot is its state as a CSS class: an
// ask's chip tone, or a chat's waiting, working, quiet or answered. State
// is a chat's few muted words. Go is where a click takes him.
type RailLine struct {
	ID    string `json:"id"`
	Text  string `json:"text"`
	Dot   string `json:"dot"`
	State string `json:"state,omitempty"`
	Go    Action `json:"go"`
}

// Chat dots.
const (
	dotWaiting  = "waiting"  // a card or a question waits on him
	dotWorking  = "working"  // at work
	dotQuiet    = "quiet"    // its turn went silent
	dotAnswered = "answered" // his move
)

// dotOrder is the order CHATS go in: what waits on him first.
var dotOrder = map[string]int{dotWaiting: 0, dotWorking: 1, dotQuiet: 1, dotAnswered: 2}

// BuildRail lays out the rail from home and what home was built from.
// CHATS go by whose move it is (waiting on him, at work, answered), then
// newest first by when each began, so a line moves only when its state
// does, never because another chat wrote a line.
func BuildRail(h Home, in Inputs) Rail {
	var r Rail
	open := openChats(in.Chats)
	var items []Item
	if h.Top != nil {
		items = append(items, *h.Top)
	}
	items = append(items, h.Also...)
	for _, it := range items {
		r.Needs = append(r.Needs, RailLine{ID: it.ID, Text: it.Text, Dot: it.Tone, Go: goTo(it, open)})
	}
	type dated struct {
		RailLine
		began time.Time
	}
	var chats []dated
	forked := map[string]bool{}
	for _, c := range in.Chats {
		if c.Thread != "" {
			forked[c.Thread] = true
		}
		if c.State == drover.StateClosed {
			continue
		}
		dot, state := chatDot(c)
		chats = append(chats, dated{RailLine{ID: chatPrefix + c.ID, Text: c.Title, Dot: dot, State: state, Go: openChat(c.Meta)[0]}, c.Created})
	}
	for _, t := range in.Threads {
		u := threadURL(t.ID)
		if u == "" || forked[t.ID] {
			continue
		}
		var dot string
		switch t.State {
		case desktop.StateNeedsYou:
			dot = dotWaiting
		case desktop.StateWorking:
			dot = dotWorking
		case desktop.StateStuck:
			dot = dotQuiet
		default:
			continue // done, in review or parked: not open
		}
		began := t.Started
		if began.IsZero() {
			began = t.LastActive
		}
		chats = append(chats, dated{RailLine{ID: "desktop:" + t.ID, Text: t.Title, Dot: dot, State: stateWords(t.State), Go: Action{Label: labelOpen, URL: u}}, began})
	}
	sort.SliceStable(chats, func(i, j int) bool {
		if a, b := dotOrder[chats[i].Dot], dotOrder[chats[j].Dot]; a != b {
			return a < b
		}
		return chats[i].began.After(chats[j].began)
	})
	for _, c := range chats {
		r.Chats = append(r.Chats, c.RailLine)
	}
	return r
}

// stateWords is a desktop chat's state as the rail and ⌘K say it.
func stateWords(s desktop.State) string {
	if s == desktop.StateStuck {
		return "went quiet"
	}
	return string(s)
}

// chatDot is a Drover chat's dot and its state in a word or two.
func chatDot(c drover.Summary) (dot, state string) {
	switch {
	case c.State == drover.StatePermit:
		return dotWaiting, units(max(c.Cards, 1), "card")
	case c.State == drover.StateWorking || c.Queued != "":
		return dotWorking, "working"
	case c.Failed:
		return dotAnswered, "hit a problem"
	case c.Status == "Not started" || c.Status == "New chat":
		return dotAnswered, "not started"
	}
	return dotAnswered, "answered"
}

// openChats are the chats not closed, by the ask each was opened about.
func openChats(chats []drover.Summary) map[string]drover.Meta {
	out := map[string]drover.Meta{}
	for _, c := range chats {
		if c.Ask != nil && c.State != drover.StateClosed {
			out[c.Ask.ID] = c.Meta
		}
	}
	return out
}

// goTo is where a line or a jump result takes him: the item's main action.
// That's Open: its conversation, or a new chat about it, unless a chat about
// it is already open, which it opens instead. An item whose main action
// puts it away (only when chats don't run here) opens home at it, where all
// its actions are: a click never snoozes or drops anything.
func goTo(it Item, open map[string]drover.Meta) Action {
	if len(it.Actions) == 0 {
		return Action{Label: labelOpen, URL: homeAt(it.ID)}
	}
	main := it.Actions[0]
	switch {
	case main.URL != "":
		return main
	case main.Talk != "":
		if m, ok := open[main.Talk]; ok {
			return openChat(m)[0]
		}
		return main
	}
	return Action{Label: labelOpen, URL: homeAt(it.ID)}
}

// homeAt is home with one item selected and open.
func homeAt(id string) string { return "/?at=" + url.QueryEscape(id) }

// homeAtPath is a link homeAt makes.
var homeAtPath = regexp.MustCompile(`^/\?at=[A-Za-z0-9%._~+-]{1,300}$`)

func cutChat(id string) (string, bool) { return strings.CutPrefix(id, chatPrefix) }

// railData is what the rail's template renders: the rail, the page he's on
// (its path, which a line opening it carries too), and the version it was
// built at.
type railData struct {
	Rail Rail
	Here string
	Ver  string
}

// railLine is a line as its template draws it: Here when it opens the page
// he's on.
func railLine(l RailLine, here string) struct {
	Line RailLine
	Here bool
} {
	return struct {
		Line RailLine
		Here bool
	}{l, here != "" && l.Go.URL == here}
}

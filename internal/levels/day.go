package levels

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/drover"
	"github.com/ashvinbhat/ox/internal/goals"
)

// The day, and the week: three cards on a rhythm, each made by code from
// what ox keeps, never by a model.
//   - Morning, at the start of his hours: the top 3 goals, each with why.
//   - Evening, at the end of his hours: what ox did without asking, each
//     with Undo. A note, nothing to answer.
//   - Friday 17:00: the goals parked a while, to close.

// FridayAt is when Friday's card comes, inside his hours.
const FridayAt = "17:00"

// ParkedFor is how long a goal sits parked, untouched, before Friday
// offers to close it.
const ParkedFor = 7 * 24 * time.Hour

// TopN is how many goals the morning card picks.
const TopN = 3

// Top picks the morning's goals: the active ones, those one answer of his
// unblocks first, then those at work, then the rest; each with why in a
// line. The rest are what it didn't pick, each with why too.
func Top(gs []goals.Goal, all []cards.Card, names map[string]string, now time.Time) (top, rest []cards.Item) {
	type ranked struct {
		it    cards.Item
		score int
		at    time.Time
	}
	open := map[string]cards.Card{}
	for _, c := range cards.Active(all, now) {
		if _, ok := open[c.Goal]; !ok && c.Goal != "" {
			open[c.Goal] = c
		}
	}
	var rs []ranked
	for _, g := range gs {
		if g.State != goals.Active {
			continue
		}
		score, why := 5, "nothing moves on it yet"
		if c, ok := open[g.Key()]; ok {
			score, why = 1, "one answer from you unblocks it"
			switch {
			case c.Kind == cards.Merge:
				why = "its PR is up: one merge from you on GitHub"
			case g.Approved.IsZero():
				score, why = 1, "it waits on your Go to start"
			}
		} else if r := liveRun(g); r != nil {
			switch r.State {
			case goals.Checking:
				score, why = 2, fmt.Sprintf("the fresh check runs on run %d", r.N)
			case goals.Working, goals.Flying:
				score, why = 3, fmt.Sprintf("run %d is at work: %s", r.N, r.Title)
			case goals.Review:
				score, why = 2, fmt.Sprintf("run %d's PR is up", r.N)
			case goals.Queued, goals.Paused:
				score, why = 4, fmt.Sprintf("run %d is ready to go on", r.N)
			}
		}
		rs = append(rs, ranked{it: cards.Item{Ref: g.Key(), Title: g.Title, Line: why, Track: names[g.Track]}, score: score, at: g.Updated})
	}
	sort.SliceStable(rs, func(i, j int) bool {
		if rs[i].score != rs[j].score {
			return rs[i].score < rs[j].score
		}
		return rs[i].at.After(rs[j].at)
	})
	for i, r := range rs {
		if i < TopN {
			top = append(top, r.it)
			continue
		}
		r.it.Line = "ranked lower: " + r.it.Line
		rest = append(rest, r.it)
	}
	return top, rest
}

func liveRun(g goals.Goal) *goals.Run {
	for i := range g.Runs {
		if g.Runs[i].State.Live() {
			return &g.Runs[i]
		}
	}
	return nil
}

// MorningCard is the morning's Call: "Make these your top 3 today?".
func MorningCard(day string, top, rest []cards.Item) cards.Card {
	q := fmt.Sprintf("Make these your top %d today?", len(top))
	if len(top) == 1 {
		q = "Make this your top goal today?"
	}
	c := cards.Card{Kind: cards.Call, Question: q, Items: top, Folded: rest, Source: cards.SourceDay + "morning-" + day, Topic: "morning",
		Pick:    "These: each has the line that put it here.",
		Go:      "Runs for these start first, and their cards rank first on Today.",
		Undo:    "Tomorrow's card picks again; reorder any time before Go.",
		Options: []string{"Go"}}
	if len(rest) > 0 {
		c.FoldLine = fmt.Sprintf("Not picked: %d %s, and why", len(rest), plural(len(rest), "goal", "goals"))
	}
	return c
}

// Parked lists the parked goals for Friday: those parked ParkedFor and
// untouched since, to close; and those he touched lately, to keep.
func Parked(gs []goals.Goal, names map[string]string, h Hours, now time.Time) (close, keep []cards.Item) {
	for _, g := range gs {
		if g.State != goals.Parked {
			continue
		}
		since := g.Parked
		if since.IsZero() {
			since = g.Updated
		}
		days := int(now.Sub(since).Hours() / 24)
		line := fmt.Sprintf("parked %d %s", days, plural(days, "day", "days"))
		if hasWork(g) {
			line += " · branches kept"
		}
		it := cards.Item{Ref: g.Key(), Title: g.Title, Line: line, Track: names[g.Track]}
		touched := lastTouch(g, since)
		switch {
		case !touched.IsZero() && now.Sub(touched) < ParkedFor:
			it.Line += " · you touched it " + h.Local(touched).Format("Monday")
			keep = append(keep, it)
		case now.Sub(since) >= ParkedFor:
			close = append(close, it)
		default:
			keep = append(keep, it)
		}
	}
	return close, keep
}

func hasWork(g goals.Goal) bool {
	for _, r := range g.Runs {
		if r.Crew != "" {
			return true
		}
	}
	return false
}

// lastTouch is the last time anything moved on a goal after it was
// parked: a run's log, an answer, the goal itself.
func lastTouch(g goals.Goal, since time.Time) time.Time {
	var last time.Time
	after := since.Add(time.Minute)
	if g.Updated.After(after) {
		last = g.Updated
	}
	for _, r := range g.Runs {
		for _, l := range r.Log {
			if l.At.After(after) && l.At.After(last) {
				last = l.At
			}
		}
		for _, a := range r.Answers {
			if a.At.After(after) && a.At.After(last) {
				last = a.At
			}
		}
	}
	return last
}

// FridayCard is Friday's Call: "Close these parked goals?".
func FridayCard(week string, close, keep []cards.Item) cards.Card {
	n := len(close)
	c := cards.Card{Kind: cards.Call, Question: "Close these parked goals?", Items: close, Folded: keep, Source: cards.SourceDay + "friday-" + week, Topic: "friday",
		Pick:    fmt.Sprintf("Close %d: parked a week or more and untouched since.", n),
		Go:      "Closes them. Closing keeps the branches and notes; reopening is one click from Archive.",
		Undo:    "Reopen a goal from Archive.",
		Options: []string{fmt.Sprintf("Close %d", n), "Keep all"}}
	if len(keep) > 0 {
		c.FoldLine = fmt.Sprintf("Kept: %d you touched lately", len(keep))
	}
	return c
}

// Line is one thing ox did without asking, with its Undo.
type Line struct {
	ID     string    `json:"id"`
	Text   string    `json:"text"`
	Track  string    `json:"track,omitempty"`
	Undo   string    `json:"undo,omitempty"` // the POST that undoes it
	Undone bool      `json:"undone,omitempty"`
	At     time.Time `json:"at"`
}

// Evening is the evening note: what ox did without asking since the last
// one, each with Undo.
type Evening struct {
	Day      string    `json:"day"`
	At       time.Time `json:"at"`
	Lines    []Line    `json:"lines,omitempty"`
	Restarts int       `json:"restarts,omitempty"`
}

// Empty says there's nothing to tell.
func (e Evening) Empty() bool { return len(e.Lines) == 0 && e.Restarts == 0 }

// Never is the line that stays on every evening note.
const Never = "Never on this list: sends as you, merges, deletes, prod. Those always ask."

// What Drover does without asking, from slice 2b's log.
var justDoes = map[drover.ActKind]bool{drover.ActMemory: true, drover.ActSnooze: true, drover.ActDrop: true, drover.ActTask: true, drover.ActDecision: true}

// BuildEvening is the note for the day ending at h's end on day's date:
// everything since the end of the day before. cards must carry their
// track's label.
func BuildEvening(day time.Time, h Hours, all []cards.Card, acts []drover.Act, gs []goals.Goal) Evening {
	end := h.EndOn(day).Add(time.Minute - time.Nanosecond)
	from := h.EndOn(day.Add(-24 * time.Hour)).Add(time.Minute)
	in := func(t time.Time) bool { return !t.Before(from) && !t.After(end) }
	e := Evening{Day: h.Day(day), At: h.EndOn(day)}
	for _, a := range acts {
		if !justDoes[a.Kind] || (a.State != drover.ActDone && a.State != drover.ActUndone) || !in(a.Done) {
			continue
		}
		l := Line{ID: a.ID, Text: a.Line, At: a.Done, Undone: a.State == drover.ActUndone}
		if a.Undoable() {
			l.Undo = "/drover/acts/" + a.ID + "/undo"
		}
		e.Lines = append(e.Lines, l)
	}
	for _, c := range all {
		switch {
		case c.ByOx() && in(c.AnsweredAt):
			l := Line{ID: c.ID, Text: autoWords(c), Track: c.Track, At: c.AnsweredAt, Undone: !c.Undone.IsZero()}
			if !l.Undone {
				l.Undo = "/cards/" + c.ID + "/undo"
			}
			e.Lines = append(e.Lines, l)
		case c.State == cards.Open && !c.Undone.IsZero() && in(oxAt(c)):
			e.Lines = append(e.Lines, Line{ID: c.ID, Text: autoWords(c), Track: c.Track, At: oxAt(c), Undone: true})
		case c.State == cards.Withdrawn && c.Auto && strings.Contains(c.Why, "merged") && in(c.Updated):
			e.Lines = append(e.Lines, Line{ID: c.ID, Text: fmt.Sprintf("Closed %q: %s", clip(c.Question), c.Why), Track: c.Track, At: c.Updated,
				Undo: "/cards/" + c.ID + "/keep"})
		case c.State == cards.Open && !c.Kept.IsZero() && in(c.Kept):
			e.Lines = append(e.Lines, Line{ID: c.ID, Text: fmt.Sprintf("Closed %q when its PR merged", clip(c.Question)), Track: c.Track, At: c.Kept, Undone: true})
		}
	}
	for _, g := range gs {
		for _, r := range g.Runs {
			for _, l := range r.Log {
				if in(l.At) && strings.Contains(l.Text, "restarted at step") {
					e.Restarts++
				}
			}
		}
	}
	sort.SliceStable(e.Lines, func(i, j int) bool { return e.Lines[i].At.Before(e.Lines[j].At) })
	return e
}

// oxAt is when ox answered a card he then undid: the note that listed it
// keeps it, marked undone, even when he undid it after the day's end.
func oxAt(c cards.Card) time.Time {
	if !c.OxAt.IsZero() {
		return c.OxAt
	}
	return c.Undone
}

// autoWords say what ox did on a card on its own.
func autoWords(c cards.Card) string {
	q := strings.TrimSuffix(clip(c.Question), "?")
	answer := c.Answer
	if answer == "" {
		answer = c.Noted
	}
	why := ", on the track's level"
	switch c.AnsweredIn {
	case cards.InAhead:
		why = ", after its 15-minute wait"
	case cards.InRule:
		why = ", as you said ox didn't need to ask"
	}
	if !c.Undone.IsZero() && c.State == cards.Open {
		answer, why = c.Noted, "" // his Undo cleared how ox answered it
	}
	// "Start the goal: X" says what was done; "Start: Start the goal: X"
	// says it twice.
	if a, w := strings.Fields(answer), strings.Fields(q); len(a) > 0 && len(w) > 0 && strings.EqualFold(a[0], w[0]) {
		return q + why
	}
	return answer + ": " + q + why
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

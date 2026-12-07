package levels

import (
	"fmt"
	"strings"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/tracks"
)

// Earned trust: every card with buttons notes Drover's pick before he
// answers (cards.Card.Noted). When he keeps picking the same on a track,
// ox suggests the next level down, as a card.
const (
	// TrustWindow is how far back the count looks.
	TrustWindow = 14 * 24 * time.Hour
	// TrustMin is how many answers the count needs.
	TrustMin = 12
	// TrustOf and TrustIn: at least 11 of every 12 the same.
	TrustOf, TrustIn = 11, 12
)

// Tally is how often he picked what Drover would have, on one track.
type Tally struct {
	Total, Agreed int
	Misses        []string // each miss in plain words, newest first
}

// Count tallies a track's cards answered in the window since from: his
// answers against Drover's noted pick, and ox's own answers he let stand
// (one he undid is a miss). cards must carry their track's label.
func Count(all []cards.Card, track string, from, now time.Time) Tally {
	var t Tally
	start := now.Add(-TrustWindow)
	if from.After(start) {
		start = from
	}
	for _, c := range all {
		if c.Track != track || c.State != cards.Answered || c.Noted == "" || c.AnsweredAt.Before(start) || c.AnsweredAt.After(now) {
			continue
		}
		switch {
		case c.AnsweredIn == cards.InToday || c.AnsweredIn == cards.InDrover:
			t.Total++
			if c.Answer == c.Noted {
				t.Agreed++
			} else {
				t.Misses = append([]string{fmt.Sprintf("on %q Drover would have picked %q; you picked %q", clip(c.Question), c.Noted, c.Answer)}, t.Misses...)
			}
		case cards.Auto(c.AnsweredIn):
			t.Total++
			if c.Undone.IsZero() {
				t.Agreed++
			} else {
				t.Misses = append([]string{fmt.Sprintf("ox went with %q on %q and you undid it", c.Noted, clip(c.Question))}, t.Misses...)
			}
		}
	}
	return t
}

// Next is the level earned trust suggests after level, if the tally has
// earned it: at least TrustMin answers, TrustOf in every TrustIn the same.
func Next(level tracks.Level, t Tally) (tracks.Level, bool) {
	if t.Total < TrustMin || t.Agreed*TrustIn < t.Total*TrustOf {
		return "", false
	}
	switch level {
	case tracks.Asks:
		return tracks.Ahead, true
	case tracks.Ahead:
		return tracks.After, true
	}
	return "", false
}

// Ask is the card earned trust raises for a track.
func Ask(track, name string, to tracks.Level, t Tally) cards.Card {
	q := fmt.Sprintf("Let %s go ahead unless you stop it?", name)
	if to == tracks.After {
		q = fmt.Sprintf("Let %s decide and tell you after?", name)
	}
	note := fmt.Sprintf("For 2 weeks Drover noted what it would pick on each %s card before you answered. You picked the same %d times out of %d.", name, t.Agreed, t.Total)
	switch len(t.Misses) {
	case 0:
	case 1:
		note += " The one miss: " + t.Misses[0] + "."
	default:
		n := min(len(t.Misses), 2)
		note += fmt.Sprintf(" The latest misses: %s.", strings.Join(t.Misses[:n], "; "))
	}
	return cards.Card{Kind: cards.Call, Track: track, Question: q, Note: note,
		Pick:    "Yes: you and Drover keep picking the same here.",
		Go:      fmt.Sprintf("Sets %s to %q. Sends, merges, deletes, prod and money still ask.", name, to.Words()),
		Undo:    "Set it back on Levels, any time.",
		Options: []string{"Yes", "Not yet"}, Source: cards.SourceDay + "trust-" + track, Topic: "trust"}
}

func clip(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 80 {
		return string(r[:79]) + "…"
	}
	return s
}

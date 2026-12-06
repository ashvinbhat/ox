package cli

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/ashvinbhat/ox/internal/asks"
	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/drover"
	"github.com/ashvinbhat/ox/internal/stops"
	"github.com/ashvinbhat/ox/internal/tracks"
)

// syncCards brings the cards in line with the asks queue: every ask he
// can answer is a card, and an open card whose ask resolved, was dropped,
// or whose PR or thread ended is withdrawn. threads must be every thread,
// not a track's: a thread left out reads as finished.
func syncCards(oxHome string, q asks.Queue, in asks.Inputs, threads []nowThread, dropped map[string]time.Time, now time.Time) {
	list, _ := stops.Load(oxHome)
	forked := forkedThreads(oxHome)
	src := cards.Sources{Gone: map[string]string{}, Snoozed: map[string]time.Time{}}
	add := func(a asks.Ask) {
		if a.Kind == asks.KindQuestion && forked[a.Thread] {
			return // he replied in ox: the chat that continues it stands for it
		}
		if c, ok := cards.FromAsk(a, list); ok {
			src.Cards = append(src.Cards, c)
		}
	}
	for _, a := range q.Waiting {
		add(a)
	}
	for _, a := range q.Snoozed {
		add(a)
		if at, ok := in.Snoozed[a.ID]; ok {
			src.Snoozed[cards.SourceAsk+a.ID] = at.Add(asks.SnoozeFor)
		}
	}
	for _, a := range q.Resolved {
		src.Gone[cards.SourceAsk+a.ID] = "resolved: " + a.Resolved
	}
	for id := range dropped {
		src.Gone[cards.SourceAsk+id] = "you dropped it"
	}
	for _, t := range threads {
		if forked[t.SessionID] {
			src.Gone[cards.SourceAsk+"question:"+t.SessionID] = "you replied to the thread in ox"
		}
	}
	live := map[string]bool{}
	for _, t := range threads {
		live[t.SessionID] = true
	}
	src.Ended = func(c cards.Card) string {
		if ref, ok := strings.CutPrefix(c.Goal, "pr:"); ok {
			if state, _, known := asks.Closed(ref, in); known && state != asks.StateOpen {
				return ref + " " + strings.ToLower(state)
			}
		}
		thread := c.Thread
		if t, ok := strings.CutPrefix(c.Goal, "thread:"); ok && thread == "" {
			thread = t
		}
		// No threads read means the app's folder couldn't be read, not that
		// every thread finished.
		if thread != "" && len(live) > 0 && !live[thread] {
			return "its thread was archived"
		}
		return ""
	}
	if err := cards.Sync(oxHome, src, now); err != nil {
		fmt.Fprintf(os.Stderr, "warning: update cards: %v\n", err)
	}
}

// forkedThreads are the desktop threads he continued in ox: a Drover chat
// stands for each.
func forkedThreads(oxHome string) map[string]bool {
	out := map[string]bool{}
	metas, _ := drover.NewStore(oxHome).List()
	for _, m := range metas {
		if m.Thread != "" {
			out[m.Thread] = true
		}
	}
	return out
}

// cardTrack is the track a card shows under: the one it names, else its
// thread's, else the first whose term starts a word in what it says.
func cardTrack(c cards.Card, threads map[string]nowThread, ts []tracks.Track) string {
	if c.Track != "" {
		if t := tracks.ByLabel(ts, c.Track); t != nil {
			return t.Label()
		}
		if t := tracks.Pick(ts, "", c.Track); t != nil {
			return t.Label()
		}
	}
	if t, ok := threads[c.Thread]; ok && t.Track != "" {
		return t.Track
	}
	ref, _ := strings.CutPrefix(c.Goal, "pr:")
	if t := tracks.Of(ts, c.Question, c.Where, ref); t != nil {
		return t.Label()
	}
	return ""
}

// waitingCards are the cards waiting on him and those snoozed, each with
// the track it shows under.
func waitingCards(oxHome string, threads []nowThread, ts []tracks.Track, now time.Time) (active, snoozed []cards.Card, all []cards.Card) {
	all, err := cards.Load(oxHome)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: read cards: %v\n", err)
	}
	byID := map[string]nowThread{}
	for _, t := range threads {
		byID[t.SessionID] = t
	}
	for i := range all {
		all[i].Track = cardTrack(all[i], byID, ts)
	}
	return cards.Active(all, now), cards.Snoozed(all, now), all
}

// askOf is a card as `ox asks` and the brief list it: a sourced card keeps
// its ask's id and kind, so `ox asks drop <id>` and the skills that read
// `ox asks --json` work as before; a raised card is a question with its
// card's id.
func askOf(c cards.Card) asks.Ask {
	a := asks.Ask{ID: c.ID, Kind: asks.KindQuestion, What: string(c.Kind) + ": " + c.Question, Where: c.Where, Link: c.Link,
		Thread: c.Thread, Track: c.Track, Since: c.Created, Minutes: 2, Card: c.ID, Stale: c.Note == stillNeededNote}
	if id, ok := strings.CutPrefix(c.Source, cards.SourceAsk); ok {
		a.ID = id
		kind, _, _ := strings.Cut(id, ":")
		a.Kind = asks.Kind(kind)
	}
	switch a.Kind {
	case asks.KindReview, asks.KindMerge, asks.KindMemory, asks.KindRecap:
		a.What = c.Question
	}
	if c.Thread != "" && a.Kind == asks.KindQuestion {
		a.Link = c.Thread
	}
	if c.Thread == "" && a.Kind == asks.KindQuestion && c.Where == "" {
		a.Where = "card " + c.ID
	}
	if settled, ok := strings.CutSuffix(c.Note, settledSuffix); ok && settled != "" {
		a.Settled = strings.ToLower(settled[:1]) + settled[1:]
	}
	switch a.Kind {
	case asks.KindReview:
		a.Minutes = 30
	case asks.KindMerge:
		a.Minutes = 1
	case asks.KindMemory, asks.KindRecap:
		a.Minutes = 5
	}
	return a
}

const (
	stillNeededNote = "Still needed? It's been waiting over 3 days."
	settledSuffix   = "; still needed?"
)

// onCards puts the cards in the queue's place: what waits on him is the
// open cards, first on their goals, not snoozed.
func onCards(q asks.Queue, active, snoozed []cards.Card) asks.Queue {
	q.Waiting, q.Snoozed = nil, nil
	for _, c := range active {
		q.Waiting = append(q.Waiting, askOf(c))
	}
	for _, c := range snoozed {
		q.Snoozed = append(q.Snoozed, askOf(c))
	}
	return q
}

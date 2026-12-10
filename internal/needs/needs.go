// Package needs is the one answer to "what needs Ashvin?": the open cards
// as Today shows them (open, not snoozed, first on their goal), then the
// chats waiting on him to allow a step. Every place that shows a count
// takes it from Of: ox asks, ox now, the brief, Today, the side list. Each
// item is there once: a thread a card stands for has no row of its own.
//
// A thread that ended its turn on words the card gate stopped (no stop
// kind, or a pointer at an open card) makes no card. It's a quiet row,
// "ended on: …", out of the count.
package needs

import (
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
)

// Chat is a chat waiting on him to allow a step: its Allow card lives in
// the chat.
type Chat struct {
	ID       string
	Thread   string // the desktop thread it continues, if any
	Title    string
	Question string
	Since    time.Time
}

// Thread is a desktop thread that ended its turn waiting on him.
type Thread struct {
	ID, Title, Track string
	Ask              string // the words it ended on
	Since            time.Time
	// Aside says he dropped or snoozed its question, or a merged PR
	// settled it; Forked that he carried it on in ox, whose chat stands
	// for it.
	Aside, Forked bool
}

// Item is one thing that needs him: a card, or a chat's Allow.
type Item struct {
	Card *cards.Card
	Chat *Chat
}

// Quiet is a thread that ended on words no card stands for.
type Quiet struct {
	Thread
	// Card is the open card its words point at: the row links there.
	Card string
}

// List is what needs him, in the order he sees it, and the quiet rows.
type List struct {
	Items []Item
	Quiet []Quiet
}

// Count is how many things need him: the one count every page shows.
func (l List) Count() int { return len(l.Items) }

// Cards are the list's cards, in order.
func (l List) Cards() []cards.Card {
	var out []cards.Card
	for _, it := range l.Items {
		if it.Card != nil {
			out = append(out, *it.Card)
		}
	}
	return out
}

// Of decides what needs him from every card, the chats waiting on an
// Allow and the threads that ended waiting on him.
func Of(all []cards.Card, chats []Chat, threads []Thread, now time.Time) List {
	var l List
	for _, c := range cards.Active(all, now) {
		l.Items = append(l.Items, Item{Card: &c})
	}
	for i := range chats {
		l.Items = append(l.Items, Item{Chat: &chats[i]})
	}
	for _, t := range threads {
		if t.Aside || t.Forked || standsFor(t, all) {
			continue
		}
		l.Quiet = append(l.Quiet, Quiet{Thread: t, Card: cards.Points(t.Ask, all)})
	}
	return l
}

// standsFor says whether a card stands for a thread's wait: one open on
// it (snoozed or behind another included), or one he answered or put away
// since the thread last moved.
func standsFor(t Thread, all []cards.Card) bool {
	for _, c := range all {
		if c.Thread != t.ID && c.Goal != "thread:"+t.ID {
			continue
		}
		switch {
		case c.State == cards.Open:
			return true
		case c.State == cards.Answered && !c.AnsweredAt.Before(t.Since):
			return true
		case c.State == cards.Withdrawn && !c.Auto && !c.Updated.Before(t.Since):
			return true
		}
	}
	return false
}

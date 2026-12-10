package needs

import (
	"slices"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
)

var now = time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)

// One count: the open cards as Today shows them (not snoozed, first on
// their goal), then the chats waiting on his Allow. Each is there once.
// A thread a card stands for isn't a second item; one that ended on words
// with no card is a quiet row, out of the count.
func TestOneCountFromOnePlace(t *testing.T) {
	since := now.Add(-time.Hour)
	all := []cards.Card{
		{ID: "c1", State: cards.Open, Kind: cards.Call, Thread: "local_card", Goal: "thread:local_card", Source: "ask:question:local_card", Created: since},
		{ID: "c2", State: cards.Open, Kind: cards.Call, Thread: "local_card", Goal: "thread:local_card", Source: "thread:local_card", Created: since.Add(time.Minute)},
		{ID: "c3", State: cards.Open, Kind: cards.Fact, Source: "cli", Snoozed: now.Add(time.Hour), Thread: "local_snoozed"},
		{ID: "c4", State: cards.Answered, Kind: cards.Call, Thread: "local_answered", AnsweredAt: since.Add(time.Minute)},
		{ID: "c5", State: cards.Withdrawn, Auto: true, Kind: cards.Call, Thread: "local_retired", Updated: since.Add(time.Minute), Why: cards.Quiet},
		{ID: "c6", State: cards.Open, Kind: cards.Merge, Source: "ask:merge:ox#1", Goal: "pr:ox#1", Link: "https://github.com/ashvinbhat/ox/pull/1"},
		{ID: "c7", State: cards.Withdrawn, Kind: cards.Call, Thread: "local_dismissed", Updated: since.Add(time.Minute), Why: cards.Dismissed},
	}
	chats := []Chat{{ID: "chat-1", Thread: "local_forked", Title: "Sync fix", Question: "Allow go test ./...?", Since: since}}
	threads := []Thread{
		{ID: "local_card", Ask: "Call: each page?", Since: since},
		{ID: "local_snoozed", Ask: "Fact: which org?", Since: since},
		{ID: "local_answered", Ask: "Call: ship it?", Since: since},
		{ID: "local_retired", Ask: "What do you want to work on?", Since: since},
		{ID: "local_pointer", Ask: "Reply go on card c6 on Today", Since: since},
		{ID: "local_aside", Ask: "Should I go on?", Since: since, Aside: true},
		{ID: "local_forked", Ask: "Keep going?", Since: since, Forked: true},
		{ID: "local_dismissed", Ask: "Call: again?", Since: since},
	}
	l := Of(all, chats, threads, now)
	var got []string
	for _, it := range l.Items {
		switch {
		case it.Card != nil:
			got = append(got, it.Card.ID)
		case it.Chat != nil:
			got = append(got, it.Chat.ID)
		}
	}
	if want := []string{"c1", "c6", "chat-1"}; !slices.Equal(got, want) {
		t.Errorf("items = %v, want %v: the open cards first on their goal, then the Allow", got, want)
	}
	if l.Count() != 3 || len(l.Cards()) != 2 {
		t.Errorf("count = %d, cards = %d", l.Count(), len(l.Cards()))
	}
	var quiet []string
	for _, q := range l.Quiet {
		quiet = append(quiet, q.ID+"→"+q.Card)
	}
	if want := []string{"local_retired→", "local_pointer→c6"}; !slices.Equal(quiet, want) {
		t.Errorf("quiet rows = %v, want %v: a thread no card stands for, with the open card its words point at", quiet, want)
	}
}

package cards

import (
	"errors"
	"strings"
	"time"

	"github.com/ashvinbhat/ox/internal/asks"
)

// Why a card closed without an answer, in his words.
const (
	// Dismissed is his Dismiss on a card in ox serve.
	Dismissed = "you dismissed it"
	// CarriedOn is a thread that had a new turn in the app after it
	// raised the card: what he said there is the answer it waited on.
	CarriedOn = "you carried on in the app"
)

// ErrKeepsRunning is a Dismiss on a card a goal or its run waits on: the
// engine reads a dismiss there as stop, so Stop on its page says so.
var ErrKeepsRunning = errors.New("this card is a goal's or a run's: stop it from its page instead")

// Dismissable says whether Dismiss is offered on a card: every card but
// the engine's own for a goal or a run, which a dismiss would stop.
func (c Card) Dismissable() bool {
	return c.State == Open && !strings.HasPrefix(c.Source, SourceEngine+"g")
}

// askOf is the ask a sourced card stands for, "" for a raised card.
func askOf(c Card) string {
	id, _ := strings.CutPrefix(c.Source, SourceAsk)
	if id == c.Source {
		return ""
	}
	return id
}

// Dismiss puts a card away until its source moves on, saying why: his
// Dismiss in ox serve, or `ox asks drop` on a card. A card from the asks
// queue drops its ask too, so the queue doesn't raise it again until it
// changes; a thread's card stays put away until the thread moves (the
// engine's hasCard and the queue's raisedFor read it).
func Dismiss(oxHome, id, why string, now time.Time) (Card, error) {
	c, err := Get(oxHome, id)
	if err != nil {
		return Card{}, err
	}
	if c.State == Open && !c.Dismissable() {
		return Card{}, ErrKeepsRunning
	}
	c, err = Withdraw(oxHome, id, why, now)
	if err != nil {
		return c, err
	}
	if ask := askOf(c); ask != "" {
		if err := asks.Act(oxHome, asks.DoDrop, []string{ask}, "", now); err != nil {
			_, _ = Restore(oxHome, id, why, now)
			return Card{}, err
		}
	}
	return c, nil
}

// Undismiss is Dismiss's Undo: the card opens again, and its ask, if it
// has one, is back in the queue.
func Undismiss(oxHome, id, why string, now time.Time) (Card, error) {
	c, err := Restore(oxHome, id, why, now)
	if err != nil {
		return c, err
	}
	if ask := askOf(c); ask != "" {
		if err := asks.Act(oxHome, asks.DoUndrop, []string{ask}, "", now); err != nil {
			return c, err
		}
	}
	return c, nil
}

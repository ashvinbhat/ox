package cards

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// What a track's level, or his "Didn't need to ask me", lets ox do with a
// card: answer it with Drover's pick on its own, after 15 minutes or at
// once. Some cards always ask, at every level, and the store refuses an
// answer ox gives on its own to any of them: the rule lives here, not in
// a prompt.

// AlwaysWhy are the reasons a raiser can give for a card that always asks.
var AlwaysWhy = []string{"prod", "money"}

// Labels Drover's own cards carry: its plan, and a change to its memory,
// skills or settings. Both always ask.
const (
	planLabel   = "Plan"
	changeLabel = "Needs your OK"
)

// BriefLabel is on the Start card of a quick that grew into a goal: it
// asks him for the brief one line wasn't enough for.
const BriefLabel = "Needs a brief"

// Words that put a card on prod or on money, wherever they appear in it.
var (
	prodWords  = regexp.MustCompile(`(?i)\b(prod|production|prd|live (customers?|traffic|data))\b`)
	moneyWords = regexp.MustCompile(`(?i)(\b(spend|spending|spent|pay|paid|payment|purchase|buy|billing|invoice|charge|charged|refund|subscription|subscribe|upgrade the plan|credits?|cost|costs)\b|[$₹€£][0-9]|\b(usd|inr|eur)\b)`)
)

// AlwaysAsks says why a card asks him at every level, or "" when a level
// may answer it with Drover's pick: sends as him, merges, deletes,
// anything on prod, spending money, what only he knows or only he can do
// with his own hands, a question with no
// buttons to pick from, Drover's own plan or settings, and the engine's
// cards about a run that broke.
func AlwaysAsks(c Card) string {
	switch c.Kind {
	case Send:
		return "it sends as you"
	case Merge:
		return "it merges"
	case Delete:
		return "it deletes"
	case Fact:
		return "only you know the answer"
	case Do:
		return "only you can do it"
	}
	switch {
	case c.Always == "prod":
		return "it touches prod"
	case c.Always == "money":
		return "it spends money"
	case len(c.Options) == 0:
		return "it needs your own words"
	case c.Label == planLabel || c.Label == changeLabel:
		return "it's Drover's own plan or settings"
	case strings.HasPrefix(c.Source, SourceDay):
		return "it's about your day"
	case strings.HasPrefix(c.Source, SourceEngine) && (c.Kind != Start || c.Label == BriefLabel):
		return "a run needs you to look at it"
	}
	text := strings.Join([]string{c.Question, c.Pick, c.Go, c.Note, c.Detail, c.Where, strings.Join(c.Options, " ")}, "\n")
	switch {
	case prodWords.MatchString(text):
		return "it touches prod"
	case moneyWords.MatchString(text):
		return "it spends money"
	}
	return ""
}

// Auto says whether ox gave the answer on its own.
func Auto(where string) bool { return where == InAhead || where == InAfter || where == InRule }

// ByOx says whether ox answered the card on its own.
func (c Card) ByOx() bool { return c.State == Answered && Auto(c.AnsweredIn) }

// ErrAlwaysAsks is ox trying to answer a card on its own that asks him at
// every level.
var ErrAlwaysAsks = errors.New("this card always asks you: ox can't answer it on its own")

func slicesContains(list []string, s string) bool { return slices.Contains(list, s) }

// GoAhead sets when a card on a "Goes ahead" track goes, or with a zero
// time takes that back. A card that always asks, or one he stopped, gets
// none.
func GoAhead(oxHome, id string, at, now time.Time) (Card, error) {
	return update(oxHome, id, now, func(c *Card) error {
		if c.State != Open {
			return &Taken{Card: *c}
		}
		if !at.IsZero() && (AlwaysAsks(*c) != "" || !c.Stopped.IsZero()) {
			return ErrAlwaysAsks
		}
		c.GoesAt = at.UTC()
		if at.IsZero() {
			c.GoesAt = time.Time{}
		}
		return nil
	})
}

// StopAhead is his Stop on a card counting down: it waits for his answer
// like any other card.
func StopAhead(oxHome, id string, now time.Time) (Card, error) {
	return update(oxHome, id, now, func(c *Card) error {
		if c.State != Open {
			return &Taken{Card: *c}
		}
		if c.GoesAt.IsZero() {
			return errors.New("this card isn't counting down")
		}
		c.GoesAt, c.Stopped = time.Time{}, now.UTC()
		return nil
	})
}

// GoWithPick is ox answering a card on its own with Drover's pick, its
// first button: where says why (InAhead, InAfter, InRule), rule names his
// rule. A card that always asks is refused, whatever asked for it.
func GoWithPick(oxHome, id, where, rule string, now time.Time) (Card, error) {
	if !Auto(where) {
		return Card{}, fmt.Errorf("%q isn't ox answering on its own", where)
	}
	var out Card
	err := change(oxHome, now, func(f *file) error {
		c, err := f.find(id)
		if err != nil {
			return err
		}
		if c.State != Open {
			return &Taken{Card: *c}
		}
		if AlwaysAsks(*c) != "" {
			return ErrAlwaysAsks
		}
		if Behind(f.Cards, *c) != "" {
			return ErrBehind
		}
		if where == InAhead && (!c.Stopped.IsZero() || c.GoesAt.IsZero() || now.Before(c.GoesAt)) {
			return errors.New("its 15 minutes aren't up, or he stopped it")
		}
		c.State, c.Answer, c.AnsweredIn, c.AnsweredAt, c.Updated = Answered, c.Options[0], where, now.UTC(), now.UTC()
		c.Rule, c.GoHash, c.TakenBack = rule, "", ""
		out = *c
		return nil
	})
	return out, err
}

// Reopen puts an answered card back open, saying why: his Undo of ox's
// own answer, or a send that didn't land. Whoever asked hears it from the
// caller.
// With ping, it pings him again as a new card would.
func Reopen(oxHome, id, why string, ping bool, now time.Time) (Card, error) {
	return update(oxHome, id, now, func(c *Card) error {
		if c.State != Answered {
			return &Taken{Card: *c}
		}
		if ping {
			c.Pinged, c.Reminded = time.Time{}, time.Time{}
		}
		if c.ByOx() {
			c.Undone, c.OxAt = now.UTC(), c.AnsweredAt
		}
		c.State, c.Answer, c.AnsweredIn, c.AnsweredAt, c.GoHash, c.Delivered = Open, "", "", time.Time{}, "", time.Time{}
		c.GoesAt, c.Rule, c.TakenBack = time.Time{}, "", oneLine(why)
		if c.Stopped.IsZero() {
			c.Stopped = now.UTC() // it waits for him now
		}
		return nil
	})
}

// Undid marks ox's own answer on a card as undone, leaving the card
// answered: for the engine's starts, whose undo stops what started.
func Undid(oxHome, id string, now time.Time) (Card, error) {
	return update(oxHome, id, now, func(c *Card) error {
		if !c.ByOx() || !c.Undone.IsZero() {
			return &Taken{Card: *c}
		}
		c.Undone = now.UTC()
		return nil
	})
}

// Keep puts back a card ox closed on its own (its PR merged) and keeps it
// open: ox doesn't close it again.
func Keep(oxHome, id string, now time.Time) (Card, error) {
	return update(oxHome, id, now, func(c *Card) error {
		if c.State != Withdrawn || !c.Auto {
			return &Taken{Card: *c}
		}
		c.State, c.Why, c.Auto, c.Kept = Open, "", false, now.UTC()
		return nil
	})
}

// Pinged notes a ping for a card: a reminder raises it on Today.
// A ping isn't news about the card: Updated stays.
func Pinged(oxHome, id string, reminder bool, now time.Time) error {
	return change(oxHome, now, func(f *file) error {
		c, err := f.find(id)
		if err != nil {
			return err
		}
		c.Pinged = now.UTC()
		if reminder {
			c.Reminded = now.UTC()
		}
		return nil
	})
}

// SetItems changes a day card's list before he answers: the morning's top
// goals in his order, or one swapped for a folded one (the same count);
// Friday's goals to close, any of them but at least one, its Close button
// counting them.
func SetItems(oxHome, id string, refs []string, now time.Time) (Card, error) {
	return update(oxHome, id, now, func(c *Card) error {
		if c.State != Open {
			return &Taken{Card: *c}
		}
		if len(c.Items) == 0 {
			return errors.New("this card has no list to change")
		}
		byRef := map[string]Item{}
		for _, it := range append(append([]Item{}, c.Items...), c.Folded...) {
			byRef[it.Ref] = it
		}
		friday := strings.HasPrefix(c.Source, SourceDay+"friday-")
		switch {
		case friday && len(refs) == 0:
			return errors.New("pick one to close, or answer Keep all")
		case !friday && len(refs) != len(c.Items):
			return fmt.Errorf("pick %d", len(c.Items))
		}
		var items []Item
		seen := map[string]bool{}
		for _, r := range refs {
			it, ok := byRef[r]
			if !ok || seen[r] {
				return fmt.Errorf("%q isn't on the card", r)
			}
			seen[r] = true
			items = append(items, it)
		}
		var folded []Item
		for _, it := range append(append([]Item{}, c.Items...), c.Folded...) {
			if !seen[it.Ref] {
				folded = append(folded, it)
			}
		}
		c.Items, c.Folded = items, folded
		if friday && len(c.Options) > 0 {
			c.Options[0] = fmt.Sprintf("Close %d", len(items))
		}
		return nil
	})
}

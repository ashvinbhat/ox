package cards

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ashvinbhat/ox/internal/filelock"
)

// keepFor is how long an answered or withdrawn card stays in the store.
const keepFor = 30 * 24 * time.Hour

// SnoozeFor is how long Snooze, Not now and Not yet hide a card.
const SnoozeFor = 24 * time.Hour

// Dir is where cards live under OX_HOME.
func Dir(oxHome string) string { return filepath.Join(oxHome, "cards") }

func path(oxHome string) string     { return filepath.Join(Dir(oxHome), "cards.json") }
func lockPath(oxHome string) string { return filepath.Join(Dir(oxHome), "lock") }

type file struct {
	Next  int    `json:"next"`
	Cards []Card `json:"cards"`
}

// Errors an answer can meet. Taken carries the card as it stands.
var (
	ErrNotFound    = errors.New("there's no such card")
	ErrMerge       = errors.New("ox never merges: a Merge card's Go opens the PR on GitHub, where you merge")
	ErrTextChanged = errors.New("the text changed since you read it: read it again, then answer")
	ErrBehind      = errors.New("this card waits behind another on the same goal: answer that one first")
)

// Taken is the answer to a card that isn't open any more: the first answer
// won, or it was withdrawn.
type Taken struct{ Card Card }

func (e *Taken) Error() string {
	if e.Card.State == Withdrawn {
		return "this card was withdrawn: " + e.Card.Why
	}
	return fmt.Sprintf("already answered %s: %s", e.Card.WhereWords(), e.Card.Answer)
}

// Load reads every card. Writes replace the file whole, so a read never
// sees half of one.
func Load(oxHome string) ([]Card, error) {
	f, err := read(oxHome)
	return f.Cards, err
}

// Get reads one card.
func Get(oxHome, id string) (Card, error) {
	all, err := Load(oxHome)
	if err != nil {
		return Card{}, err
	}
	for _, c := range all {
		if c.ID == id {
			return c, nil
		}
	}
	return Card{}, ErrNotFound
}

func read(oxHome string) (file, error) {
	var f file
	b, err := os.ReadFile(path(oxHome))
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return f, fmt.Errorf("read %s: %w", path(oxHome), err)
	}
	// A card raised before check took the kind off keeps it in its
	// question: every reader gets it off here, never "Call: Call: …".
	for i := range f.Cards {
		f.Cards[i].Question = Unkind(f.Cards[i].Kind, f.Cards[i].Question)
	}
	return f, nil
}

// change reads the cards, applies fn and writes them back, holding the
// store's lock throughout, so two answers can't both win.
func change(oxHome string, now time.Time, fn func(f *file) error) error {
	return filelock.With(lockPath(oxHome), func() error {
		f, err := read(oxHome)
		if err != nil {
			return err
		}
		if err := fn(&f); err != nil {
			return err
		}
		kept := f.Cards[:0]
		for _, c := range f.Cards {
			if c.State != Open && now.Sub(c.Updated) > keepFor {
				continue
			}
			kept = append(kept, c)
		}
		f.Cards = kept
		b, err := json.MarshalIndent(f, "", "  ")
		if err != nil {
			return err
		}
		tmp := path(oxHome) + ".tmp"
		if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
			return err
		}
		return os.Rename(tmp, path(oxHome))
	})
}

func (f *file) add(c Card, now time.Time) Card {
	f.Next++
	c.ID = "c" + strconv.Itoa(f.Next)
	c.State, c.Created, c.Updated = Open, now.UTC(), now.UTC()
	// Drover's pick is noted before he answers: the first button.
	c.Noted = ""
	if len(c.Options) > 0 && c.Kind != Merge {
		c.Noted = c.Options[0]
	}
	f.Cards = append(f.Cards, c)
	return c
}

func (f *file) find(id string) (*Card, error) {
	for i := range f.Cards {
		if f.Cards[i].ID == id {
			return &f.Cards[i], nil
		}
	}
	return nil, ErrNotFound
}

// Add raises a card: open, or waiting behind the open card on its goal.
func Add(oxHome string, c Card, now time.Time) (Card, error) {
	if err := c.check(); err != nil {
		return Card{}, err
	}
	var out Card
	err := change(oxHome, now, func(f *file) error {
		out = f.add(c, now)
		return nil
	})
	return out, err
}

// Answer records his answer, once: the card must still be open and first
// on its goal, and a Send's answer must carry the hash of the text he saw.
// A Merge card is never answered: ox never merges.
func Answer(oxHome, id, answer, hash, where string, now time.Time) (Card, error) {
	var out Card
	err := change(oxHome, now, func(f *file) error {
		c, err := f.find(id)
		if err != nil {
			return err
		}
		if c.Kind == Merge {
			return ErrMerge
		}
		if Auto(where) {
			return errors.New("ox answers on its own only with GoWithPick")
		}
		if c.State != Open {
			return &Taken{Card: *c}
		}
		if Behind(f.Cards, *c) != "" {
			return ErrBehind
		}
		if c.Kind == Send && hash != c.Hash {
			return ErrTextChanged
		}
		answer, err = pickAnswer(*c, answer)
		if err != nil {
			return err
		}
		c.State, c.Answer, c.AnsweredIn, c.AnsweredAt, c.Updated = Answered, answer, where, now.UTC(), now.UTC()
		c.GoHash, c.TakenBack = "", ""
		if c.Kind == Send {
			c.GoHash = c.Hash
		}
		out = *c
		return nil
	})
	return out, err
}

// pickAnswer is the answer as the card keeps it: one of its buttons, or his
// own words on a card that takes them.
func pickAnswer(c Card, answer string) (string, error) {
	answer = strings.TrimSpace(answer)
	if c.Free() {
		if answer == "" {
			return "", errors.New("write your answer first")
		}
		if runes(answer) > answerMax {
			return "", fmt.Errorf("keep the answer under %d characters", answerMax)
		}
		return answer, nil
	}
	for _, o := range c.Options {
		if strings.EqualFold(o, answer) {
			return o, nil
		}
	}
	return "", fmt.Errorf("answer with one of: %s", strings.Join(c.Options, ", "))
}

// Edit changes a Send's text. Go covers only the text he saw: an edit
// after his answer takes the answer back, and the card asks again.
func Edit(oxHome, id, text string, now time.Time) (Card, error) {
	var out Card
	err := change(oxHome, now, func(f *file) error {
		c, err := f.find(id)
		if err != nil {
			return err
		}
		if c.Kind != Send {
			return errors.New("only a Send card has text to edit")
		}
		if c.Fixed {
			return errors.New("this text is part of the exact call the card makes, so it can't change here: ask Drover for it again with the new text")
		}
		if c.State == Withdrawn {
			return &Taken{Card: *c}
		}
		if strings.TrimSpace(text) == "" {
			return errors.New("the text is empty")
		}
		if runes(text) > textMax {
			return fmt.Errorf("keep the text under %d characters", textMax)
		}
		h := HashOf(text)
		if h == c.Hash {
			out = *c
			return nil
		}
		if c.State == Answered {
			c.TakenBack = fmt.Sprintf("Your answer %q was taken back: the text changed after it.", c.Answer)
			c.State, c.Answer, c.AnsweredIn, c.AnsweredAt, c.GoHash, c.Delivered = Open, "", "", time.Time{}, "", time.Time{}
		}
		c.Text, c.Hash, c.Updated = text, h, now.UTC()
		out = *c
		return nil
	})
	return out, err
}

// Snooze hides an open card until a time; a zero time brings it back.
func Snooze(oxHome, id string, until, now time.Time) (Card, error) {
	return update(oxHome, id, now, func(c *Card) error {
		if c.State != Open {
			return &Taken{Card: *c}
		}
		c.Snoozed = until.UTC()
		if until.After(now) {
			c.GoesAt = time.Time{} // its 15 minutes start again when it's back
		}
		return nil
	})
}

// Unneeded records "Didn't need to ask me" on a card, or takes it back. The
// card stays: he still answers it.
func Unneeded(oxHome, id string, on bool, now time.Time) (Card, error) {
	return update(oxHome, id, now, func(c *Card) error {
		c.Unneeded = time.Time{}
		if on {
			c.Unneeded = now.UTC()
		}
		return nil
	})
}

// Withdraw takes an open card off the list, saying why.
func Withdraw(oxHome, id, why string, now time.Time) (Card, error) {
	return update(oxHome, id, now, func(c *Card) error {
		if c.State != Open {
			return &Taken{Card: *c}
		}
		c.State, c.Why = Withdrawn, oneLine(why)
		return nil
	})
}

// Retire withdraws an open card ox made whose source no longer asks for
// it, as Sync does for an ask gone from the queue: it never reads as his
// putting it away, so the source's next ask isn't held back.
func Retire(oxHome, id, why string, now time.Time) (Card, error) {
	return update(oxHome, id, now, func(c *Card) error {
		if c.State != Open {
			return &Taken{Card: *c}
		}
		c.State, c.Why, c.Auto = Withdrawn, oneLine(why), true
		return nil
	})
}

// Restore puts back a card withdrawn with exactly why: an Undo of the
// withdraw, and nothing else. A card withdrawn for another reason, or one
// he answered, stays as it is.
func Restore(oxHome, id, why string, now time.Time) (Card, error) {
	return update(oxHome, id, now, func(c *Card) error {
		if c.State != Withdrawn || c.Why != oneLine(why) {
			return &Taken{Card: *c}
		}
		c.State, c.Why, c.Auto = Open, "", false
		return nil
	})
}

// WithdrawGoal withdraws every open card on a goal key (goal:g3, task:12),
// saying why, and returns the ids it withdrew.
func WithdrawGoal(oxHome, goal, why string, now time.Time) ([]string, error) {
	var ids []string
	if goal == "" {
		return nil, nil
	}
	all, err := Load(oxHome)
	if err != nil {
		return nil, err
	}
	found := false
	for _, c := range all {
		if c.State == Open && c.Goal == goal {
			found = true
		}
	}
	if !found {
		return nil, nil
	}
	err = change(oxHome, now, func(f *file) error {
		ids = nil
		for i := range f.Cards {
			c := &f.Cards[i]
			if c.State == Open && c.Goal == goal {
				c.State, c.Why, c.Updated = Withdrawn, oneLine(why), now.UTC()
				ids = append(ids, c.ID)
			}
		}
		return nil
	})
	return ids, err
}

// Retrack moves every open card on a goal key to another track, and
// returns the ids it moved. A moved card waits for his answer whatever
// the new track's level: Drover moved it, not him, so a move never lets
// ox answer what he would have been asked.
func Retrack(oxHome, goal, track string, now time.Time) ([]string, error) {
	var ids []string
	if goal == "" {
		return nil, nil
	}
	err := change(oxHome, now, func(f *file) error {
		ids = nil
		for i := range f.Cards {
			c := &f.Cards[i]
			if c.State == Open && c.Goal == goal && c.Track != track {
				c.Track, c.Updated, c.GoesAt = track, now.UTC(), time.Time{}
				if c.Stopped.IsZero() {
					c.Stopped = now.UTC() // moved: it waits for him
				}
				ids = append(ids, c.ID)
			}
		}
		return nil
	})
	return ids, err
}

// Delivered marks an answer as passed on to whoever asked.
func Delivered(oxHome, id string, now time.Time) error {
	_, err := update(oxHome, id, now, func(c *Card) error {
		c.Delivered = now.UTC()
		return nil
	})
	return err
}

func update(oxHome, id string, now time.Time, fn func(c *Card) error) (Card, error) {
	var out Card
	err := change(oxHome, now, func(f *file) error {
		c, err := f.find(id)
		if err != nil {
			return err
		}
		if err := fn(c); err != nil {
			return err
		}
		c.Updated = now.UTC()
		out = *c
		return nil
	})
	return out, err
}

// Behind is the id of the open card c waits behind on its goal, or "": the
// first one raised on a goal goes first.
func Behind(all []Card, c Card) string {
	if c.Goal == "" || c.State != Open {
		return ""
	}
	for _, o := range all {
		if o.ID == c.ID || o.State != Open || o.Goal != c.Goal {
			continue
		}
		if before(o, c) {
			return o.ID
		}
	}
	return ""
}

// WaitingBehind counts the open cards waiting behind c on its goal.
func WaitingBehind(all []Card, c Card) int {
	n := 0
	for _, o := range all {
		if o.ID != c.ID && o.State == Open && o.Goal != "" && o.Goal == c.Goal && before(c, o) {
			n++
		}
	}
	return n
}

func before(a, b Card) bool {
	if !a.Created.Equal(b.Created) {
		return a.Created.Before(b.Created)
	}
	return seq(a.ID) < seq(b.ID)
}

func seq(id string) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(id, "c"))
	return n
}

// rank orders what needs him: what a thread, Drover or he asked first,
// then a teammate's review, his PRs to merge, then housekeeping.
func rank(c Card) int {
	switch {
	case strings.HasPrefix(c.Source, SourceAsk+"review:"):
		return 1
	case strings.HasPrefix(c.Source, SourceAsk+"merge:"):
		return 2
	case c.Source == SourceAsk+"memory":
		return 3
	case c.Source == SourceAsk+"recap":
		return 4
	}
	return 0
}

// Active is what waits on him now, in order: open cards first on their
// goal and not snoozed, by rank, then oldest first.
func Active(all []Card, now time.Time) []Card {
	var out []Card
	for _, c := range all {
		if c.State != Open || c.Snoozed.After(now) || Behind(all, c) != "" {
			continue
		}
		out = append(out, c)
	}
	Sort(out)
	return out
}

// Snoozed is the open cards snoozed now.
func Snoozed(all []Card, now time.Time) []Card {
	var out []Card
	for _, c := range all {
		if c.State == Open && c.Snoozed.After(now) {
			out = append(out, c)
		}
	}
	Sort(out)
	return out
}

// Sort puts cards in the order they wait on him: one a reminder raised
// first, the latest reminder on top.
func Sort(cs []Card) {
	sort.SliceStable(cs, func(i, j int) bool {
		if a, b := cs[i].Reminded, cs[j].Reminded; !a.Equal(b) {
			return a.After(b)
		}
		if a, b := rank(cs[i]), rank(cs[j]); a != b {
			return a < b
		}
		return before(cs[i], cs[j])
	})
}

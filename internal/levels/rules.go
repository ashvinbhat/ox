package levels

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
)

// Topics the engine gives its own cards.
const (
	TopicStartGoal  = "start-goal"
	TopicStartRun   = "start-run"
	TopicStartQuick = "start-quick"
)

// shapeRe masks what changes from one card of a kind to the next: refs
// (backend#7090, g3-2, ox-tracks), numbers and quoted words.
var (
	quotedRe = regexp.MustCompile(`["“”'‘’][^"“”'‘’]{1,80}["“”'‘’]`)
	tokenRe  = regexp.MustCompile(`[A-Za-z0-9_.:/@-]*[0-9#_/.@-][A-Za-z0-9_.:/@#-]*`)
)

// TopicOf is the kind of question a card asks: the topic its raiser gave,
// else its kind and its question's shape, with what changes between cards
// of that kind masked.
func TopicOf(c cards.Card) string {
	if c.Topic != "" {
		return c.Topic
	}
	q := strings.ToLower(strings.Join(strings.Fields(c.Question), " "))
	q = quotedRe.ReplaceAllString(q, "…")
	q = tokenRe.ReplaceAllStringFunc(q, func(t string) string {
		if strings.Trim(t, ".:-/") == "" {
			return t
		}
		return "…"
	})
	return string(c.Kind) + ": " + q
}

// nowWords say what ox does from now on for a rule.
func nowWords(c cards.Card, trackName string) string {
	switch TopicOf(c) {
	case TopicStartRun:
		return "a run on " + trackName + " starts without a card, and shows in the evening note"
	case TopicStartGoal:
		return "a goal on " + trackName + " starts without a card, and shows in the evening note"
	case TopicStartQuick:
		return "a quick on " + trackName + " starts without a card, and shows in the evening note"
	}
	return fmt.Sprintf("ox goes with Drover's pick (%q) on this kind of card, and tells you in the evening note", c.Options[0])
}

// AddRule records his "Didn't need to ask me" on a card: that kind stops
// on its track. The card itself still waits for his answer. A card that
// always asks makes no rule: it says why instead.
func AddRule(oxHome string, c cards.Card, track, trackName string, now time.Time) (Rule, error) {
	if why := cards.AlwaysAsks(c); why != "" {
		return Rule{}, fmt.Errorf("this kind always asks: %s", why)
	}
	if track == "" {
		return Rule{}, fmt.Errorf("this card has no track, so there's no track to stop it on")
	}
	var out Rule
	err := Change(oxHome, now, func(s *State) error {
		topic := TopicOf(c)
		for _, r := range s.Rules {
			if r.Track == track && r.Topic == topic {
				out = r
				return ErrUnchanged
			}
		}
		s.NextRule++
		out = Rule{ID: "r" + strconv.Itoa(s.NextRule), Track: track, Topic: topic, Kind: c.Kind, Question: c.Question, Card: c.ID,
			Now: nowWords(c, trackName), Made: now.UTC()}
		s.Rules = append(s.Rules, out)
		return nil
	})
	return out, err
}

// UndoRule takes a rule back: that kind asks again. It returns the rule.
func UndoRule(oxHome, id string, now time.Time) (Rule, error) {
	var out Rule
	err := Change(oxHome, now, func(s *State) error {
		for i, r := range s.Rules {
			if r.ID == id {
				out = r
				s.Rules = append(s.Rules[:i], s.Rules[i+1:]...)
				return nil
			}
		}
		return fmt.Errorf("there's no such rule")
	})
	return out, err
}

// UndoRuleFor takes back the rule a card made, if any.
func UndoRuleFor(oxHome, card string, now time.Time) error {
	s, err := Load(oxHome)
	if err != nil {
		return err
	}
	for _, r := range s.Rules {
		if r.Card == card {
			_, err := UndoRule(oxHome, r.ID, now)
			return err
		}
	}
	return nil
}

// Match is the rule that stops a card, or nil: one on its track for its
// kind, never on the card he said it on, never on one that always asks.
func Match(rules []Rule, c cards.Card, track string) *Rule {
	if track == "" || cards.AlwaysAsks(c) != "" {
		return nil
	}
	topic := TopicOf(c)
	for i := range rules {
		if rules[i].Track == track && rules[i].Topic == topic && rules[i].Card != c.ID {
			return &rules[i]
		}
	}
	return nil
}

// Skipped counts one more card a rule answered.
func Skipped(oxHome, id string, now time.Time) error {
	return Change(oxHome, now, func(s *State) error {
		for i := range s.Rules {
			if s.Rules[i].ID == id {
				s.Rules[i].Skipped++
				s.Rules[i].Last = now.UTC()
				return nil
			}
		}
		return ErrUnchanged
	})
}

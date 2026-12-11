// Package cards is the one record for each thing that needs Ashvin: a
// card. A card says what's asked, Drover's pick, what Go does, how to undo
// it, and for a Send the exact text that goes out. The same card shows on
// Today, in the Drover chat and in `ox asks`; the first answer wins
// wherever it's given.
//
// Three rules hold in the store, not in the pages:
//   - one open card per goal: a second question on the same goal waits
//     behind the first;
//   - first answer wins: answering is a compare-and-set on the card's state;
//   - Go covers the exact text: a Send is answered on the hash of the text
//     he saw, and an edit after his answer takes the answer back.
//
// Merge cards are never answered here: their Go opens the PR on GitHub,
// where he merges. ox never merges.
package cards

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// Kind is what a card asks for. Every card is one of seven.
type Kind string

const (
	Start  Kind = "Start"  // start a piece of work
	Call   Kind = "Call"   // a choice that changes direction
	Send   Kind = "Send"   // something that goes out as him
	Fact   Kind = "Fact"   // something only he knows
	Merge  Kind = "Merge"  // a PR ready to merge, on GitHub
	Delete Kind = "Delete" // a delete, or a step with no undo
	Do     Kind = "Do"     // a step only he can do with his own hands
)

// Kinds is every kind, in the order the stop list gives them.
var Kinds = []Kind{Send, Delete, Merge, Call, Fact, Do, Start}

// kindNames lists the kinds for an error.
const kindNames = "Start, Call, Send, Fact, Merge, Delete, Do"

// What a Do card's buttons say: he did it, or it isn't needed after all.
const (
	DoDone      = "Done"
	DoNotNeeded = "Not needed"
)

// ParseKind reads a kind in any case.
func ParseKind(s string) (Kind, bool) {
	for _, k := range Kinds {
		if strings.EqualFold(strings.TrimSpace(s), string(k)) {
			return k, true
		}
	}
	return "", false
}

// State is where a card stands.
type State string

const (
	Open      State = "open"
	Answered  State = "answered"
	Withdrawn State = "withdrawn"
)

// Where an answer was given. The last three are ox answering on its own,
// as a track's level or one of his rules allows: never a stop.
const (
	InToday  = "today"
	InDrover = "drover"
	InCLI    = "cli"
	InAhead  = "ahead" // the card's 15 minutes ran out and nobody stopped it
	InAfter  = "after" // the track tells him after
	InRule   = "rule"  // he said ox didn't need to ask this kind
)

// Sources of a card. A card from the asks queue carries the ask's id after
// SourceAsk; one a thread or Drover raised carries its id.
const (
	SourceAsk    = "ask:"
	SourceThread = "thread:"
	SourceDrover = "drover:"
	SourceCLI    = "cli"
	// SourceEngine marks a card the engine raised, for a goal (engine:g3),
	// a run (engine:g3-2) or a thread that waits without one
	// (engine:local_…). The engine acts on his answer.
	SourceEngine = "engine:"
	// SourceDay marks the day's own cards the engine raises: the morning
	// top 3 (day:morning-2026-12-07), Friday's parked goals
	// (day:friday-2026-w49) and a trust suggestion (day:trust-ox).
	SourceDay = "day:"
)

// Card is one thing that needs him.
type Card struct {
	ID       string   `json:"id"`
	Kind     Kind     `json:"kind"`
	Track    string   `json:"track,omitempty"` // a track's label
	Goal     string   `json:"goal,omitempty"`  // goal:g<n>, task:<n>, pr:<repo>#<n> or thread:<local id>
	Question string   `json:"question"`
	Pick     string   `json:"pick,omitempty"` // Drover's pick, and why
	Go       string   `json:"go,omitempty"`   // what Go does
	Undo     string   `json:"undo,omitempty"`
	Text     string   `json:"text,omitempty"` // a Send's exact text
	Hash     string   `json:"hash,omitempty"` // sha256 of Text
	Options  []string `json:"options,omitempty"`
	Source   string   `json:"source"`
	Thread   string   `json:"thread,omitempty"` // the desktop thread his answer goes back to
	Link     string   `json:"link,omitempty"`   // its PR on GitHub
	Where    string   `json:"where,omitempty"`  // the thread or person it comes from
	// Rev is a sourced card's question as the source last said it, so a
	// question asked again in other words is a new card.
	Rev string `json:"rev,omitempty"`
	// Note is what the source adds: "backend#35 merged since; still
	// needed?".
	Note string `json:"note,omitempty"`
	// Label is the chip's words when they aren't the kind's: "Needs your
	// OK" on a change Drover asks for, "Plan" on its plan.
	Label string `json:"label,omitempty"`
	// Full is the question in full when the card shows a shorter
	// headline: a long question or a raw error, folded under it.
	Full string `json:"full,omitempty"`
	// App is the Mac app a Do card's step is done in, when no page is:
	// its button opens the app.
	App string `json:"app,omitempty"`
	// Detail is what ox folds under Details: the exact change a Go makes,
	// written from what the tool will do, or the command behind a failure
	// and what it said. Never written by whoever raised the card.
	Detail string `json:"detail,omitempty"`
	// Steps are a plan's steps, each with what it needs from him.
	Steps []Step `json:"steps,omitempty"`
	// Fixed marks a Send whose text is part of the exact call it makes:
	// it can't be edited on the card, only asked for again.
	Fixed bool `json:"fixed,omitempty"`
	// Topic is the kind of question this is, for "Didn't need to ask me":
	// set by whoever raises it (the engine's start-run), else read from the
	// question's shape (TopicOf).
	Topic string `json:"topic,omitempty"`
	// Always says this card asks at every level, as its raiser said:
	// prod, money.
	Always string `json:"always,omitempty"`
	// Noted is Drover's pick as one of the buttons, noted when the card is
	// raised, before he answers: what earned trust compares his answer to.
	Noted string `json:"noted,omitempty"`
	// Items are what a day card lists (the top 3, the parked goals); Folded
	// the rest, under FoldLine.
	Items    []Item `json:"items,omitempty"`
	Folded   []Item `json:"folded,omitempty"`
	FoldLine string `json:"foldLine,omitempty"`

	State      State     `json:"state"`
	Answer     string    `json:"answer,omitempty"`
	AnsweredIn string    `json:"answeredIn,omitempty"`
	AnsweredAt time.Time `json:"answeredAt,omitzero"`
	// GoHash is the hash of the text his answer to a Send covered.
	GoHash string `json:"goHash,omitempty"`
	// TakenBack says which answer an edit took back.
	TakenBack string `json:"takenBack,omitempty"`
	Why       string `json:"why,omitempty"` // why it was withdrawn
	// Auto marks a card ox withdrew because its source went away, so it
	// comes back as the same card if the source does.
	Auto     bool      `json:"auto,omitempty"`
	Unneeded time.Time `json:"unneeded,omitzero"`
	Snoozed  time.Time `json:"snoozed,omitzero"` // hidden until
	// GoesAt is when a card on a "Goes ahead" track goes with its pick;
	// Stopped is when he stopped that.
	GoesAt  time.Time `json:"goesAt,omitzero"`
	Stopped time.Time `json:"stopped,omitzero"`
	// Rule is his "Didn't need to ask me" rule that answered it.
	Rule string `json:"rule,omitempty"`
	// Undone is when he undid ox's own answer, and OxAt when ox gave it,
	// so the evening note keeps the line where it was, marked undone.
	Undone time.Time `json:"undone,omitzero"`
	OxAt   time.Time `json:"oxAt,omitzero"`
	// Pinged is the card's last ping, Reminded its last reminder, which
	// raises it on Today.
	Pinged   time.Time `json:"pinged,omitzero"`
	Reminded time.Time `json:"reminded,omitzero"`
	// Kept is when he undid ox closing the card: ox doesn't close it again.
	Kept      time.Time `json:"kept,omitzero"`
	Delivered time.Time `json:"delivered,omitzero"`
	Created   time.Time `json:"created"`
	Updated   time.Time `json:"updated"`
}

// Item is one line a day card lists: a goal, why, and its track.
type Item struct {
	Ref   string `json:"ref"` // goal:g3
	Title string `json:"title"`
	Line  string `json:"line,omitempty"`
	Track string `json:"track,omitempty"`
}

// Step is one step of a plan: what it does, and its tag (just reads, asks
// you once, crew · a PR).
type Step struct {
	Text string `json:"text"`
	Tag  string `json:"tag"`
}

// HashOf is the hash a Send's answer must carry: the text he saw.
func HashOf(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// Short is the first 12 characters of a hash, as a page shows it.
func Short(hash string) string {
	if len(hash) > 12 {
		return hash[:12]
	}
	return hash
}

// Defaults are the buttons a kind has when whoever raised it named none.
// Call and Fact take an answer in words; Merge has none: its Go is a link.
func Defaults(k Kind) []string {
	switch k {
	case Start:
		return []string{"Start"}
	case Send:
		return []string{"Send"}
	case Delete:
		return []string{"Delete"}
	case Do:
		return []string{DoDone, DoNotNeeded}
	}
	return nil
}

// Free says whether he can answer in his own words: a Call or Fact with no
// buttons.
func (c Card) Free() bool { return (c.Kind == Call || c.Kind == Fact) && len(c.Options) == 0 }

// WentGo says whether his answer was the card's first button: Go.
func (c Card) WentGo() bool {
	return c.State == Answered && len(c.Options) > 0 && c.Answer == c.Options[0]
}

// Raised says whether a thread, Drover or he raised the card, not the asks
// queue.
func (c Card) Raised() bool { return !strings.HasPrefix(c.Source, SourceAsk) }

// Limits keep a card to what a page can show.
const (
	questionMax = 500
	fieldMax    = 600
	textMax     = 10000
	optionMax   = 60
	optionsMax  = 6
	answerMax   = 2000
	trackMax    = 40
	labelMax    = 30
	detailMax   = 40000
	stepsMax    = 12
	itemsMax    = 30
)

var (
	idPattern     = regexp.MustCompile(`^c[0-9]{1,9}$`)
	goalPattern   = regexp.MustCompile(`^(goal:g[0-9]{1,9}|task:[0-9]{1,9}|pr:[A-Za-z0-9_.-]{1,100}#[0-9]{1,9}|thread:local_[A-Za-z0-9-]{1,64})$`)
	enginePattern = regexp.MustCompile(`^(g[0-9]{1,9}(-[0-9]{1,6})?|local_[A-Za-z0-9-]{1,64})$`)
	dayPattern    = regexp.MustCompile(`^(morning|friday|trust)-[a-z0-9-]{1,40}$`)
	topicPattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	appPattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,59}$`)
	threadPattern = regexp.MustCompile(`^local_[A-Za-z0-9-]{1,64}$`)
	chatPattern   = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)
)

// ValidApp says whether name is a Mac app's name a Do card may open.
func ValidApp(name string) bool { return appPattern.MatchString(name) }

// ValidID says whether id has the shape of a card's id.
func ValidID(id string) bool { return idPattern.MatchString(id) }

// check tidies a card someone raised and says what's wrong with it.
func (c *Card) check() error {
	c.Question = oneLine(c.Question)
	c.Pick, c.Go, c.Undo, c.Where = oneLine(c.Pick), oneLine(c.Go), oneLine(c.Undo), oneLine(c.Where)
	c.Track, c.Goal, c.Thread, c.Link = strings.TrimSpace(c.Track), strings.TrimSpace(c.Goal), strings.TrimSpace(c.Thread), strings.TrimSpace(c.Link)
	if _, ok := ParseKind(string(c.Kind)); !ok {
		return fmt.Errorf("kind %q isn't one of %s", c.Kind, kindNames)
	}
	c.Kind, _ = ParseKind(string(c.Kind))
	c.Question = Unkind(c.Kind, c.Question)
	if c.Question == "" {
		return fmt.Errorf("a card needs its question")
	}
	c.fold()
	if runes(c.Question) > questionMax {
		return fmt.Errorf("keep the question under %d characters", questionMax)
	}
	if runes(c.Full) > detailMax {
		return fmt.Errorf("keep the full question under %d characters", detailMax)
	}
	c.App = oneLine(c.App)
	if c.App != "" && (c.Kind != Do || !appPattern.MatchString(c.App)) {
		return fmt.Errorf("only a Do card names an app, by its name: Terminal, Docker Desktop")
	}
	for _, f := range []string{c.Pick, c.Go, c.Undo, c.Where} {
		if runes(f) > fieldMax {
			return fmt.Errorf("keep each of pick, go, undo and where under %d characters", fieldMax)
		}
	}
	if c.Kind == Send {
		if strings.TrimSpace(c.Text) == "" {
			return fmt.Errorf("a Send card needs the exact text it sends")
		}
	} else if c.Text != "" {
		return fmt.Errorf("only a Send card carries text to send")
	}
	if runes(c.Text) > textMax {
		return fmt.Errorf("keep the text under %d characters", textMax)
	}
	c.Hash = ""
	if c.Text != "" {
		c.Hash = HashOf(c.Text)
	}
	c.Label = oneLine(c.Label)
	if runes(c.Label) > labelMax {
		return fmt.Errorf("keep the label under %d characters", labelMax)
	}
	if runes(c.Detail) > detailMax {
		return fmt.Errorf("keep the details under %d characters", detailMax)
	}
	if len(c.Steps) > stepsMax {
		return fmt.Errorf("give at most %d steps", stepsMax)
	}
	for i := range c.Steps {
		c.Steps[i].Text, c.Steps[i].Tag = oneLine(c.Steps[i].Text), oneLine(c.Steps[i].Tag)
		if c.Steps[i].Text == "" || runes(c.Steps[i].Text) > fieldMax || runes(c.Steps[i].Tag) > labelMax {
			return fmt.Errorf("step %d needs a line under %d characters and a short tag", i+1, fieldMax)
		}
	}
	if len(c.Items)+len(c.Folded) > itemsMax {
		return fmt.Errorf("list at most %d items", itemsMax)
	}
	for _, list := range [][]Item{c.Items, c.Folded} {
		for i := range list {
			it := &list[i]
			it.Ref, it.Title, it.Line, it.Track = oneLine(it.Ref), oneLine(it.Title), oneLine(it.Line), oneLine(it.Track)
			if !goalPattern.MatchString(it.Ref) || it.Title == "" || runes(it.Title) > fieldMax || runes(it.Line) > fieldMax || runes(it.Track) > trackMax {
				return fmt.Errorf("an item needs a goal key, a title and a short line")
			}
		}
	}
	c.FoldLine = oneLine(c.FoldLine)
	if runes(c.FoldLine) > fieldMax {
		return fmt.Errorf("keep the fold's line under %d characters", fieldMax)
	}
	c.Topic, c.Always = strings.ToLower(strings.TrimSpace(c.Topic)), strings.ToLower(strings.TrimSpace(c.Always))
	if c.Topic != "" && !topicPattern.MatchString(c.Topic) {
		return fmt.Errorf("topic %q is a short word or two with dashes: start-run", c.Topic)
	}
	if c.Always != "" && !slicesContains(AlwaysWhy, c.Always) {
		return fmt.Errorf("always is one of %s", strings.Join(AlwaysWhy, ", "))
	}
	if runes(c.Track) > trackMax {
		return fmt.Errorf("track %q is too long", c.Track)
	}
	if c.Thread != "" && !threadPattern.MatchString(c.Thread) {
		return fmt.Errorf("thread %q isn't a desktop thread's id (local_…)", c.Thread)
	}
	if c.Goal == "" && c.Thread != "" {
		c.Goal = "thread:" + c.Thread
	}
	if c.Goal != "" && !goalPattern.MatchString(c.Goal) {
		return fmt.Errorf("goal %q isn't goal:g<n>, task:<n>, pr:<repo>#<n> or thread:<local id>", c.Goal)
	}
	if c.Link != "" && !strings.HasPrefix(c.Link, "https://") {
		return fmt.Errorf("link %q isn't an https page", c.Link)
	}
	if c.Kind == Merge && c.Link == "" {
		return fmt.Errorf("a Merge card needs its PR's link: Go opens it on GitHub")
	}
	var opts []string
	for _, o := range c.Options {
		o = oneLine(o)
		if o == "" {
			continue
		}
		if runes(o) > optionMax {
			return fmt.Errorf("keep each option under %d characters", optionMax)
		}
		opts = append(opts, o)
	}
	if len(opts) > optionsMax {
		return fmt.Errorf("give at most %d options", optionsMax)
	}
	if c.Kind == Merge && len(opts) > 0 {
		return fmt.Errorf("a Merge card has no options: Go opens the PR on GitHub, Not yet snoozes it")
	}
	if len(opts) == 0 {
		opts = Defaults(c.Kind)
	}
	c.Options = opts
	switch {
	case c.Source == "":
		c.Source = SourceCLI
		if c.Thread != "" {
			c.Source = SourceThread + c.Thread
		}
	case c.Source == SourceCLI:
	case strings.HasPrefix(c.Source, SourceThread) && threadPattern.MatchString(strings.TrimPrefix(c.Source, SourceThread)):
	case strings.HasPrefix(c.Source, SourceDrover) && chatPattern.MatchString(strings.TrimPrefix(c.Source, SourceDrover)):
	case strings.HasPrefix(c.Source, SourceEngine) && enginePattern.MatchString(strings.TrimPrefix(c.Source, SourceEngine)):
	case strings.HasPrefix(c.Source, SourceDay) && dayPattern.MatchString(strings.TrimPrefix(c.Source, SourceDay)):
	default:
		return fmt.Errorf("source %q isn't cli, thread:<id>, drover:<chat> or engine:<goal or run>", c.Source)
	}
	return nil
}

// fold keeps the question to a headline of QuestionWords words, the whole
// question folded under it in Full.
func (c *Card) fold() {
	if head, full := Headline(c.Question); full != "" {
		c.Question = head
		c.Full = strings.TrimSpace(full + "\n\n" + c.Full)
	}
}

// Reply is what goes back to whoever asked once he has answered: his
// answer in his words, the exact text for a Send he said go to, and which
// card it answers.
func (c Card) Reply() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s", c.Kind, c.Answer)
	if c.Kind == Send && c.WentGo() && c.Text != "" {
		fmt.Fprintf(&b, "\n\nPost exactly this text, once, and nothing else:\n\n%s\n\n(text sha256 %s)", c.Text, Short(c.GoHash))
	}
	if c.WentGo() && c.Go != "" {
		fmt.Fprintf(&b, "\n\nGo does: %s", c.Go)
	}
	if c.Link != "" {
		fmt.Fprintf(&b, "\n%s", c.Link)
	}
	if c.ByOx() {
		fmt.Fprintf(&b, "\n\n(ox answered card %s with Drover's pick, %s: %q. Ashvin can undo it tonight.)", c.ID, strings.TrimPrefix(whereWords(c.AnsweredIn), "by ox, "), c.Question)
		return b.String()
	}
	fmt.Fprintf(&b, "\n\n(Ashvin answered card %s %s: %q.)", c.ID, whereWords(c.AnsweredIn), c.Question)
	return b.String()
}

func whereWords(in string) string {
	switch in {
	case InToday:
		return "on Today"
	case InDrover:
		return "in the Drover chat"
	case InCLI:
		return "from the command line"
	case InAhead:
		return "by ox, after 15 minutes nobody stopped it"
	case InAfter:
		return "by ox, on a track that tells you after"
	case InRule:
		return "by ox, as you said it didn't need to ask"
	}
	return "in ox"
}

// WhereWords is where an answer was given, in words.
func (c Card) WhereWords() string { return whereWords(c.AnsweredIn) }

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func runes(s string) int { return utf8.RuneCountInString(s) }

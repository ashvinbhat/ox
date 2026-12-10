package cards

import (
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ashvinbhat/ox/internal/asks"
	"github.com/ashvinbhat/ox/internal/stops"
)

// What Go and undo mean on the cards ox makes from the asks queue.
const (
	threadGo     = "Sends your answer to the thread, which carries on from there."
	threadUndo   = "Reply in the thread before it acts."
	doGo         = "Tells the thread it's done, or not needed, and it carries on."
	doUndo       = "Reply in the thread if it didn't work."
	mergeGo      = "Opens the PR on GitHub, where you merge. ox never merges."
	mergeUndo    = "Nothing to undo until you merge."
	reviewGo     = "Drover runs /review-pr on it in the Drover chat. Nothing reaches GitHub until you approve the exact text."
	reviewUndo   = "Stop the chat. Nothing is posted without you."
	memoryGo     = "Drover runs /memory-check in the Drover chat, five at a time. Only what you approve changes."
	memoryUndo   = "Each change is a memory file edit you can revert."
	recapGo      = "Drover runs /recap in the Drover chat: three ideas from the week to explain back."
	recapUndo    = "Nothing changes until you answer."
	mergePick    = "Merge: approved, CI green, no conflicts."
	stillNeeded  = "Still needed? It's been waiting over 3 days."
	settledNeeds = "; still needed?"
)

// FromAsk is the card an ask from the queue makes, or false for one that
// isn't his to answer (a fix a thread makes on its own) and for a thread's
// question the card gate stops (Gate): one with no stop kind, or one that
// points at a card already open.
func FromAsk(a asks.Ask, list []stops.Stop, all []Card) (Card, bool) {
	c := Card{Source: SourceAsk + a.ID, Track: a.Track, Where: a.Where, Created: a.Since.UTC()}
	switch a.Kind {
	case asks.KindQuestion:
		g := Gate(a.What, list, all)
		if !g.OK() {
			return Card{}, false
		}
		kind := g.Kind
		c.Kind, c.Question, c.Thread, c.Goal = kind, g.Question, a.Thread, "thread:"+a.Thread
		c.Go, c.Undo = threadGo, threadUndo
		switch kind {
		case Do:
			c.Go, c.Undo = doGo, doUndo
			c.Link = FirstLink(a.What)
		case Send:
			c.Question, c.Text = SplitQuote(c.Question)
		case Merge:
			c.Go, c.Undo = mergeGo, mergeUndo
			if refs := asks.NamedPRs(a.What); len(refs) > 0 && refs[0].Owner != "" {
				c.Link = "https://github.com/" + refs[0].Owner + "/" + refs[0].Repo + "/pull/" + itoa(refs[0].Number)
			}
		}
		switch {
		case a.Settled != "":
			c.Note = sentence(a.Settled) + settledNeeds
		case a.Stale:
			c.Note = stillNeeded
		}
	case asks.KindReview:
		ref := strings.TrimPrefix(a.ID, "review:")
		c.Kind, c.Question, c.Goal, c.Link = Start, a.What, "pr:"+ref, web(a.Link)
		c.Go, c.Undo = reviewGo, reviewUndo
	case asks.KindMerge:
		ref := strings.TrimPrefix(a.ID, "merge:")
		c.Kind, c.Question, c.Goal, c.Link = Merge, a.What, "pr:"+ref, web(a.Link)
		c.Pick, c.Go, c.Undo, c.Thread = mergePick, mergeGo, mergeUndo, a.Thread
	case asks.KindMemory:
		c.Kind, c.Question = Start, "Work through "+count(a.What)+" from the memory check"
		c.Go, c.Undo = memoryGo, memoryUndo
	case asks.KindRecap:
		c.Kind, c.Question = Start, "Do the weekly recap: "+count(a.What)
		c.Go, c.Undo = recapGo, recapUndo
	default:
		return Card{}, false
	}
	c.Options = Defaults(c.Kind)
	if c.Text != "" {
		c.Hash = HashOf(c.Text)
	}
	c.fold()
	return c, true
}

// pageLink is a web page named in words.
var pageLink = regexp.MustCompile(`https://[^\s)<>"'\]]+`)

// FirstLink is the first https page the words name, without the stop that
// ends a sentence, or "".
func FirstLink(s string) string {
	return strings.TrimRight(pageLink.FindString(s), ".,;:!?")
}

// Sources is what the asks queue says waits on him now, and how raised
// cards end.
type Sources struct {
	Cards []Card            // one per ask, from FromAsk
	Gone  map[string]string // an ask's source → why it no longer waits (resolved, dropped)
	// Snoozed is an ask's source → until when `ox asks snooze` hid it.
	Snoozed map[string]time.Time
	// Ended says why a raised card no longer needs him: its PR merged or
	// closed, its thread was archived. "" keeps it.
	Ended func(c Card) string
}

// Sync brings the store in line with the sources: a new ask is a new card,
// an ask that changed words changes its open card, and an open card whose
// ask is gone, or whose goal or thread ended, is withdrawn saying why. A
// card he answered stays answered. Nothing is written when nothing changed.
func Sync(oxHome string, src Sources, now time.Time) error {
	f, err := read(oxHome)
	if err != nil {
		return err
	}
	if !f.sync(src, now) {
		return nil
	}
	return change(oxHome, now, func(f *file) error {
		f.sync(src, now)
		return nil
	})
}

func (f *file) sync(src Sources, now time.Time) bool {
	changed := false
	open := map[string]*Card{}
	for i := range f.Cards {
		if c := &f.Cards[i]; c.State == Open && !c.Raised() {
			open[c.Source] = c
		}
	}
	seen := map[string]bool{}
	for _, s := range src.Cards {
		s.Rev = rev(s)
		if until, ok := src.Snoozed[s.Source]; ok && until.After(now) {
			s.Snoozed = until.UTC()
		}
		if raisedFor(f.Cards, s) {
			continue
		}
		seen[s.Source] = true
		if c, ok := open[s.Source]; ok {
			if refresh(c, s, now) {
				changed = true
			}
			continue
		}
		if answeredAlready(f.Cards, s) {
			continue
		}
		if c := lastWithdrawn(f.Cards, s); c != nil {
			c.State, c.Why, c.Auto, c.Updated = Open, "", false, now.UTC()
			refresh(c, s, now)
			changed = true
			continue
		}
		created := s.Created
		f.add(s, now)
		if !created.IsZero() {
			f.Cards[len(f.Cards)-1].Created = created
		}
		changed = true
	}
	for i := range f.Cards {
		c := &f.Cards[i]
		if c.State != Open || !c.Kept.IsZero() {
			continue // he kept it open when ox closed it: ox leaves it
		}
		why := ""
		switch {
		case !c.Raised():
			if seen[c.Source] {
				continue
			}
			why = src.Gone[c.Source]
			if why == "" {
				why = "it no longer waits on you"
			}
		case src.Ended != nil:
			why = src.Ended(*c)
		}
		if why == "" {
			continue
		}
		c.State, c.Why, c.Auto, c.Updated = Withdrawn, why, true, now.UTC()
		changed = true
	}
	return changed
}

// raisedFor says whether the thread behind a question raised it as a full
// card itself: one still open, or answered or put away by him since the
// thread last moved. The full card stands for the question.
func raisedFor(all []Card, s Card) bool {
	if !strings.HasPrefix(s.Source, SourceAsk+"question:") || s.Thread == "" {
		return false
	}
	for _, c := range all {
		if c.Source != SourceThread+s.Thread {
			continue
		}
		switch {
		case c.State == Open:
			return true
		case c.State == Answered && !c.AnsweredAt.Before(s.Created):
			return true
		case c.State == Withdrawn && !c.Auto && !c.Updated.Before(s.Created):
			return true // he dismissed it: no card until the thread moves
		}
	}
	return false
}

// answeredAlready says whether he answered this ask, in these words.
func answeredAlready(all []Card, s Card) bool {
	for _, c := range all {
		if c.Source == s.Source && c.Rev == s.Rev && c.State == Answered {
			return true
		}
	}
	return false
}

// lastWithdrawn is the card ox withdrew for this ask in these words, if
// the ask is back: a thread that flickered keeps its card.
func lastWithdrawn(all []Card, s Card) *Card {
	var out *Card
	for i := range all {
		c := &all[i]
		if c.Source == s.Source && c.Rev == s.Rev && c.State == Withdrawn && c.Auto {
			out = c
		}
	}
	return out
}

// refresh carries what the source says now onto its open card: new words
// replace the question; the track, thread and links follow the source. A
// Send's text he edited stays his until the source asks something new.
func refresh(c *Card, s Card, now time.Time) bool {
	before := *c
	if c.Rev != s.Rev {
		c.Kind, c.Question, c.Text, c.Hash, c.Options = s.Kind, s.Question, s.Text, s.Hash, s.Options
		c.Pick, c.Go, c.Undo, c.Rev = s.Pick, s.Go, s.Undo, s.Rev
	}
	c.Track, c.Where, c.Link, c.Goal, c.Thread, c.Note = s.Track, s.Where, s.Link, s.Goal, s.Thread, s.Note
	if s.Snoozed.After(c.Snoozed) {
		c.Snoozed = s.Snoozed
	}
	if same(before, *c) {
		return false
	}
	c.Updated = now.UTC()
	return true
}

func same(a, b Card) bool {
	return a.Kind == b.Kind && a.Question == b.Question && a.Text == b.Text && a.Hash == b.Hash &&
		strings.Join(a.Options, "\x00") == strings.Join(b.Options, "\x00") && a.Pick == b.Pick && a.Go == b.Go &&
		a.Undo == b.Undo && a.Rev == b.Rev && a.Track == b.Track && a.Where == b.Where && a.Link == b.Link &&
		a.Goal == b.Goal && a.Thread == b.Thread && a.Note == b.Note && a.Snoozed.Equal(b.Snoozed)
}

// rev is a sourced card's question as its source says it.
func rev(c Card) string {
	return Short(HashOf(string(c.Kind) + "\x00" + c.Question + "\x00" + c.Text))
}

// quoted is a passage in double quotes, long enough to be the text to send.
var quoted = regexp.MustCompile(`“([^”]{20,})”|"([^"]{20,})"`)

// SplitQuote pulls the text a Send would post out of the question, so the
// card can show it apart: `Post "Release 48 is live…" in #releases?` becomes
// "Post the text below in #releases?" and the passage.
func SplitQuote(q string) (text, quote string) {
	m := quoted.FindStringSubmatchIndex(q)
	if m == nil {
		return q, ""
	}
	if m[2] >= 0 {
		quote = q[m[2]:m[3]]
	} else {
		quote = q[m[4]:m[5]]
	}
	return strings.TrimSpace(q[:m[0]] + "the text below" + q[m[1]:]), strings.TrimSpace(quote)
}

// count is the figure an ask's text carries, without the slash command:
// "Memory: 37 suggestions (/memory-check)" gives "37 suggestions".
func count(what string) string {
	_, rest, ok := strings.Cut(what, ": ")
	if !ok {
		rest = what
	}
	rest, _, _ = strings.Cut(rest, " (")
	return strings.TrimSpace(rest)
}

// sentence trims s and capitalises its first letter.
func sentence(s string) string {
	s = oneLine(s)
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	return string(unicode.ToUpper(r)) + s[n:]
}

func web(u string) string {
	if strings.HasPrefix(u, "https://") {
		return u
	}
	return ""
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

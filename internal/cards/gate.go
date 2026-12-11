package cards

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ashvinbhat/ox/internal/stops"
)

// The card gate: a thread's question, mirrored from where it ended its
// turn, becomes a card only when it opens with a stop kind once markdown
// is stripped, and doesn't point at a card already open. Anything else
// makes no card and stays out of the count: the thread shows as a quiet
// row, "ended on: …", with Reply and Not needed. Every card, whatever its
// source, asks its question in QuestionWords words or fewer; a longer one
// or a raw error folds under a plain headline.

// QuestionWords is the most words a card's question shows.
const QuestionWords = 20

// Gated is what the gate made of a thread's question.
type Gated struct {
	Kind     Kind
	Question string // its words after the kind, markdown stripped
	// Points is the open card its words point at ("reply go on card c67").
	Points string
	// Why says why it makes no card; "" when it does.
	Why string
}

// OK says whether the question makes a card.
func (g Gated) OK() bool { return g.Why == "" }

// Why the gate makes no card.
const (
	whyNoKind  = "it doesn't open with a stop kind"
	whyPoints  = "it points at card %s, open already"
	whyNotCard = "its stop kind %s isn't a card's"
)

// Quiet is why an open card from before the gate is withdrawn: the thread
// shows as a quiet row now.
const Quiet = "no stop kind, so a quiet row under the cards now"

// Gate runs a thread's question through the card gate against the stop
// list and every card.
func Gate(text string, list []stops.Stop, all []Card) Gated {
	plain := StripMarkdown(text)
	if id := Points(text, all); id != "" {
		return Gated{Points: id, Why: strings.Replace(whyPoints, "%s", id, 1)}
	}
	kind := stops.KindOf(plain, list)
	if kind == "" {
		return Gated{Why: whyNoKind}
	}
	k, ok := ParseKind(kind)
	if !ok {
		return Gated{Why: strings.Replace(whyNotCard, "%s", kind, 1)}
	}
	_, rest, _ := strings.Cut(plain, ":")
	rest = sentence(rest)
	if rest == "" {
		return Gated{Why: whyNoKind}
	}
	return Gated{Kind: k, Question: rest}
}

// cardRef is a card's id where words name one: "card c67", "c67 on Today".
var cardRef = regexp.MustCompile(`\bc[0-9]{1,9}\b`)

// Points is the first open card the words name, or "".
func Points(text string, all []Card) string {
	open := map[string]bool{}
	for _, c := range all {
		if c.State == Open {
			open[c.ID] = true
		}
	}
	for _, id := range cardRef.FindAllString(text, -1) {
		if open[id] {
			return id
		}
	}
	return ""
}

var (
	mdLead     = regexp.MustCompile(`^(\s*([-*+>]|#{1,6}|[0-9]{1,3}[.)])\s+)+`)
	mdMarks    = regexp.MustCompile("(\\*\\*|__|`+|~~)")
	mdEmphLead = regexp.MustCompile(`^[*_]+`)
	mdEmphKind = regexp.MustCompile(`^([A-Za-z][A-Za-z ]{0,30})[*_]+:`)
	mdLink     = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
)

// kindLead is a question's leading word and colon, markdown and all, as a
// thread writes it: "Call: …", "- **Call:** …", "**Call**: …".
var kindLead = regexp.MustCompile("^(?:\\s*(?:[-*+>]|#{1,6}|[0-9]{1,3}[.)])\\s+)*[*_`]*([A-Za-z]+)[*_`]*\\s*:[*_`]*\\s*")

// Unkind is a card's question without a leading kind that repeats the
// card's own: every page shows the kind beside the question, so a Call
// card asking "**Call:** which page?" asks "Which page?". A question that
// opens with another kind, or has nothing past its kind, stays as it is.
func Unkind(k Kind, q string) string {
	m := kindLead.FindStringSubmatchIndex(q)
	if m == nil || !strings.EqualFold(q[m[2]:m[3]], string(k)) {
		return q
	}
	rest := strings.TrimSpace(q[m[1]:])
	r, n := utf8.DecodeRuneInString(rest)
	if n == 0 {
		return q
	}
	return string(unicode.ToUpper(r)) + rest[n:]
}

// StripMarkdown takes the markdown off a line of text, so "- **Call:**
// which?" reads "Call: which?": list and quote marks, headings, bold,
// italics, code ticks and link targets go; the words stay.
func StripMarkdown(s string) string {
	s = strings.TrimSpace(s)
	s = mdLink.ReplaceAllString(s, "$1")
	s = mdLead.ReplaceAllString(s, "")
	s = mdMarks.ReplaceAllString(s, "")
	s = mdEmphLead.ReplaceAllString(s, "")
	s = mdEmphKind.ReplaceAllString(s, "$1:")
	return oneLine(s)
}

// Headline is a question as a card shows it: as it is at QuestionWords
// words or fewer, else its first question that fits, else its first
// sentence that fits, else its first QuestionWords words. full is the
// whole question when the headline is shorter, "" when it isn't.
func Headline(q string) (head, full string) {
	q = oneLine(q)
	if words(q) <= QuestionWords {
		return q, ""
	}
	parts := sentences(q)
	for _, s := range parts {
		if strings.HasSuffix(s, "?") && words(s) <= QuestionWords {
			return s, q
		}
	}
	for _, s := range parts {
		if words(s) <= QuestionWords && words(s) >= 3 {
			return s, q
		}
	}
	return strings.Join(strings.Fields(q)[:QuestionWords], " ") + "…", q
}

// sentence ends at . ? or ! before a space or the end.
var sentenceEnd = regexp.MustCompile(`[.?!]+(\s|$)`)

func sentences(s string) []string {
	var out []string
	for s != "" {
		loc := sentenceEnd.FindStringIndex(s)
		if loc == nil {
			out = append(out, strings.TrimSpace(s))
			break
		}
		out = append(out, strings.TrimSpace(s[:loc[1]]))
		s = s[loc[1]:]
	}
	return out
}

func words(s string) int { return len(strings.Fields(s)) }

package cards

import (
	"strings"
	"testing"

	"github.com/ashvinbhat/ox/internal/asks"
	"github.com/ashvinbhat/ox/internal/stops"
)

// The gate's first rule: a thread's question makes a card only when it
// opens with a stop kind once markdown is stripped. The card takes that
// kind. A sign-off, a plain question and a kind the stop list has but no
// card does make none.
func TestTheGateWantsAStopKind(t *testing.T) {
	withSpend := append(stops.Parse("- Spend: money"), list...)
	cases := []struct {
		what   string
		list   []stops.Stop
		kind   Kind
		reason string
	}{
		{"What do you want to work on?", list, "", whyNoKind},
		{"Should the Page-role check move from the ad set to each ad?", list, "", whyNoKind},
		{"Waiting for your OK on its card.", list, "", whyNoKind},
		{"Call:", list, "", whyNoKind},
		{"Note: the deploy is done, what next?", list, "", whyNoKind},
		{"- **Call:** should the check move to each ad?", list, Call, ""},
		{"> *Fact*: which org gets the deck?", list, Fact, ""},
		{"### Do: restart ox serve", list, Do, ""},
		{"`Send`: post the reply?", list, Send, ""},
		{"Spend: a bigger runner for $40?", withSpend, "", "its stop kind Spend isn't a card's"},
	}
	for _, tc := range cases {
		g := Gate(tc.what, tc.list, nil)
		if g.Kind != tc.kind || g.Why != tc.reason || g.OK() != (tc.reason == "") {
			t.Errorf("Gate(%q) = %+v, want kind %q, why %q", tc.what, g, tc.kind, tc.reason)
		}
		_, ok := FromAsk(question("local_a", tc.what, now), tc.list, nil)
		if ok != g.OK() {
			t.Errorf("FromAsk(%q) made a card: %v, the gate says %v", tc.what, ok, g.OK())
		}
	}
	if g := Gate("- **Call:** should the check move to each ad?", list, nil); g.Question != "Should the check move to each ad?" {
		t.Errorf("the card asks %q, without the kind and the markdown", g.Question)
	}
}

// The gate's second rule: a question that points at a card already open
// makes none; the thread's row links to that card. A pointer at a card
// that's closed doesn't count.
func TestTheGateSendsAPointerToItsCard(t *testing.T) {
	all := []Card{{ID: "c67", State: Open}, {ID: "c12", State: Answered}}
	g := Gate("Call: reply go on card c67 on Today", list, all)
	if g.OK() || g.Points != "c67" || g.Why != "it points at card c67, open already" {
		t.Errorf("a pointer at an open card = %+v", g)
	}
	if _, ok := FromAsk(question("local_a", "Call: reply go on card c67 on Today", now), list, all); ok {
		t.Error("a pointer at an open card made a card")
	}
	if g := Gate("Call: c12 is answered; go ahead with each page?", list, all); !g.OK() || g.Points != "" {
		t.Errorf("a pointer at a closed card = %+v", g)
	}
	if g := Gate("Call: rename abc67 and c67x?", list, all); !g.OK() {
		t.Errorf("words that only look like a card id = %+v", g)
	}
}

// Every card asks its question in 20 words or fewer: a longer one keeps
// its first question that fits, else its first sentence, else its first
// 20 words, with the whole folded under it. A raw error folds the same way.
func TestEveryQuestionFitsTwentyWords(t *testing.T) {
	long := "I moved the check to each ad and ran the suite on QA twice, and both runs passed with the new fixtures. Should I open the PR now?"
	head, full := Headline(long)
	if head != "Should I open the PR now?" || full != long {
		t.Errorf("Headline = %q, %q", head, full)
	}
	noQ := "The migration wrote 23 rows. " + strings.Repeat("word ", 30)
	if head, _ := Headline(noQ); head != "The migration wrote 23 rows." {
		t.Errorf("no question: %q", head)
	}
	run := strings.Repeat("gh pr create --head crew/x --title y ", 6)
	if head, full := Headline(run); words(head) != QuestionWords || !strings.HasSuffix(head, "…") || full == "" {
		t.Errorf("one long line: %q", head)
	}
	if head, full := Headline("Ship it?"); head != "Ship it?" || full != "" {
		t.Errorf("a short question changed: %q %q", head, full)
	}

	home := t.TempDir()
	c := mustAdd(t, home, Card{Kind: Call, Question: long, Options: []string{"Open it"}, Full: "gh: exit 1"}, now)
	if words(c.Question) > QuestionWords || c.Question != "Should I open the PR now?" || c.Full != long+"\n\ngh: exit 1" {
		t.Errorf("a raised card: %q, full %q", c.Question, c.Full)
	}
	src, ok := FromAsk(question("local_a", "Call: "+long, now), list, nil)
	if !ok || words(src.Question) > QuestionWords || src.Full == "" {
		t.Errorf("a mirrored card: %q, full %q", src.Question, src.Full)
	}
	for _, a := range []asks.Ask{
		{ID: "merge:ox#64", Kind: asks.KindMerge, What: "Merge ox#64: " + strings.Repeat("a long title ", 10), Link: "https://github.com/ashvinbhat/ox/pull/64"},
		{ID: "review:backend#1", Kind: asks.KindReview, What: "Review backend#1 for " + strings.Repeat("someone ", 25)},
	} {
		if c, _ := FromAsk(a, list, nil); words(c.Question) > QuestionWords {
			t.Errorf("%s asks in %d words", a.ID, words(c.Question))
		}
	}
}

// Do is a card kind: a step only he can do with his own hands. Its
// buttons are Done and Not needed; it opens a page or names a Mac app;
// it asks at every level, as ox can't do it for him.
func TestDoIsACardKindThatAlwaysAsks(t *testing.T) {
	home := t.TempDir()
	c := mustAdd(t, home, Card{Kind: "do", Question: "Log in to AWS SSO on the default profile?", App: "Terminal"}, now)
	if c.Kind != Do || strings.Join(c.Options, ",") != "Done,Not needed" || c.App != "Terminal" {
		t.Errorf("a Do card = %+v", c)
	}
	if AlwaysAsks(c) != "only you can do it" {
		t.Errorf("a Do card asks at every level? %q", AlwaysAsks(c))
	}
	if _, err := GoWithPick(home, c.ID, InRule, "r1", now); err == nil {
		t.Error("ox answered a Do card on its own")
	}
	if _, err := Add(home, Card{Kind: Call, Question: "Which?", App: "Terminal"}, now); err == nil {
		t.Error("a Call card named an app")
	}
	if _, err := Add(home, Card{Kind: Do, Question: "Restart it?", App: "-a; rm"}, now); err == nil {
		t.Error("a Do card named something that isn't an app's name")
	}
	if k, ok := ParseKind("DO"); !ok || k != Do {
		t.Error("Do isn't a kind")
	}
	if _, err := Answer(home, c.ID, DoNotNeeded, "", InToday, now); err != nil {
		t.Errorf("Not needed: %v", err)
	}
}

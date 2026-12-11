package cards

import (
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/asks"
	"github.com/ashvinbhat/ox/internal/stops"
)

var now = time.Date(2026, 12, 6, 17, 0, 0, 0, time.UTC)

func mustAdd(t *testing.T, home string, c Card, at time.Time) Card {
	t.Helper()
	out, err := Add(home, c, at)
	if err != nil {
		t.Fatalf("Add %+v: %v", c, err)
	}
	return out
}

func ids(cs []Card) string {
	var out []string
	for _, c := range cs {
		out = append(out, c.ID)
	}
	return strings.Join(out, ",")
}

func TestAddChecksTheCard(t *testing.T) {
	home := t.TempDir()
	bad := []Card{
		{Kind: "Ask", Question: "x"},
		{Kind: Call},
		{Kind: Send, Question: "Post it?"},
		{Kind: Call, Question: "x", Text: "only a send has text"},
		{Kind: Merge, Question: "Merge it?"},
		{Kind: Merge, Question: "Merge it?", Link: "https://github.com/o/r/pull/1", Options: []string{"Merge"}},
		{Kind: Call, Question: "x", Goal: "ticket 12"},
		{Kind: Call, Question: "x", Thread: "abc"},
		{Kind: Call, Question: "x", Link: "http://example.com"},
		{Kind: Call, Question: "x", Source: "someone"},
	}
	for _, c := range bad {
		if _, err := Add(home, c, now); err == nil {
			t.Errorf("Add took %+v", c)
		}
	}
	c := mustAdd(t, home, Card{Kind: "send", Question: " Post   this in #oncall? ", Text: "The loop is on.", Thread: "local_ab-1"}, now)
	if c.ID != "c1" || c.Kind != Send || c.Question != "Post this in #oncall?" || c.State != Open {
		t.Fatalf("card = %+v", c)
	}
	if c.Hash != HashOf("The loop is on.") || c.Goal != "thread:local_ab-1" || c.Source != "thread:local_ab-1" {
		t.Fatalf("hash, goal or source = %q %q %q", c.Hash, c.Goal, c.Source)
	}
	if strings.Join(c.Options, ",") != "Send" {
		t.Fatalf("a Send with no buttons gets Send: %q", c.Options)
	}
	if fi, err := os.Stat(path(home)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("cards file: %v %v", fi, err)
	}
}

// One open card per goal: a second question on the same goal waits behind
// the first, can't be answered, and comes up once the first is answered.
func TestOneOpenCardPerGoal(t *testing.T) {
	home := t.TempDir()
	first := mustAdd(t, home, Card{Kind: Call, Question: "Each page or highest?", Goal: "pr:backend#12", Options: []string{"Each page", "Highest"}}, now)
	second := mustAdd(t, home, Card{Kind: Fact, Question: "Which account?", Goal: "pr:backend#12"}, now.Add(time.Minute))
	other := mustAdd(t, home, Card{Kind: Fact, Question: "Which deck?", Goal: "task:9"}, now.Add(2*time.Minute))
	all, _ := Load(home)
	if got := ids(Active(all, now.Add(time.Hour))); got != first.ID+","+other.ID {
		t.Fatalf("active = %s", got)
	}
	if Behind(all, second) != first.ID || WaitingBehind(all, first) != 1 {
		t.Fatalf("behind = %q, waiting = %d", Behind(all, second), WaitingBehind(all, first))
	}
	if _, err := Answer(home, second.ID, "work", "", InToday, now); !errors.Is(err, ErrBehind) {
		t.Fatalf("answering the second first: %v", err)
	}
	if _, err := Answer(home, first.ID, "each page", "", InToday, now); err != nil {
		t.Fatal(err)
	}
	all, _ = Load(home)
	if got := ids(Active(all, now.Add(time.Hour))); got != second.ID+","+other.ID {
		t.Fatalf("after the first: active = %s", got)
	}
}

// First answer wins: answering is a compare-and-set, across processes and
// goroutines alike; the loser hears what won and where.
func TestFirstAnswerWins(t *testing.T) {
	home := t.TempDir()
	c := mustAdd(t, home, Card{Kind: Call, Question: "Each page or highest?", Options: []string{"Each page", "Highest"}}, now)
	var wg sync.WaitGroup
	var mu sync.Mutex
	won, lost := 0, 0
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			where, answer := InToday, "Each page"
			if i%2 == 1 {
				where, answer = InDrover, "Highest"
			}
			_, err := Answer(home, c.ID, answer, "", where, now)
			mu.Lock()
			defer mu.Unlock()
			var taken *Taken
			switch {
			case err == nil:
				won++
			case errors.As(err, &taken):
				lost++
			default:
				t.Errorf("answer: %v", err)
			}
		}()
	}
	wg.Wait()
	if won != 1 || lost != 7 {
		t.Fatalf("won %d, lost %d", won, lost)
	}
	got, _ := Get(home, c.ID)
	_, err := Answer(home, c.ID, "Highest", "", InCLI, now)
	var taken *Taken
	if !errors.As(err, &taken) || taken.Card.Answer != got.Answer || !strings.Contains(err.Error(), got.Answer) {
		t.Fatalf("late answer: %v", err)
	}
	if _, err := Answer(home, c.ID, "Neither", "", InToday, now); err == nil {
		t.Fatal("an answer that's no button went in")
	}
}

func TestAnswerTakesOnlyItsButtonsOrWords(t *testing.T) {
	home := t.TempDir()
	call := mustAdd(t, home, Card{Kind: Call, Question: "Which way?", Options: []string{"Left", "Right"}}, now)
	if _, err := Answer(home, call.ID, "Up", "", InToday, now); err == nil {
		t.Fatal("an answer that's no button went in")
	}
	if got, err := Answer(home, call.ID, "left", "", InToday, now); err != nil || got.Answer != "Left" || got.AnsweredIn != InToday {
		t.Fatalf("Answer = %+v, %v", got, err)
	}
	fact := mustAdd(t, home, Card{Kind: Fact, Question: "Which account?"}, now)
	if _, err := Answer(home, fact.ID, "  ", "", InToday, now); err == nil {
		t.Fatal("an empty answer went in")
	}
	if got, err := Answer(home, fact.ID, "The work one", "", InDrover, now); err != nil || got.Answer != "The work one" {
		t.Fatalf("Answer = %+v, %v", got, err)
	}
}

// Go covers the exact text: an answer on other text is refused, and an
// edit after the answer takes it back so the card asks again.
func TestGoCoversTheExactText(t *testing.T) {
	home := t.TempDir()
	c := mustAdd(t, home, Card{Kind: Send, Question: "Post this in #oncall?", Text: "The loop is on in prod."}, now)
	if _, err := Answer(home, c.ID, "Send", HashOf("The loop is on in QA."), InToday, now); !errors.Is(err, ErrTextChanged) {
		t.Fatalf("Go on other text: %v", err)
	}
	if _, err := Answer(home, c.ID, "Send", "", InToday, now); !errors.Is(err, ErrTextChanged) {
		t.Fatalf("Go with no hash: %v", err)
	}
	got, err := Answer(home, c.ID, "Send", c.Hash, InToday, now)
	if err != nil || got.GoHash != c.Hash || !got.WentGo() {
		t.Fatalf("Go = %+v, %v", got, err)
	}
	if !strings.Contains(got.Reply(), "The loop is on in prod.") || !strings.Contains(got.Reply(), Short(c.Hash)) {
		t.Fatalf("reply leaves out the text:\n%s", got.Reply())
	}
	same, err := Edit(home, c.ID, "The loop is on in prod.", now.Add(time.Minute))
	if err != nil || same.State != Answered {
		t.Fatalf("the same text took the Go back: %+v, %v", same, err)
	}
	edited, err := Edit(home, c.ID, "The loop is on in prod, every 6 hours.", now.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if edited.State != Open || edited.Answer != "" || edited.GoHash != "" || !strings.Contains(edited.TakenBack, "taken back") {
		t.Fatalf("edit after Go: %+v", edited)
	}
	if _, err := Answer(home, c.ID, "Send", c.Hash, InToday, now); !errors.Is(err, ErrTextChanged) {
		t.Fatalf("Go on the old text after the edit: %v", err)
	}
	if _, err := Answer(home, c.ID, "Send", edited.Hash, InToday, now); err != nil {
		t.Fatalf("Go on the new text: %v", err)
	}
}

// A Merge card never merges: there's no answer to give it.
func TestMergeCardIsNeverAnswered(t *testing.T) {
	home := t.TempDir()
	c := mustAdd(t, home, Card{Kind: Merge, Question: "Merge dars#843?", Link: "https://github.com/CBX1/dars/pull/843"}, now)
	if len(c.Options) != 0 {
		t.Fatalf("a Merge card has buttons to answer: %q", c.Options)
	}
	for _, a := range []string{"Go", "Merge", "Open on GitHub", ""} {
		if _, err := Answer(home, c.ID, a, "", InToday, now); !errors.Is(err, ErrMerge) {
			t.Fatalf("answering a Merge card %q: %v", a, err)
		}
	}
	if got, _ := Get(home, c.ID); got.State != Open {
		t.Fatalf("state = %s", got.State)
	}
}

func TestSnoozeUnneededAndWithdraw(t *testing.T) {
	home := t.TempDir()
	c := mustAdd(t, home, Card{Kind: Fact, Question: "Which account?"}, now)
	if _, err := Snooze(home, c.ID, now.Add(SnoozeFor), now); err != nil {
		t.Fatal(err)
	}
	all, _ := Load(home)
	if len(Active(all, now.Add(time.Hour))) != 0 || len(Snoozed(all, now.Add(time.Hour))) != 1 {
		t.Fatal("a snoozed card still shows")
	}
	if len(Active(all, now.Add(25*time.Hour))) != 1 {
		t.Fatal("a snooze outlasted its day")
	}
	got, err := Unneeded(home, c.ID, true, now)
	if err != nil || got.Unneeded.IsZero() || got.State != Open {
		t.Fatalf("unneeded = %+v, %v", got, err)
	}
	got, err = Withdraw(home, c.ID, "asked twice", now)
	if err != nil || got.State != Withdrawn || got.Why != "asked twice" || got.Auto {
		t.Fatalf("withdraw = %+v, %v", got, err)
	}
	var taken *Taken
	if _, err := Answer(home, c.ID, "x", "", InToday, now); !errors.As(err, &taken) || !strings.Contains(err.Error(), "withdrawn") {
		t.Fatalf("answering a withdrawn card: %v", err)
	}
}

func TestOldCardsAreDropped(t *testing.T) {
	home := t.TempDir()
	old := mustAdd(t, home, Card{Kind: Fact, Question: "Old?"}, now)
	if _, err := Withdraw(home, old.ID, "done", now); err != nil {
		t.Fatal(err)
	}
	open := mustAdd(t, home, Card{Kind: Fact, Question: "Still open?"}, now)
	mustAdd(t, home, Card{Kind: Fact, Question: "New"}, now.Add(31*24*time.Hour))
	all, _ := Load(home)
	if got := ids(all); got != open.ID+",c3" {
		t.Fatalf("kept %s", got)
	}
}

// A card shows its kind once: a question that opens with its own card's
// kind, markdown and all, loses it, whether a thread raises it now or it
// sits in the store from before (c104, "Call: Call: …" in `ox asks`). A
// question that opens with another kind keeps it.
func TestACardShowsItsKindOnce(t *testing.T) {
	cases := []struct {
		kind Kind
		q    string
		want string
	}{
		{Call, "Call: keep the Rubrik rows?", "Keep the Rubrik rows?"},
		{Call, "- **Call:** which page first?", "Which page first?"},
		{Call, "**call**: which page first?", "Which page first?"},
		{Fact, "> *Fact*: which org gets the deck?", "Which org gets the deck?"},
		{Merge, "Merge: merge CBX1/skills#2246?", "Merge CBX1/skills#2246?"},
		{Send, "`Send`: post this reply on backend#7529?", "Post this reply on backend#7529?"},
		{Call, "Fact: which org gets the deck?", "Fact: which org gets the deck?"},
		{Do, "Do you want the deck in PDF?", "Do you want the deck in PDF?"},
		{Call, "Note: the deploy is done, what next?", "Note: the deploy is done, what next?"},
		{Call, "Call:", "Call:"},
	}
	for _, tc := range cases {
		if got := Unkind(tc.kind, tc.q); got != tc.want {
			t.Errorf("Unkind(%s, %q) = %q, want %q", tc.kind, tc.q, got, tc.want)
		}
	}

	home := t.TempDir()
	twenty := strings.TrimSpace(strings.Repeat("word ", 20)) + "?"
	added := mustAdd(t, home, Card{Kind: Call, Question: "Call: " + twenty}, now)
	if added.Question != "Word"+twenty[4:] || added.Full != "" {
		t.Errorf("a raised card asks %q (full %q), want its 20 words without the kind", added.Question, added.Full)
	}

	home = t.TempDir()
	if err := os.MkdirAll(Dir(home), 0o755); err != nil {
		t.Fatal(err)
	}
	stored := `{"next": 2, "cards": [
		{"id": "c1", "kind": "Call", "state": "open", "source": "thread:local_a", "question": "Call: my QA runs wrote rows into Rubrik. Get a token so I can rerun?"},
		{"id": "c2", "kind": "Call", "state": "open", "source": "thread:local_b", "question": "Fact: which org gets the deck?"}]}`
	if err := os.WriteFile(path(home), []byte(stored), 0o600); err != nil {
		t.Fatal(err)
	}
	all, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	if got := all[0].Question; got != "My QA runs wrote rows into Rubrik. Get a token so I can rerun?" {
		t.Errorf("a card from before asks %q, still with its kind", got)
	}
	if got := all[1].Question; got != "Fact: which org gets the deck?" {
		t.Errorf("a Call card opening with another kind asks %q", got)
	}
}

var list = stops.Parse("- Send: x\n- Delete: x\n- Merge: x\n- Call: x\n- Fact: x\n- Do: x\n")

func question(id, what string, since time.Time) asks.Ask {
	return asks.Ask{ID: "question:" + id, Kind: asks.KindQuestion, What: what, Where: "Thread " + id, Link: id, Thread: id, Track: "ox", Since: since}
}

func sources(as ...asks.Ask) Sources {
	var s Sources
	for _, a := range as {
		if c, ok := FromAsk(a, list, nil); ok {
			s.Cards = append(s.Cards, c)
		}
	}
	return s
}

func TestFromAskMakesEachKind(t *testing.T) {
	cases := []struct {
		a              asks.Ask
		kind           Kind
		question, text string
		goal, link     string
		options        string
	}{
		{question("local_a", `Send: post "The QA explore loop is on in prod from today." in #oncall?`, now),
			Send, "Post the text below in #oncall?", "The QA explore loop is on in prod from today.", "thread:local_a", "", "Send"},
		{question("local_b", "call: each page or only the highest?", now), Call, "Each page or only the highest?", "", "thread:local_b", "", ""},
		{question("local_c", "- **Call:** should I go on?", now), Call, "Should I go on?", "", "thread:local_c", "", ""},
		{question("local_e", "Do: run `aws sso login` in a terminal, then https://console.aws.amazon.com/ once.", now), Do,
			"Run aws sso login in a terminal, then https://console.aws.amazon.com/ once.", "", "thread:local_e", "https://console.aws.amazon.com/", "Done,Not needed"},
		{question("local_d", "Merge: merge CBX1/api-automation#960 now?", now), Merge, "Merge CBX1/api-automation#960 now?", "", "thread:local_d", "https://github.com/CBX1/api-automation/pull/960", ""},
		{asks.Ask{ID: "review:backend#7090", Kind: asks.KindReview, What: "Re-review backend#7090 (new commits)", Link: "https://github.com/CBX1/backend/pull/7090"},
			Start, "Re-review backend#7090 (new commits)", "", "pr:backend#7090", "https://github.com/CBX1/backend/pull/7090", "Start"},
		{asks.Ask{ID: "merge:ox#64", Kind: asks.KindMerge, What: "Merge ox#64: chat rail", Link: "https://github.com/ashvinbhat/ox/pull/64"},
			Merge, "Merge ox#64: chat rail", "", "pr:ox#64", "https://github.com/ashvinbhat/ox/pull/64", ""},
		{asks.Ask{ID: "memory", Kind: asks.KindMemory, What: "Memory: 41 suggestions (/memory-check)"}, Start, "Work through 41 suggestions from the memory check", "", "", "", "Start"},
		{asks.Ask{ID: "recap", Kind: asks.KindRecap, What: "Recap: 12 decisions this week (/recap)"}, Start, "Do the weekly recap: 12 decisions this week", "", "", "", "Start"},
	}
	for _, tc := range cases {
		c, ok := FromAsk(tc.a, list, nil)
		if !ok {
			t.Fatalf("no card for %s", tc.a.ID)
		}
		if c.Kind != tc.kind || c.Question != tc.question || c.Text != tc.text || c.Goal != tc.goal || c.Link != tc.link || strings.Join(c.Options, ",") != tc.options {
			t.Errorf("%s: got %s %q %q %q %q %q", tc.a.ID, c.Kind, c.Question, c.Text, c.Goal, c.Link, c.Options)
		}
		if c.Go == "" || c.Undo == "" || c.Source != "ask:"+tc.a.ID {
			t.Errorf("%s: go %q, undo %q, source %q", tc.a.ID, c.Go, c.Undo, c.Source)
		}
		if c.Kind == Merge && !strings.Contains(c.Go, "ox never merges") {
			t.Errorf("%s: a Merge card's Go says %q", tc.a.ID, c.Go)
		}
	}
	if _, ok := FromAsk(asks.Ask{ID: "fix:ox#1", Kind: asks.KindFix}, list, nil); ok {
		t.Error("a thread's own fix became a card")
	}
}

func TestSyncFollowsTheAsks(t *testing.T) {
	home := t.TempDir()
	q := question("local_a", "Call: each page or highest?", now.Add(-time.Hour))
	m := asks.Ask{ID: "merge:ox#64", Kind: asks.KindMerge, What: "Merge ox#64: rail", Link: "https://github.com/ashvinbhat/ox/pull/64", Since: now.Add(-2 * time.Hour)}
	if err := Sync(home, sources(q, m), now); err != nil {
		t.Fatal(err)
	}
	all, _ := Load(home)
	if len(all) != 2 || !all[0].Created.Equal(q.Since) {
		t.Fatalf("cards = %+v", all)
	}
	fi, _ := os.Stat(path(home))
	// The same asks again: nothing written.
	if err := Sync(home, sources(q, m), now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if fi2, _ := os.Stat(path(home)); !fi2.ModTime().Equal(fi.ModTime()) {
		t.Fatal("a sync with nothing new wrote the file")
	}
	// The question in new words updates its card; the merge is resolved.
	q2 := q
	q2.What = "Call: each page, or only the highest one?"
	src := sources(q2)
	src.Gone = map[string]string{"ask:merge:ox#64": "resolved: ox#64 merged"}
	if err := Sync(home, src, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	all, _ = Load(home)
	if all[0].State != Open || all[0].Question != "Each page, or only the highest one?" || all[0].ID != "c1" {
		t.Fatalf("question card = %+v", all[0])
	}
	if all[1].State != Withdrawn || all[1].Why != "resolved: ox#64 merged" {
		t.Fatalf("merge card = %+v", all[1])
	}
	// He answers; the thread still shows the question until it moves: the
	// card stays answered and no new one comes.
	if _, err := Answer(home, "c1", "Each page", "", InToday, now.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := Sync(home, sources(q2), now.Add(4*time.Minute)); err != nil {
		t.Fatal(err)
	}
	all, _ = Load(home)
	if len(all) != 2 || all[0].State != Answered {
		t.Fatalf("after the answer: %+v", all)
	}
	// It asks something new: a new card.
	q3 := q2
	q3.What, q3.Since = "Fact: which org?", now.Add(5*time.Minute)
	_ = Sync(home, sources(q3), now.Add(5*time.Minute))
	all, _ = Load(home)
	if len(all) != 3 || all[2].Kind != Fact || all[2].State != Open {
		t.Fatalf("a new question: %+v", all)
	}
}

// A thread that went quiet a moment keeps its card when it asks again in
// the same words.
func TestSyncKeepsTheCardThroughAFlicker(t *testing.T) {
	home := t.TempDir()
	q := question("local_a", "Fact: which org?", now)
	_ = Sync(home, sources(q), now)
	_ = Sync(home, Sources{}, now.Add(time.Minute))
	all, _ := Load(home)
	if all[0].State != Withdrawn || !all[0].Auto {
		t.Fatalf("gone: %+v", all[0])
	}
	_ = Sync(home, sources(q), now.Add(2*time.Minute))
	all, _ = Load(home)
	if len(all) != 1 || all[0].State != Open || all[0].ID != "c1" {
		t.Fatalf("back: %+v", all)
	}
}

// A thread that raised its question as a full card isn't asked twice:
// the full card stands for the question in its next-step box.
func TestSyncLeavesAQuestionItsThreadRaised(t *testing.T) {
	home := t.TempDir()
	raised := mustAdd(t, home, Card{Kind: Call, Question: "Each page or highest?", Pick: "Each page", Go: "Writes the fix", Undo: "Answer again",
		Options: []string{"Each page", "Highest"}, Thread: "local_a"}, now)
	q := question("local_a", "Call: each page or highest?", now.Add(time.Minute))
	_ = Sync(home, sources(q), now.Add(time.Minute))
	all, _ := Load(home)
	if len(all) != 1 {
		t.Fatalf("asked twice: %+v", all)
	}
	if _, err := Answer(home, raised.ID, "Each page", "", InToday, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	_ = Sync(home, sources(q), now.Add(3*time.Minute))
	all, _ = Load(home)
	if len(all) != 1 {
		t.Fatalf("the answered question came back: %+v", all)
	}
}

// Needs-you stays live: a raised card whose PR merged or whose thread was
// archived is withdrawn, saying why.
func TestSyncWithdrawsRaisedCardsThatEnded(t *testing.T) {
	home := t.TempDir()
	pr := mustAdd(t, home, Card{Kind: Call, Question: "Ship it behind a flag?", Goal: "pr:backend#12"}, now)
	th := mustAdd(t, home, Card{Kind: Fact, Question: "Which org?", Thread: "local_gone"}, now)
	keep := mustAdd(t, home, Card{Kind: Fact, Question: "Which deck?"}, now)
	src := Sources{Ended: func(c Card) string {
		switch {
		case c.Goal == "pr:backend#12":
			return "backend#12 merged"
		case c.Thread == "local_gone":
			return "its thread was archived"
		}
		return ""
	}}
	if err := Sync(home, src, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	for _, want := range []struct {
		id    string
		state State
		why   string
	}{{pr.ID, Withdrawn, "backend#12 merged"}, {th.ID, Withdrawn, "its thread was archived"}, {keep.ID, Open, ""}} {
		got, _ := Get(home, want.id)
		if got.State != want.state || got.Why != want.why {
			t.Errorf("%s = %s %q", want.id, got.State, got.Why)
		}
	}
}

func TestSyncCarriesAnAskSnooze(t *testing.T) {
	home := t.TempDir()
	src := sources(question("local_a", "Fact: which org?", now))
	src.Snoozed = map[string]time.Time{"ask:question:local_a": now.Add(SnoozeFor)}
	_ = Sync(home, src, now)
	all, _ := Load(home)
	if len(Active(all, now.Add(time.Hour))) != 0 {
		t.Fatal("an ask snoozed with `ox asks snooze` shows")
	}
}

func TestSplitQuote(t *testing.T) {
	text, quote := SplitQuote(`Post "Release 48 is live for every org." in #releases?`)
	if text != "Post the text below in #releases?" || quote != "Release 48 is live for every org." {
		t.Fatalf("got %q %q", text, quote)
	}
	if text, quote := SplitQuote(`Post "short" now?`); quote != "" || text != `Post "short" now?` {
		t.Fatalf("a short quote split: %q %q", text, quote)
	}
}

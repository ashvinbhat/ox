package web

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/asks"
	"github.com/ashvinbhat/ox/internal/desktop"
	"github.com/ashvinbhat/ox/internal/stops"
)

var now = time.Date(2026, 12, 2, 16, 0, 0, 0, time.Local)

var stopList = []stops.Stop{{Kind: "Send"}, {Kind: "Delete"}, {Kind: "Merge"}, {Kind: "Call"}, {Kind: "Fact"}}

// fixture is a queue with one ask of every kind, the threads behind them, and
// threads at work, finished today and finished yesterday.
func fixture() Inputs {
	return Inputs{
		Queue: asks.Queue{Waiting: []asks.Ask{
			{ID: "question:local_send", Kind: asks.KindQuestion, Thread: "local_send", Where: "Weekly release",
				What:  `Send: post "Release 48 is live in prod. Full notes in Notion." in #releases?`,
				Since: now.Add(-3 * time.Hour)},
			{ID: "question:local_call", Kind: asks.KindQuestion, Thread: "local_call", Where: "Segment export review",
				What: "Call: keep the coded exception, or switch to IllegalStateException?", Since: now.Add(-4 * 24 * time.Hour), Stale: true},
			{ID: "question:local_old", Kind: asks.KindQuestion, Thread: "local_old", Where: "Durability deck",
				What: "export the deck to Google Slides", Since: now.Add(-20 * time.Minute), Settled: "ox#35 merged since"},
			{ID: "review:backend#7155", Kind: asks.KindReview, What: "Re-review backend#7155 (new commits since your review)",
				Link: "https://github.com/CBX1/backend/pull/7155", Since: now.Add(-9 * 24 * time.Hour)},
			{ID: "merge:ox#61", Kind: asks.KindMerge, What: "Merge ox#61: Add --since to ox journal", Where: "ox journal since",
				Link: "https://github.com/ashvinbhat/ox/pull/61", Thread: "local_merge", Since: now.Add(-time.Hour)},
			{ID: "memory", Kind: asks.KindMemory, What: "Memory: 37 suggestions (/memory-check)", Since: now.Add(-2 * 24 * time.Hour)},
			{ID: "recap", Kind: asks.KindRecap, What: "Recap: 6 decisions this week (/recap)", Since: now},
		}},
		Threads: []Thread{
			{ID: "local_send", Title: "Weekly release", State: desktop.StateNeedsYou, LastActive: now.Add(-3 * time.Hour)},
			{ID: "local_call", Title: "Segment export review", State: desktop.StateNeedsYou, LastActive: now.Add(-96 * time.Hour),
				PRs: []PRLink{{Ref: "backend#7300", URL: "https://github.com/CBX1/backend/pull/7300"}}},
			{ID: "local_work", Title: "Telegram stops", State: desktop.StateWorking, Recap: "wiring button taps to the stop gate", LastActive: now.Add(-time.Minute)},
			{ID: "local_new", Title: "LinkedIn ad images", State: desktop.StateWorking, LastActive: now.Add(-2 * time.Minute)},
			{ID: "local_stuck", Title: "QA alert triage", State: desktop.StateStuck, LastActive: now.Add(-2 * time.Hour)},
			{ID: "local_done", Title: "Durable agents flag", State: desktop.StateDone, Recap: "flag on in QA", LastActive: now.Add(-2 * time.Hour)},
			{ID: "local_review", Title: "Docker research", State: desktop.StateInReview, LastActive: now.Add(-time.Hour)},
			{ID: "local_yday", Title: "Yesterday's thread", State: desktop.StateDone, LastActive: now.Add(-20 * time.Hour)},
		},
		PRs: []asks.PR{
			{Repo: "ashvinbhat/ox", Number: 61, Title: "Add --since to ox journal", URL: "https://github.com/ashvinbhat/ox/pull/61",
				Checks: asks.ChecksPassing, Review: "", Mergeable: "MERGEABLE", Mine: true},
			{Repo: "CBX1/backend", Number: 7300, Title: "Segment export", URL: "https://github.com/CBX1/backend/pull/7300",
				Checks: asks.ChecksFailing, Review: "CHANGES_REQUESTED"},
		},
		Reviews: []Review{{Ref: "backend#7155", Title: "Load state machines once at startup", Author: "app/different-dars", Why: "new commits since your review"}},
		Stops:   stopList,
	}
}

func TestBuildHomeTopIsTheFirstAskAlone(t *testing.T) {
	h := BuildHome(fixture(), now)
	if h.Top == nil || h.Top.ID != "question:local_send" {
		t.Fatalf("top = %+v, want the Send ask", h.Top)
	}
	if h.Top.Kind != "Send" || h.Top.Tone != tonePeach {
		t.Errorf("top chip = %s/%s, want Send/peach", h.Top.Kind, h.Top.Tone)
	}
	if want := "Post the text below in #releases?"; h.Top.Text != want {
		t.Errorf("top text = %q, want %q", h.Top.Text, want)
	}
	if want := "Release 48 is live in prod. Full notes in Notion."; h.Top.Quote != want {
		t.Errorf("top quote = %q, want %q", h.Top.Quote, want)
	}
	if h.Top.Where != "Weekly release" {
		t.Errorf("top from = %q", h.Top.Where)
	}
	for _, it := range h.Also {
		if it.ID == h.Top.ID {
			t.Errorf("the top ask is also a row")
		}
	}
	if len(h.Also) != 6 {
		t.Errorf("also = %d rows, want 6", len(h.Also))
	}
}

func TestBuildHomeRowsSayTheAskInWords(t *testing.T) {
	h := BuildHome(fixture(), now)
	want := map[string]struct{ kind, tone, text, where string }{
		"question:local_call": {"Call", toneLavender, "Keep the coded exception, or switch to IllegalStateException?", "Segment export review"},
		"question:local_old":  {"Ask", toneLavender, "Export the deck to Google Slides", "Durability deck"},
		"review:backend#7155": {"Review", toneSky, "Load state machines once at startup", "backend"},
		"merge:ox#61":         {"Merge", toneMint, "Add --since to ox journal", "ox journal since"},
		"memory":              {"Memory", toneGrey, "The memory check left suggestions", ""},
		"recap":               {"Recap", toneGrey, "The weekly recap is due", ""},
	}
	for _, it := range h.Also {
		w, ok := want[it.ID]
		if !ok {
			t.Errorf("unexpected row %s", it.ID)
			continue
		}
		if it.Kind != w.kind || it.Tone != w.tone || it.Text != w.text || it.Where != w.where {
			t.Errorf("%s = %s/%s %q from %q, want %s/%s %q from %q", it.ID, it.Kind, it.Tone, it.Text, it.Where, w.kind, w.tone, w.text, w.where)
		}
	}
}

// Counts, ages and PR numbers live in the peek, never in a row.
func TestBuildHomeKeepsFiguresInThePeek(t *testing.T) {
	h := BuildHome(fixture(), now)
	figures := regexp.MustCompile(`#\d|\d+ (suggestion|decision|day|hour|minute)|/[a-z-]+\b`)
	for _, it := range h.Also {
		if figures.MatchString(it.Text) || figures.MatchString(it.Where) {
			t.Errorf("row %s carries a figure: %q / %q", it.ID, it.Text, it.Where)
		}
	}
	peek := map[string][]Line{}
	waited := map[string]string{}
	for _, it := range h.Also {
		peek[it.ID], waited[it.ID] = it.Peek, it.Waited
	}
	checks := []struct {
		id   string
		line Line
	}{
		{"review:backend#7155", Line{Text: "backend#7155", URL: "https://github.com/CBX1/backend/pull/7155"}},
		{"review:backend#7155", Line{Text: "New commits since your review"}},
		{"review:backend#7155", Line{Text: "By different-dars"}},
		{"merge:ox#61", Line{Text: "ox#61: CI passing", URL: "https://github.com/ashvinbhat/ox/pull/61"}},
		{"question:local_call", Line{Text: "backend#7300: CI failing, changes requested", URL: "https://github.com/CBX1/backend/pull/7300"}},
		{"question:local_old", Line{Text: "ox#35 merged since"}},
		{"memory", Line{Text: "37 suggestions"}},
		{"recap", Line{Text: "6 decisions this week"}},
	}
	for _, c := range checks {
		found := false
		for _, l := range peek[c.id] {
			found = found || l == c.line
		}
		if !found {
			t.Errorf("peek of %s = %+v, want %+v in it", c.id, peek[c.id], c.line)
		}
	}
	for id, w := range map[string]string{"review:backend#7155": "Waiting 9 days", "merge:ox#61": "Waiting 1 hour", "question:local_old": "Waiting 20 minutes", "recap": "Asked just now"} {
		if waited[id] != w {
			t.Errorf("waited %s = %q, want %q", id, waited[id], w)
		}
	}
}

func TestBuildHomeRunningAndDoneToday(t *testing.T) {
	h := BuildHome(fixture(), now)
	want := []Running{
		{ID: "local_work", Title: "Telegram stops", Status: "wiring button taps to the stop gate"},
		{ID: "local_new", Title: "LinkedIn ad images", Status: "working on it"},
		{ID: "local_stuck", Title: "QA alert triage", Status: "went quiet mid-turn", Quiet: true},
	}
	if len(h.Running) != len(want) {
		t.Fatalf("running = %+v, want %+v", h.Running, want)
	}
	for i := range want {
		got := h.Running[i]
		if got.ID != want[i].ID || got.Title != want[i].Title || got.Status != want[i].Status || got.Quiet != want[i].Quiet {
			t.Errorf("running[%d] = %+v, want %+v", i, got, want[i])
		}
	}
	wantDone := []Done{{ID: "done:local_review", Title: "Docker research", Status: "in review"}, {ID: "done:local_done", Title: "Durable agents flag", Status: "flag on in QA"}}
	if len(h.Done) != 2 {
		t.Fatalf("done today = %+v, want %+v (yesterday's left out)", h.Done, wantDone)
	}
	for i := range wantDone {
		got := h.Done[i]
		if got.ID != wantDone[i].ID || got.Title != wantDone[i].Title || got.Status != wantDone[i].Status {
			t.Errorf("done[%d] = %+v, want %+v", i, got, wantDone[i])
		}
	}
	if h.DoneNames != "Docker research, Durable agents flag" {
		t.Errorf("done names = %q", h.DoneNames)
	}
}

func TestBuildHomeEmptyQueue(t *testing.T) {
	h := BuildHome(Inputs{}, now)
	if h.Top != nil || h.Also != nil || h.Running != nil || h.Done != nil {
		t.Errorf("empty inputs gave %+v", h)
	}
}

func TestSplitQuote(t *testing.T) {
	for _, c := range []struct{ in, text, quote string }{
		{`Post "short" in #x?`, `Post "short" in #x?`, ""},
		{`Reply on the PR: “Thanks, fixed in the next commit with a test.”`, "Reply on the PR: the text below", "Thanks, fixed in the next commit with a test."},
		{"Post the weekly note in #releases?", "Post the weekly note in #releases?", ""},
	} {
		text, quote := splitQuote(c.in)
		if text != c.text || quote != c.quote {
			t.Errorf("splitQuote(%q) = %q, %q; want %q, %q", c.in, text, quote, c.text, c.quote)
		}
	}
}

func TestLinksAreHTTPSOnly(t *testing.T) {
	in := Inputs{Queue: asks.Queue{Waiting: []asks.Ask{
		{ID: "review:x#1", Kind: asks.KindReview, Link: "javascript:alert(1)", Since: now},
	}}}
	h := BuildHome(in, now)
	if h.Top.Link != "" {
		t.Errorf("link = %q, want none", h.Top.Link)
	}
	for _, l := range h.Top.Peek {
		if l.URL != "" && !strings.HasPrefix(l.URL, "https://") {
			t.Errorf("peek link %q", l.URL)
		}
	}
}

package cli

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/desktop"
	"github.com/ashvinbhat/ox/internal/drover"
	"github.com/ashvinbhat/ox/internal/web"
)

// One count everywhere: ox asks, the brief, ox now, Today and the side
// list say the same number, from the one needs list. A thread that ended
// on a stop kind is a card; one that ended on plain words, or pointed at
// a card already open, is a quiet row out of the count; a chat waiting on
// his Allow counts once. ox now lists no thread twice.
func TestOneCountEverywhere(t *testing.T) {
	oxHome, dir := t.TempDir(), t.TempDir()
	now := time.Now()
	asked := now.Add(-2 * time.Hour)
	ms := func(at time.Time) float64 { return float64(at.UnixMilli()) }
	waiting := func(id, title, q string) desktop.Session {
		return desktop.Session{ID: id, Title: title, CreatedMs: ms(asked.Add(-time.Hour)), LastActiveMs: ms(asked),
			Summary: &desktop.Summary{Status: "blocked", NeedsAction: q}}
	}
	writeSessions(t, dir, []desktop.Session{
		waiting("local_kind", "Sync fix", "- **Call:** keep the pages he only follows?"),
		waiting("local_plain", "Tech talk deck", "What do you want to work on?"),
		waiting("local_ptr", "Code review", "Reply go on card c1 on Today"),
		{ID: "local_work", Title: "Fix CI", CreatedMs: ms(asked), LastActiveMs: ms(now.Add(-time.Minute)), Summary: &desktop.Summary{Status: "working"}},
	})
	raised, err := cards.Add(oxHome, cards.Card{Kind: cards.Fact, Question: "Which org gets the deck?"}, asked)
	if err != nil || raised.ID != "c1" {
		t.Fatalf("raise c1: %v %+v", err, raised)
	}
	store := drover.NewStore(oxHome)
	chat, err := store.Create("Run the tests", nil, "", asked)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Update(chat.ID, asked, func(m *drover.Meta) { m.State = drover.StatePermit }); err != nil {
		t.Fatal(err)
	}

	sessions, _ := desktop.List(dir, false)
	threads := threadsFrom(sessions, nil, nil, now)
	q, l := collectAsks(oxHome, threads, nil, nil, now, false)
	const want = 3 // c1, the Call from local_kind, the chat's Allow
	if len(q.Waiting) != want || l.Count() != want {
		t.Fatalf("ox asks waits on %d, the needs list counts %d, want %d: %+v", len(q.Waiting), l.Count(), want, q.Waiting)
	}
	var quiet []string
	for _, r := range l.Quiet {
		quiet = append(quiet, r.ID+"→"+r.Card)
	}
	slices.Sort(quiet)
	if !slices.Equal(quiet, []string{"local_plain→", "local_ptr→c1"}) {
		t.Errorf("quiet rows = %v", quiet)
	}

	brief := renderBrief(nowView{At: now, Asks: &q})
	if !strings.Contains(brief, "Waiting on you (3):") {
		t.Errorf("the brief:\n%s", brief)
	}
	var full bytes.Buffer
	renderFull(&full, nowView{At: now, Threads: threads, Asks: &q, Quiet: quietRows(l, threads)})
	out := full.String()
	if !strings.Contains(out, "Waiting on you (3)") || strings.Contains(out, "NEEDS YOU") || !strings.Contains(out, "QUIET") ||
		strings.Count(out, "Tech talk deck") != 1 || strings.Count(out, "Sync fix") != 1 {
		t.Errorf("ox now:\n%s", out)
	}

	in := todayInputs(oxHome, dir, now)
	metas, _ := store.List()
	for _, m := range metas {
		evs, _ := store.Events(m.ID)
		in.Chats = append(in.Chats, drover.Summarize(m, evs))
	}
	td := web.BuildToday(in, "", now)
	if td.Count != want || web.BuildSide(td, in.Tracks).Count != want {
		t.Errorf("Today counts %d, the side list %d, want %d", td.Count, web.BuildSide(td, in.Tracks).Count, want)
	}
	if len(td.Quiet) != 2 {
		t.Errorf("Today's quiet rows = %+v", td.Quiet)
	}
	for _, r := range td.Runs {
		if r.ID == "thread:local_kind" || r.ID == "thread:local_plain" || r.ID == "thread:local_ptr" {
			t.Errorf("a thread the list holds is a run row too: %+v", r)
		}
		if strings.Contains(r.State, "your turn") || strings.Contains(r.State, "your card") {
			t.Errorf("a run row claims his turn: %+v", r)
		}
	}
}

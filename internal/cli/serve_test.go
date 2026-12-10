package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/asks"
	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/desktop"
	"github.com/ashvinbhat/ox/internal/engine"
	"github.com/ashvinbhat/ox/internal/stops"
	"github.com/ashvinbhat/ox/internal/web"
)

// todayInputs reads the desktop threads and the PR cache it's pointed at,
// never GitHub, and brings the cards in line with what waits on him.
func TestTodayInputsFromThreadsAndCache(t *testing.T) {
	oxHome, dir := t.TempDir(), t.TempDir()
	now := time.Now()
	ms := func(at time.Time) float64 { return float64(at.UnixMilli()) }
	sessions := []desktop.Session{
		{ID: "local_ask", Title: "Weekly release", CreatedMs: ms(now.Add(-2 * time.Hour)), LastActiveMs: ms(now.Add(-time.Hour)),
			Summary: &desktop.Summary{Status: "blocked", NeedsAction: "Send: post the note in #releases?"},
			PRs:     []desktop.PR{{Repo: "CBX1/backend", Number: 7300, URL: "https://github.com/CBX1/backend/pull/7300", State: "OPEN", Own: true}}},
		{ID: "local_work", Title: "Telegram stops", CreatedMs: ms(now.Add(-time.Hour)), LastActiveMs: ms(now.Add(-time.Minute))},
	}
	for _, s := range sessions {
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "acct", "org", s.ID+".json")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	prs := []asks.PR{{Repo: "CBX1/backend", Number: 7300, Title: "Segment export", Checks: asks.ChecksFailing}}
	if err := asks.SavePRs(oxHome, prs, asks.Merged{}, nil, now.Add(-5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(asks.Dir(oxHome), "prs.json"))

	in := todayInputs(oxHome, dir, now)

	var open []cards.Card
	for _, c := range in.Cards {
		if c.State == cards.Open {
			open = append(open, c)
		}
	}
	if len(open) != 1 || open[0].Source != cards.SourceAsk+"question:local_ask" || open[0].Kind != cards.Send || open[0].Thread != "local_ask" {
		t.Fatalf("cards = %+v, want the thread's Send", in.Cards)
	}
	if stored, _ := cards.Load(oxHome); len(stored) != 1 {
		t.Errorf("the card store holds %d cards, want the one", len(stored))
	}
	if len(in.Threads) != 2 {
		t.Fatalf("threads = %+v", in.Threads)
	}
	for _, th := range in.Threads {
		if th.ID == "local_ask" && (len(th.PRs) != 1 || th.PRs[0].URL != "https://github.com/CBX1/backend/pull/7300") {
			t.Errorf("thread PRs = %+v, want backend#7300 with its URL", th.PRs)
		}
		if th.ID == "local_work" && th.State != desktop.StateWorking {
			t.Errorf("local_work state = %s", th.State)
		}
	}
	if len(in.PRs) != 1 || len(in.Connections) == 0 {
		t.Errorf("PRs = %d, connections = %d", len(in.PRs), len(in.Connections))
	}
	after, _ := os.ReadFile(filepath.Join(asks.Dir(oxHome), "prs.json"))
	if string(before) != string(after) {
		t.Error("todayInputs rewrote the PR cache")
	}
}

// A thread whose question he dropped or snoozed gets no engine card, and
// Today still says its question was set aside. A thread whose PR ox's merged
// cache has isn't in review, whatever the app's file still says.
func TestTheEngineLeavesASetAsideQuestionAlone(t *testing.T) {
	oxHome, dir := t.TempDir(), t.TempDir()
	now := time.Now()
	asked := now.Add(-2 * time.Hour)
	ms := func(at time.Time) float64 { return float64(at.UnixMilli()) }
	waiting := func(id, title, q string) desktop.Session {
		return desktop.Session{ID: id, Title: title, CreatedMs: ms(asked.Add(-time.Hour)), LastActiveMs: ms(asked),
			Summary: &desktop.Summary{Status: "blocked", NeedsAction: q}}
	}
	writeSessions(t, dir, []desktop.Session{
		waiting("local_drop", "Tech talk deck", "Which deck goes out, the long one or the short one?"),
		waiting("local_snooze", "Code review", "Re-review now or after the fix?"),
		waiting("local_wait", "Sync fix", "Keep pages he only follows?"),
		{ID: "local_landed", Title: "Goals and runs", CreatedMs: ms(asked), LastActiveMs: ms(now.Add(-time.Minute)),
			Summary: &desktop.Summary{Status: "review_ready"},
			PRs:     []desktop.PR{{Repo: "ashvinbhat/ox", Number: 66, URL: "https://github.com/ashvinbhat/ox/pull/66", State: "OPEN", Own: true}}},
	})
	if err := asks.Act(oxHome, asks.DoDrop, []string{"question:local_drop"}, "", now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := asks.Act(oxHome, asks.DoSnooze, []string{"question:local_snooze"}, "", now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := asks.SavePRs(oxHome, nil, asks.Merged{At: map[string]time.Time{"ox#66": now.Add(-10 * time.Minute)}}, nil, now); err != nil {
		t.Fatal(err)
	}

	in := todayInputs(oxHome, dir, now)
	waits := threadWaits(in, nil)
	if len(waits) != 1 || waits[0].ID != "local_wait" || waits[0].Ask != "Keep pages he only follows?" {
		t.Fatalf("waits = %+v, want only the thread whose question he left waiting, with its question", waits)
	}
	if raise, _, _ := engine.ThreadCards(waits, in.Cards, stops.Parse("- Call: x\n")); len(raise) != 0 {
		t.Errorf("the engine raised %+v for a thread its ask card already stands for", raise)
	}
	for _, th := range in.Threads {
		if th.ID == "local_landed" && th.State != desktop.StateDone {
			t.Errorf("a thread whose PR merged is %s", th.State)
		}
	}
	rec := httptest.NewRecorder()
	web.New(func(time.Time) web.Inputs { return in }).Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7400/", nil))
	page := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("Today = %d", rec.Code)
	}
	for _, want := range []string{"Tech talk deck", "its question was set aside"} {
		if !strings.Contains(page, want) {
			t.Errorf("Today lacks %q", want)
		}
	}
	if strings.Contains(page, "PR in review") {
		t.Error("Today shows a merged PR in review")
	}
}

func writeSessions(t *testing.T, dir string, sessions []desktop.Session) {
	t.Helper()
	for _, s := range sessions {
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "acct", "org", s.ID+".json")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

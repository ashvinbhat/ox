package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/asks"
	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/desktop"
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

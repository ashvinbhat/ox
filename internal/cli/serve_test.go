package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/asks"
	"github.com/ashvinbhat/ox/internal/desktop"
)

// homeInputs reads the desktop threads and the PR cache it's pointed at, and
// never GitHub.
func TestHomeInputsFromThreadsAndCache(t *testing.T) {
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

	in := homeInputs(oxHome, dir, now)

	if len(in.Queue.Waiting) != 1 || in.Queue.Waiting[0].ID != "question:local_ask" {
		t.Fatalf("waiting = %+v, want the thread's question", in.Queue.Waiting)
	}
	if len(in.Queue.Fixes) != 1 || in.Queue.Fixes[0].ID != "fix:backend#7300" {
		t.Errorf("fixes = %+v, want the failing PR from the cache", in.Queue.Fixes)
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
	if len(in.PRs) != 1 || len(in.Stops) == 0 {
		t.Errorf("PRs = %d, stops = %d", len(in.PRs), len(in.Stops))
	}
	after, _ := os.ReadFile(filepath.Join(asks.Dir(oxHome), "prs.json"))
	if string(before) != string(after) {
		t.Error("homeInputs rewrote the PR cache")
	}
}

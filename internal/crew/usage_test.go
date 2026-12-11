package crew

import (
	"context"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/config"
	"github.com/ashvinbhat/ox/internal/usage"
)

func TestClaudeRunKeepsItsPlansReadingAndCost(t *testing.T) {
	repo := newRepo(t)
	bin, _ := fake(t, "claude-done.jsonl", "README.md")
	a, _ := NewAgent("claude", Options{Bin: bin})
	use := usage.Store{Dir: filepath.Join(t.TempDir(), "usage")}
	e, err := Execute(context.Background(), Job{
		Store: Store{Dir: filepath.Join(t.TempDir(), "runs")}, Agent: a, Policy: PolicyFrom(config.CrewConfig{}),
		Brief: Brief{Goal: "Add a line", Repo: repo}, Usage: use,
	})
	if err != nil {
		t.Fatal(err)
	}

	// claude-done.jsonl is a live run's stream: one rate_limit_event, then
	// a result costing $0.0996.
	f, err := use.Load()
	if err != nil {
		t.Fatal(err)
	}
	five, ok5 := f.Window(usage.Claude, "five_hour")
	week, ok7 := f.Window(usage.Claude, "seven_day")
	if !ok5 || five.Used != 0.66 || !five.Resets.Equal(time.Unix(1796218200, 0)) || !ok7 || week.Used != 0.43 {
		t.Errorf("windows = %+v, want five_hour 66%% and seven_day 43%% from the stream", f.Windows)
	}
	const cost = 0.09960719999999998
	evs, _ := e.Events()
	var priced []float64
	for _, ev := range evs {
		if ev.Cost != 0 {
			priced = append(priced, ev.Cost)
			if ev.Kind != KindDone {
				t.Errorf("a %s event carries the cost, want the turn's done line", ev.Kind)
			}
		}
	}
	if len(priced) != 1 || math.Abs(priced[0]-cost) > 1e-12 {
		t.Errorf("costs on the run's events = %v, want the one turn's %v", priced, cost)
	}
	spends := f.On(usage.Day(time.Now()))
	if len(spends) != 1 || spends[0].Kind != usage.KindRun || spends[0].ID != e.ID || math.Abs(spends[0].USD-cost) > 1e-12 {
		t.Errorf("today's spends = %+v, want run %s at %v", spends, e.ID, cost)
	}
}

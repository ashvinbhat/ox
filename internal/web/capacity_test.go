package web

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/crew"
	"github.com/ashvinbhat/ox/internal/drover"
	"github.com/ashvinbhat/ox/internal/goals"
	"github.com/ashvinbhat/ox/internal/usage"
)

// claude is one Claude window read at seen, resetting at resets.
func claude(name string, used float64, resets, seen time.Time) usage.Window {
	return usage.Window{Plan: usage.Claude, Name: name, Used: used, Resets: resets, Seen: seen}
}

func capOf(ws ...usage.Window) *capView {
	return capacityOf(Inputs{Usage: usage.File{Windows: ws}}, now)
}

func TestCapacityLineSaysWhenAnOldReadingWasTaken(t *testing.T) {
	at21 := now.Add(5 * time.Hour)
	for _, tc := range []struct {
		seen time.Time
		want string
	}{
		{now.Add(-2 * time.Minute), "Claude 5-hour window 29% used, resets 21:00"},
		{now.Add(-45 * time.Minute), "Claude 5-hour window 29% used, resets 21:00, as of 15:15"},
		{now.Add(-26 * time.Hour), "Claude 5-hour window 29% used, resets 21:00, as of Tue 14:00"},
	} {
		if got := capOf(claude("five_hour", 0.29, at21, tc.seen)).Line; got != tc.want {
			t.Errorf("read at %s: line = %q, want %q", tc.seen.Format("Mon 15:04"), got, tc.want)
		}
	}
	// Read together, two windows on the line say when once; one in the
	// fold says it on its own row.
	week := now.Add(48 * time.Hour)
	v := capOf(claude("five_hour", 0.84, at21, now.Add(-35*time.Minute)), claude("seven_day", 0.81, week, now.Add(-35*time.Minute)), claude("overage", 0.5, week, now.Add(-2*time.Hour)))
	if v.Line != "Claude 5-hour window 84% used, resets 21:00 · Claude 7-day window 81% used, resets Fri 16:00, as of 15:25" {
		t.Errorf("line = %q, want one as of at its end", v.Line)
	}
	if len(v.Rows) != 1 || v.Rows[0].Text != "Claude overage 50% used, resets Fri 16:00, as of 14:00" {
		t.Errorf("fold = %+v, want the overage row with its own as of", v.Rows)
	}
	// A reading from before the window reset says nothing of it now.
	v = capOf(claude("five_hour", 0.95, now.Add(-time.Hour), now.Add(-2*time.Hour)))
	if v.Line != "Claude 5-hour window reset at 15:00, no reading since" || v.Amber {
		t.Errorf("after the reset: %+v, want the reset said and no amber", v)
	}
}

func TestCapacityLineTurnsAmberAt80Percent(t *testing.T) {
	resets, seen := now.Add(5*time.Hour), now.Add(-time.Minute)
	if v := capOf(claude("five_hour", 0.79, resets, seen)); v.Amber {
		t.Errorf("79%% is amber: %+v", v)
	}
	if v := capOf(claude("five_hour", 0.80, resets, seen)); !v.Amber || v.Line != "Claude 5-hour window 80% used, resets 21:00" {
		t.Errorf("80%% = %+v, want amber", v)
	}
	// A nearly full 7-day window joins the line it turns amber.
	week := now.Add(48 * time.Hour)
	v := capOf(claude("five_hour", 0.30, resets, seen), claude("seven_day", 0.85, week, seen))
	if !v.Amber || v.Line != "Claude 5-hour window 30% used, resets 21:00 · Claude 7-day window 85% used, resets Fri 16:00" || len(v.Rows) != 0 {
		t.Errorf("7-day at 85%% = %+v, want it on the amber line", v)
	}
	// Under 80% it waits in the fold, and Claude's overage window always
	// does: what it means on his seat isn't known.
	v = capOf(claude("five_hour", 0.30, resets, seen), claude("overage", 0.93, now.AddDate(0, 0, 30), seen), claude("seven_day", 0.26, week, seen))
	if v.Amber || v.Line != "Claude 5-hour window 30% used, resets 21:00" {
		t.Errorf("line = %+v, want 5-hour only and not amber", v)
	}
	var rows []string
	for _, r := range v.Rows {
		rows = append(rows, r.Text)
		if strings.Contains(r.Text, "overage") != r.Amber {
			t.Errorf("row %+v: only the 93%% overage row is amber", r)
		}
	}
	if len(rows) != 2 || rows[0] != "Claude 7-day window 26% used, resets Fri 16:00" || !strings.HasPrefix(rows[1], "Claude overage 93% used, resets ") {
		t.Errorf("fold rows = %q", rows)
	}
}

// The capacity line never asks him anything: however full, it's no card,
// no row waiting on him, and out of the count.
func TestCapacityRaisesNoCard(t *testing.T) {
	full := usage.File{Windows: []usage.Window{claude("five_hour", 1, now.Add(time.Hour), now)}}
	in := fixture()
	before := BuildToday(in, "", now)
	in.Usage = full
	td := BuildToday(in, "", now)
	if td.Capacity == nil || !td.Capacity.Amber {
		t.Fatalf("capacity = %+v, want the amber line", td.Capacity)
	}
	if td.Count != before.Count || !slices.Equal(cardIDs(td), cardIDs(before)) {
		t.Errorf("a full window changed what waits on him: %v (%d), want %v (%d)", cardIDs(td), td.Count, cardIDs(before), before.Count)
	}

	td = BuildToday(Inputs{Usage: full}, "", now)
	if td.Move != nil || len(td.Also) != 0 || td.Count != 0 {
		t.Errorf("with nothing else, Today = move %+v, also %d, count %d: want nothing waiting", td.Move, len(td.Also), td.Count)
	}
	page := get(t, newServerHandler(Inputs{Usage: full}), "/").Body.String()
	if !strings.Contains(page, `class="fold cap amber"`) || !strings.Contains(page, "Claude 5-hour window 100% used") || !strings.Contains(page, "Nothing waits on you") || !strings.Contains(page, "0 waiting on you") {
		t.Error("Today doesn't show the amber line over nothing waiting")
	}
	// A track's page leaves it to Today.
	if td := BuildToday(fixture(), "oncall", now); td.Capacity != nil {
		t.Errorf("a track's page has the capacity line: %+v", td.Capacity)
	}
}

func TestCapacityFoldsTodaysCostByRunAndChat(t *testing.T) {
	chat := "20261202-150000-abc123"
	in := Inputs{
		Goals: []goals.Goal{{ID: "g1", Runs: []goals.Run{{ID: "g1-1", Title: "Rename the column", Crew: "cr-build", Checks: []goals.Check{{Agent: "claude", Crew: "cr-check"}}}}}},
		Crew:  []CrewRun{{ID: "r9", Goal: "Sweep worktrees"}},
		Chats: []drover.Summary{{Meta: drover.Meta{ID: chat, Title: "Plan the week"}}},
		Usage: usage.File{Spends: []usage.Spend{
			{Day: usage.Day(now), Kind: usage.KindRun, ID: "cr-build", USD: 0.50},
			{Day: usage.Day(now), Kind: usage.KindRun, ID: "cr-check", USD: 0.25},
			{Day: usage.Day(now), Kind: usage.KindRun, ID: "r9", USD: 0.10},
			{Day: usage.Day(now), Kind: usage.KindChat, ID: chat, USD: 0.30},
			{Day: usage.Day(now.AddDate(0, 0, -1)), Kind: usage.KindRun, ID: "r9", USD: 5},
		}},
	}
	v := capacityOf(in, now)
	want := []costRow{
		{Name: "Run: Rename the column", URL: "/runs/g1-1", USD: "$0.75"},
		{Name: "Chat: Plan the week", URL: "/chats/" + chat, USD: "$0.30"},
		{Name: "Run: Sweep worktrees", URL: "/runs/r9", USD: "$0.10"},
	}
	if v == nil || !slices.Equal(v.Costs, want) || v.Total != "$1.15" || v.Line != "No capacity reading yet" {
		t.Errorf("capacity = %+v, want costs %+v totalling $1.15", v, want)
	}
	if v := capacityOf(Inputs{}, now); v != nil {
		t.Errorf("no readings and no cost: %+v, want no line", v)
	}
}

// Each run's page says what it cost: its turns, its checks and its chat.
func TestRunPageShowsWhatItCost(t *testing.T) {
	home := t.TempDir()
	writeRun := func(id, agent string, costs ...float64) {
		t.Helper()
		dir := filepath.Join(home, "runs", id)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		info, _ := json.Marshal(crew.Info{ID: id, Agent: agent, Started: now})
		_ = os.WriteFile(filepath.Join(dir, "run.json"), info, 0o600)
		var log []byte
		for _, c := range costs {
			b, _ := json.Marshal(crew.Event{Time: now, Kind: crew.KindDone, Text: "finished", Cost: c})
			log = append(append(log, b...), '\n')
		}
		_ = os.WriteFile(filepath.Join(dir, "events.jsonl"), log, 0o600)
	}
	writeRun("cr-build", "claude", 0.35, 0.10)
	writeRun("cr-check", "codex", 0)
	writeRun("r9", "codex", 0)
	in := Inputs{
		Goals: []goals.Goal{{ID: "g1", Title: "Rename", Runs: []goals.Run{{ID: "g1-1", N: 1, Title: "Rename the column", Agent: "claude", Crew: "cr-build",
			Checks: []goals.Check{{Agent: "codex", Crew: "cr-check"}}}}}},
		Crew: []CrewRun{{ID: "cr-build", Goal: "Rename the column", Agent: "claude", State: "done", Started: now}, {ID: "r9", Goal: "Sweep", Agent: "codex", State: "done", Started: now}},
	}
	s, _ := newServer(in)
	s.OxHome = home
	h := s.Handler()
	for path, want := range map[string]string{
		"/runs/cr-build": "<dt>Cost</dt><dd>$0.45</dd>",
		"/runs/r9":       "<dt>Cost</dt><dd>Codex prints no cost</dd>",
		"/runs/g1-1":     "Cost: $0.45, plus Codex turns, which print no cost",
	} {
		if page := get(t, h, path).Body.String(); !strings.Contains(page, want) {
			t.Errorf("%s doesn't say %q", path, want)
		}
	}
}

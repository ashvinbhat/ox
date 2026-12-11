package usage

import (
	"encoding/json"
	"math"
	"testing"
	"time"
)

// Two rate_limit_event lines as claude 2.1.291 printed them on his Team
// seat: an ordinary one, about the five_hour window, and a warning about
// the overage window, which carries its own utilization.
const (
	allowedLine = `{"status":"allowed","resetsAt":1796218200,"rateLimitType":"five_hour","overageStatus":"allowed","overageResetsAt":1798761600,"isUsingOverage":false,"unifiedWindows":{"five_hour":{"utilization":0.66,"resetsAt":1796218200},"seven_day":{"utilization":0.43,"resetsAt":1796565600}}}`
	warningLine = `{"status":"allowed_warning","resetsAt":1798761600,"rateLimitType":"overage","utilization":0.76,"isUsingOverage":false,"surpassedThreshold":0.75,"unifiedWindows":{"five_hour":{"utilization":0.22,"resetsAt":1796647200},"seven_day":{"utilization":0.26,"resetsAt":1797170400}}}`
)

func TestClaudeWindowsReadsEachWindowByClaudesName(t *testing.T) {
	now := time.Date(2026, 12, 11, 14, 0, 0, 0, time.UTC)
	got := ClaudeWindows(json.RawMessage(allowedLine), now)
	want := []Window{
		{Plan: Claude, Name: "five_hour", Used: 0.66, Resets: time.Unix(1796218200, 0), Seen: now},
		{Plan: Claude, Name: "seven_day", Used: 0.43, Resets: time.Unix(1796565600, 0), Seen: now},
	}
	if !sameWindows(got, want) {
		t.Errorf("allowed line = %+v, want %+v", got, want)
	}
	got = ClaudeWindows(json.RawMessage(warningLine), now)
	want = []Window{
		{Plan: Claude, Name: "five_hour", Used: 0.22, Resets: time.Unix(1796647200, 0), Seen: now},
		{Plan: Claude, Name: "overage", Used: 0.76, Resets: time.Unix(1798761600, 0), Seen: now},
		{Plan: Claude, Name: "seven_day", Used: 0.26, Resets: time.Unix(1797170400, 0), Seen: now},
	}
	if !sameWindows(got, want) {
		t.Errorf("warning line = %+v, want %+v", got, want)
	}
	if got := ClaudeWindows(json.RawMessage(`not json`), now); got != nil {
		t.Errorf("a line that doesn't read = %+v, want none", got)
	}
}

func sameWindows(a, b []Window) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Plan != b[i].Plan || a[i].Name != b[i].Name || a[i].Used != b[i].Used || !a[i].Resets.Equal(b[i].Resets) || !a[i].Seen.Equal(b[i].Seen) {
			return false
		}
	}
	return true
}

func TestSeenKeepsEachWindowsLatestReading(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	t1 := time.Date(2026, 12, 11, 14, 0, 0, 0, time.UTC)
	five := func(used float64, at time.Time) []Window {
		return []Window{{Plan: Claude, Name: "five_hour", Used: used, Seen: at}}
	}
	if err := s.Seen(five(0.30, t1), t1); err != nil {
		t.Fatal(err)
	}
	_ = s.Seen(five(0.45, t1.Add(time.Minute)), t1.Add(time.Minute))
	// A process that read an older line reports it late: it's not kept.
	_ = s.Seen(five(0.20, t1.Add(-time.Minute)), t1.Add(2*time.Minute))
	_ = s.Seen([]Window{{Plan: Claude, Name: "seven_day", Used: 0.5, Seen: t1}}, t1)
	f, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if w, ok := f.Window(Claude, "five_hour"); !ok || w.Used != 0.45 || !w.Seen.Equal(t1.Add(time.Minute)) {
		t.Errorf("five_hour = %+v, want the 45%% reading at %s", w, t1.Add(time.Minute))
	}
	if w, ok := f.Window(Claude, "seven_day"); !ok || w.Used != 0.5 {
		t.Errorf("seven_day = %+v, want kept beside five_hour", w)
	}
}

// result is a Claude result line: the process's running total, the
// turn's own output tokens and the running total's.
func result(session string, total float64, out, allOut int, apiMS float64) []byte {
	b, _ := json.Marshal(map[string]any{
		"type": "result", "subtype": "success", "session_id": session,
		"total_cost_usd": total, "duration_api_ms": apiMS,
		"usage":      map[string]any{"output_tokens": out},
		"modelUsage": map[string]any{"claude-opus-5-5": map[string]any{"outputTokens": allOut}},
	})
	return b
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestMeterCountsEachTurnOnce(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	start := time.Date(2026, 12, 11, 14, 0, 0, 0, time.Local)
	at := func(sec int) time.Time { return start.Add(time.Duration(sec) * time.Second) }

	// A chat's process: its running total rises by each turn's cost.
	chat := s.Meter(KindChat, "c1", start)
	if c, ok := chat.Result(result("s1", 0.10, 100, 100, 3000), at(10)); !ok || !near(c, 0.10) {
		t.Errorf("first turn = %v %v, want 0.10", c, ok)
	}
	if c, ok := chat.Result(result("s1", 0.25, 80, 180, 5000), at(60)); !ok || !near(c, 0.15) {
		t.Errorf("second turn = %v %v, want the rise, 0.15", c, ok)
	}

	// After an idle close the chat resumes s1, and Claude carries the
	// session's cost over: the total holds 180 output tokens from before
	// and 31 of this turn's. Probe on claude 2.1.291: 0.0177 then 0.0204.
	resumed := s.Meter(KindChat, "c1", at(3600))
	if c, ok := resumed.Result(result("s1", 0.2777, 31, 211, 6000), at(3700)); !ok || !near(c, 0.0277) {
		t.Errorf("carried-over turn = %v %v, want the rise since the session's last total, 0.0277", c, ok)
	}

	// Another resume that Claude didn't carry over: the total is the
	// turn's alone, though it's larger than the session's last.
	again := s.Meter(KindChat, "c1", at(7200))
	if c, ok := again.Result(result("s1", 0.40, 300, 300, 9000), at(7300)); !ok || !near(c, 0.40) {
		t.Errorf("fresh-total turn = %v %v, want all of it, 0.40", c, ok)
	}

	// A fork of a desktop thread ox never saw, carrying the thread's cost
	// over: more API time than the process lived. Its cost can't be known.
	fork := s.Meter(KindChat, "c2", at(0))
	if c, ok := fork.Result(result("s9", 12.5, 50, 90000, 900000), at(20)); ok {
		t.Errorf("a fork carrying a cost ox never saw = %v, want unknown", c)
	}

	// A crew run's turn.
	run := s.Meter(KindRun, "r1", at(0))
	if c, ok := run.Result(result("s3", 0.88, 1349, 1349, 100000), at(120)); !ok || !near(c, 0.88) {
		t.Errorf("run turn = %v %v, want 0.88", c, ok)
	}
	if _, ok := run.Result([]byte(`{"type":"assistant","message":{}}`), at(121)); ok {
		t.Error("a line that isn't a result priced a turn")
	}

	f, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	spends := map[string]float64{}
	for _, sp := range f.On(Day(start)) {
		spends[sp.Kind+":"+sp.ID] = sp.USD
	}
	if len(spends) != 2 || !near(spends["chat:c1"], 0.10+0.15+0.0277+0.40) || !near(spends["run:r1"], 0.88) {
		t.Errorf("today's spends = %v, want chat c1 0.6777 and run r1 0.88, nothing for the fork", spends)
	}
}

func TestMeterWithoutAStoreStillPrices(t *testing.T) {
	m := Store{}.Meter(KindRun, "r1", time.Now())
	if c, ok := m.Result(result("s1", 0.5, 10, 10, 100), time.Now()); !ok || !near(c, 0.5) {
		t.Errorf("turn = %v %v, want 0.5", c, ok)
	}
}

func TestOldDaysAndSessionsAreDropped(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	old := time.Date(2026, 10, 1, 12, 0, 0, 0, time.Local)
	_, _ = s.Meter(KindRun, "old", old).Result(result("s-old", 1, 1, 1, 1), old)
	now := old.AddDate(0, 0, keepDays+2)
	_, _ = s.Meter(KindRun, "new", now).Result(result("s-new", 2, 1, 1, 1), now)
	f, _ := s.Load()
	if len(f.Spends) != 1 || f.Spends[0].ID != "new" {
		t.Errorf("spends = %+v, want only today's", f.Spends)
	}
	if _, ok := f.Sessions["s-old"]; ok || len(f.Sessions) != 1 {
		t.Errorf("sessions = %+v, want the old one dropped", f.Sessions)
	}
}

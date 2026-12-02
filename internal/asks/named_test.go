package asks

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestNamedPRsReadsLinksFullAndBareRefs(t *testing.T) {
	text := "Merge [CBX1/backend#7320](https://github.com/CBX1/backend/pull/7320) and api-automation#960 now? " +
		"See https://github.com/ashvinbhat/ox/pull/61, not PR #12 or step 3#4. frontend#10694."
	var got []string
	for _, r := range NamedPRs(text) {
		got = append(got, r.Owner+"/"+r.Short())
	}
	want := []string{"CBX1/backend#7320", "ashvinbhat/ox#61", "/api-automation#960", "/frontend#10694"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("named = %v\nwant    %v", got, want)
	}
	if got := NamedPRs("keep the coded exception, or switch to IllegalStateException?"); len(got) != 0 {
		t.Errorf("a question with no PR names %v", got)
	}
}

// The #960 case: a thread asked "Should I merge api-automation#960 now?" on
// 23 Nov, a bot's PR, merged 11 minutes later. Nothing re-checked it, and it
// sat on top of home for 9 days.
func TestMergedNamedPRResolvesItsAsk(t *testing.T) {
	asked := time.Date(2026, 11, 23, 6, 4, 0, 0, time.UTC)
	now := asked.Add(9 * 24 * time.Hour)
	thread := Thread{ID: "local_960", Title: "API tests for CHANNEL137", Ask: "Merge: should I merge api-automation#960 now?", Since: asked}
	named := func(state string, at time.Time) map[string]PRStatus {
		return map[string]PRStatus{"api-automation#960": {Repo: "CBX1/api-automation", Number: 960, State: state, ClosedAt: at}}
	}
	cases := []struct {
		name     string
		in       Inputs
		resolved string
	}{
		{"merged after it was asked", Inputs{Named: named(StateMerged, asked.Add(11*time.Minute))}, "api-automation#960 merged"},
		{"closed after it was asked", Inputs{Named: named(StateClosed, asked.Add(time.Hour))}, "api-automation#960 closed"},
		{"his own PR, merged", Inputs{Merged: map[string]time.Time{"api-automation#960": asked.Add(time.Hour)}}, "api-automation#960 merged"},
		{"still open", Inputs{Named: named(StateOpen, time.Time{})}, ""},
		{"open among his PRs", Inputs{PRs: []PR{{Repo: "CBX1/api-automation", Number: 960}}, Named: named(StateMerged, asked.Add(time.Hour))}, ""},
		{"not fetched yet", Inputs{}, ""},
		{"merged before it was asked", Inputs{Named: named(StateMerged, asked.Add(-time.Hour))}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.in.Threads = []Thread{thread}
			q := Build(c.in, nil, now)
			if c.resolved == "" {
				if len(q.Waiting) != 1 || len(q.Resolved) != 0 {
					t.Fatalf("waiting %d, resolved %d; want the ask still waiting", len(q.Waiting), len(q.Resolved))
				}
				return
			}
			if len(q.Waiting) != 0 {
				t.Fatalf("waiting = %+v, want nothing", q.Waiting)
			}
			if len(q.Resolved) != 1 || q.Resolved[0].Resolved != c.resolved || q.Resolved[0].ID != "question:local_960" {
				t.Fatalf("resolved = %+v, want %q", q.Resolved, c.resolved)
			}
		})
	}
}

func TestAskNamingTwoPRsWaitsForBoth(t *testing.T) {
	asked := time.Date(2026, 11, 23, 6, 0, 0, 0, time.UTC)
	in := Inputs{
		Threads: []Thread{{ID: "local_a", Ask: "Merge backend#1 and frontend#2?", Since: asked}},
		Named:   map[string]PRStatus{"backend#1": {State: StateMerged, ClosedAt: asked.Add(time.Hour)}},
	}
	if q := Build(in, nil, asked.Add(2*time.Hour)); len(q.Waiting) != 1 {
		t.Fatalf("one of two merged: waiting = %d, want the ask", len(q.Waiting))
	}
	in.Named["frontend#2"] = PRStatus{State: StateMerged, ClosedAt: asked.Add(time.Hour)}
	q := Build(in, nil, asked.Add(2*time.Hour))
	if len(q.Resolved) != 1 || q.Resolved[0].Resolved != "backend#1 merged, frontend#2 merged" {
		t.Fatalf("resolved = %+v", q.Resolved)
	}
}

func TestReviewOfAMergedPRResolves(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	in := Inputs{
		Reviews: []Review{{Ref: "backend#7090", URL: "https://github.com/CBX1/backend/pull/7090", From: "e1sidy", Since: now.Add(-time.Hour)}},
		Named:   map[string]PRStatus{"backend#7090": {State: StateMerged, ClosedAt: now.Add(-2 * time.Hour)}},
	}
	q := Build(in, nil, now)
	if len(q.Waiting) != 0 || len(q.Resolved) != 1 || q.Resolved[0].Resolved != "backend#7090 merged" {
		t.Fatalf("waiting %+v, resolved %+v", q.Waiting, q.Resolved)
	}
}

func TestDroppedResolvedAskLeavesDoneToo(t *testing.T) {
	asked := time.Date(2026, 11, 23, 6, 0, 0, 0, time.UTC)
	in := Inputs{
		Threads: []Thread{{ID: "local_a", Ask: "Merge backend#1?", Since: asked}},
		Named:   map[string]PRStatus{"backend#1": {State: StateMerged, ClosedAt: asked.Add(time.Hour)}},
	}
	q := Build(in, map[string]time.Time{"question:local_a": asked.Add(2 * time.Hour)}, asked.Add(3*time.Hour))
	if len(q.Resolved) != 0 || q.Dropped != 1 {
		t.Fatalf("resolved %+v, dropped %d; a cleared ask is gone", q.Resolved, q.Dropped)
	}
}

func TestToFetchSkipsWhatTheCacheSettles(t *testing.T) {
	texts := []string{
		"Should I merge api-automation#960 now?",
		"ox#59 is open; backend#7178 merged; CBX1/dars#900 and frontend#1 closed; mystery#4?",
		"https://github.com/CBX1/backend/pull/7090",
	}
	repos := map[string]string{"api-automation": "CBX1/api-automation", "frontend": "CBX1/frontend", "backend": "CBX1/backend"}
	in := Inputs{
		PRs:    []PR{{Repo: "ashvinbhat/ox", Number: 59}},
		Merged: map[string]time.Time{"backend#7178": time.Now()},
		Named:  map[string]PRStatus{"frontend#1": {State: StateClosed}, "backend#7090": {State: StateOpen}},
	}
	var got []string
	for _, r := range ToFetch(texts, repos, in) {
		got = append(got, r.Owner+"/"+r.Short())
	}
	// mystery#4 has no known owner; an open named PR is fetched again.
	want := []string{"CBX1/api-automation#960", "CBX1/backend#7090", "CBX1/dars#900"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("to fetch = %v\nwant       %v", got, want)
	}
}

func TestParseNamedTakesMergeTime(t *testing.T) {
	s, err := parseNamed(`{"state":"MERGED","mergedAt":"2026-11-23T06:15:04Z","closedAt":"2026-11-23T06:15:05Z","title":"CB-21031","url":"https://github.com/CBX1/api-automation/pull/960"}`)
	if err != nil {
		t.Fatal(err)
	}
	if s.State != StateMerged || !s.ClosedAt.Equal(time.Date(2026, 11, 23, 6, 15, 4, 0, time.UTC)) {
		t.Errorf("status = %+v", s)
	}
}

func TestNamedRoundTripsTheCache(t *testing.T) {
	home := t.TempDir()
	named := map[string]PRStatus{"api-automation#960": {Repo: "CBX1/api-automation", Number: 960, State: StateMerged}}
	if err := SavePRs(home, nil, Merged{}, named, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := LoadNamed(home); !reflect.DeepEqual(got, named) {
		t.Errorf("named = %+v", got)
	}
}

func TestRepoOf(t *testing.T) {
	for in, want := range map[string]string{
		"git@github.com:CBX1/api-automation.git": "CBX1/api-automation",
		"https://github.com/ashvinbhat/ox":       "ashvinbhat/ox",
		"https://gitlab.com/x/y.git":             "",
		"git@github.com:CBX1/a/b.git":            "",
	} {
		if got := RepoOf(in); got != want {
			t.Errorf("RepoOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestActAndUndo(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	if err := Act(home, DoDrop, []string{"question:local_a"}, "already merged\nby hand", now); err != nil {
		t.Fatal(err)
	}
	if err := Act(home, DoSnooze, []string{"memory"}, "", now); err != nil {
		t.Fatal(err)
	}
	dropped, _ := LoadDropped(home)
	snoozed, _ := LoadSnoozed(home)
	if !dropped["question:local_a"].Equal(now) || !snoozed["memory"].Equal(now) {
		t.Fatalf("dropped %v, snoozed %v", dropped, snoozed)
	}
	log, _ := os.ReadFile(filepath.Join(home, "logs", "asks.jsonl"))
	if !strings.Contains(string(log), `"reason":"already merged by hand"`) {
		t.Errorf("log = %s, want the reason on one line", log)
	}

	if err := Act(home, DoUndrop, []string{"question:local_a"}, "", now); err != nil {
		t.Fatal(err)
	}
	if err := Act(home, DoUnsnooze, []string{"memory"}, "", now); err != nil {
		t.Fatal(err)
	}
	dropped, _ = LoadDropped(home)
	snoozed, _ = LoadSnoozed(home)
	if len(dropped) != 0 || len(snoozed) != 0 {
		t.Errorf("after undo: dropped %v, snoozed %v", dropped, snoozed)
	}
	if err := Act(home, "delete", []string{"memory"}, "", now); err == nil {
		t.Error("an unknown action is refused")
	}
}

func TestValidID(t *testing.T) {
	for id, want := range map[string]bool{
		"question:local_21372441-8616-4751-acbb-e0cb131c0a69": true,
		"review:backend#7090":    true,
		"merge:api-automation#9": true,
		"memory":                 true,
		"recap":                  true,
		"question:../../etc":     false,
		"review:backend":         false,
		"":                       false,
	} {
		if got := ValidID(id); got != want {
			t.Errorf("ValidID(%q) = %v, want %v", id, got, want)
		}
	}
}

package drover

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readHistory(t *testing.T, name string, sub bool) []HistoryTurn {
	t.Helper()
	l := &HistoryLog{Path: filepath.Join("testdata", name), Sub: sub}
	turns, changed, err := l.Read()
	if err != nil || !changed {
		t.Fatalf("Read = changed %v, %v", changed, err)
	}
	return turns
}

// Everything the harness adds stays off the page: reminders, hook output,
// tool results, skill text, task notifications, compaction summaries, side
// chains, thinking, api request blobs, and the task-list and wrap-up calls.
func TestHistoryStripsHarnessNoise(t *testing.T) {
	turns := readHistory(t, "thread-discussion.jsonl", false)
	var all strings.Builder
	for _, tr := range turns {
		all.WriteString(tr.Text + tr.Final + tr.Who + tr.Fold())
		for _, s := range tr.Steps {
			all.WriteString(s.Text + s.Tool + s.Detail)
		}
		for _, r := range tr.Reports {
			all.WriteString(r.Text)
		}
	}
	for _, noise := range []string{"system-reminder", "Linked sessions", "HOOK-BRIEF", "THINKING", "TOOL-RESULT", "PLAN-ITEM", "update plan", "SKILL-CONTENT",
		"WRAP-UP", "wrap up", "API-BLOB", "SIDE-EVENT", "side-sessions-event", "TASK-NOTIFICATION", "COMPACT-SUMMARY", "SIDECHAIN", "QUEUED-BY-SYSTEM", "command-name", "Request interrupted"} {
		if strings.Contains(all.String(), noise) {
			t.Errorf("%q reached a turn", noise)
		}
	}
	var opened []string
	for _, tr := range turns {
		opened = append(opened, string(tr.From)+":"+tr.Text)
	}
	want := []string{"you:Add a --since flag to ox journal", "report:", "message:Use the word chat in the UI.", "you:also update the README", "you:what about this screen?", "you:/recap"}
	if strings.Join(opened, "|") != strings.Join(want, "|") {
		t.Errorf("turns opened by\n %q\nwant\n %q", opened, want)
	}
}

// A turn shows his message and the last words of the reply; everything in
// between folds into one line that says how long it took and what it did.
func TestHistoryFoldsEachTurn(t *testing.T) {
	turns := readHistory(t, "thread-discussion.jsonl", false)
	first := turns[0]
	if first.ID != "u-0001" {
		t.Errorf("turn id = %q, want the opening entry's uuid", first.ID)
	}
	if first.Final != "**Done.** `ox journal --since 3d` now works.\n\n- Tests pass." {
		t.Errorf("final = %q", first.Final)
	}
	if got := first.Fold(); got != "Worked 4 min · ran 2 commands · edited 1 file" {
		t.Errorf("fold = %q", got)
	}
	var steps []string
	for _, s := range first.Steps {
		steps = append(steps, s.Text+s.Tool+" "+s.Detail)
	}
	if want := "Looking at how the journal reads its day files. |Bash go test ./internal/journal|Edit /repo/internal/journal/journal.go|Bash go test ./..."; strings.Join(steps, "|") != want {
		t.Errorf("steps = %q", strings.Join(steps, "|"))
	}
	if turns[1].Fold() != "" || turns[1].Final != "Journal docs landed in ox#7." {
		t.Errorf("a turn with nothing to fold = %q / %q", turns[1].Fold(), turns[1].Final)
	}
	if !turns[3].Stopped || turns[3].Final != "Changed the labels." {
		t.Errorf("the interrupted turn = %+v", turns[3])
	}
	if turns[4].Images != 1 {
		t.Errorf("images = %d", turns[4].Images)
	}
}

// A sub-thread's report arrives as a reminder with its first 400
// characters; History keeps who sent it and that it was cut.
func TestHistoryReadsSubThreadReports(t *testing.T) {
	turns := readHistory(t, "thread-discussion.jsonl", false)
	r := turns[1].Reports
	if len(r) != 1 {
		t.Fatalf("reports = %+v", r)
	}
	want := Report{Session: "local_sub1", Title: "Journal docs", Text: "Docs are updated in ox#7.\n\n**Stops:** none.", Cut: true}
	if r[0] != want {
		t.Errorf("report = %+v\nwant %+v", r[0], want)
	}
	if turns[2].Who != "ox - drover" {
		t.Errorf("message from %q", turns[2].Who)
	}
}

// A sub-thread's first message is the brief it was started with.
func TestHistorySubThreadOpensWithItsBrief(t *testing.T) {
	turns := readHistory(t, "thread-sub.jsonl", true)
	if len(turns) != 1 || turns[0].From != FromBrief || !strings.HasPrefix(turns[0].Text, "Background (from the session that started this one):") {
		t.Fatalf("turns = %+v", turns)
	}
	if !strings.HasSuffix(turns[0].Final, "two worked examples.") {
		t.Errorf("final = %q", turns[0].Final)
	}
	if plain := readHistory(t, "thread-sub.jsonl", false); plain[0].From != FromYou {
		t.Errorf("a thread he started opens with his words, got %s", plain[0].From)
	}
}

// The transcript grows while the thread works: each Read takes only what
// was added, a line cut mid-write waits for its end, and turns keep their
// ids.
func TestHistoryReadsTheGrowingFile(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("testdata", "thread-discussion.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "s.jsonl")
	// Cut inside the line of the second turn's opening.
	cut := strings.Index(string(src), `"uuid":"u-0002"`)
	if err := os.WriteFile(path, src[:cut], 0o600); err != nil {
		t.Fatal(err)
	}
	l := &HistoryLog{Path: path}
	turns, changed, err := l.Read()
	if err != nil || !changed || len(turns) != 1 {
		t.Fatalf("first read: %d turns, changed %v, %v", len(turns), changed, err)
	}
	if _, changed, _ := l.Read(); changed {
		t.Error("a read with nothing new says it changed")
	}
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.Write(src[cut:])
	f.Close()
	turns, changed, err = l.Read()
	if err != nil || !changed || len(turns) != 6 || turns[0].ID != "u-0001" || turns[1].ID != "u-0002" {
		t.Fatalf("after growing: %d turns, changed %v, %v", len(turns), changed, err)
	}
}

func TestFindTranscript(t *testing.T) {
	dir := t.TempDir()
	id := "11111111-2222-4333-8444-555555555555"
	p := filepath.Join(dir, "-Users-me-proj", id+".jsonl")
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	_ = os.WriteFile(p, nil, 0o600)
	if got, err := FindTranscript(dir, id); err != nil || got != p {
		t.Errorf("FindTranscript = %q, %v", got, err)
	}
	for _, bad := range []string{"../x", "*", "", "local_abc"} {
		if _, err := FindTranscript(dir, bad); err == nil {
			t.Errorf("FindTranscript(%q) found something", bad)
		}
	}
}

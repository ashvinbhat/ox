package stops

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestKindOfNeedsAKindFromTheList(t *testing.T) {
	list := Parse(defaultList)
	if len(list) != 6 {
		t.Fatalf("default list = %v, want 6 stops", list)
	}
	cases := map[string]string{
		"Send: post this reply in #backend?":     "Send",
		"  delete: remove the 3 stale branches?": "Delete",
		"Commit this?":                           "",
		"Should I merge: ox#45?":                 "",
		"Spend: $40 on a bigger runner?":         "",
		"Do: run aws sso login in Terminal?":     "Do",
	}
	for q, want := range cases {
		if got := KindOf(q, list); got != want {
			t.Errorf("KindOf(%q) = %q, want %q", q, got, want)
		}
	}
}

// Setup adds a stop the default gained to his list once: not when his
// list has it, and not again after he took it out.
func TestSetupAddsANewStopOnce(t *testing.T) {
	home := t.TempDir()
	if added, err := AddNew(home); err != nil || len(added) != 0 {
		t.Fatalf("no file yet: %v %v, want nothing: Install writes the default", added, err)
	}
	his := "- Send: anything that goes out as me.\n- Fact: what only I know.\n"
	if err := os.WriteFile(Path(home), []byte(his), 0o644); err != nil {
		t.Fatal(err)
	}
	added, err := AddNew(home)
	if err != nil || len(added) != 1 || added[0] != "Do" {
		t.Fatalf("added %v %v, want Do", added, err)
	}
	b, _ := os.ReadFile(Path(home))
	if !strings.HasPrefix(string(b), his) || strings.Count(string(b), "- Do: ") != 1 || KindOf("Do: sign in?", Parse(string(b))) != "Do" {
		t.Fatalf("his list after setup:\n%s", b)
	}
	if again, _ := AddNew(home); len(again) != 0 {
		t.Errorf("a second setup added %v", again)
	}
	if err := os.WriteFile(Path(home), []byte(his), 0o644); err != nil {
		t.Fatal(err)
	}
	if again, _ := AddNew(home); len(again) != 0 {
		t.Errorf("setup put back %v after he took it out", again)
	}

	has := t.TempDir()
	mine := "- Do: a login only I can do.\n"
	if err := os.WriteFile(Path(has), []byte(mine), 0o644); err != nil {
		t.Fatal(err)
	}
	if added, _ := AddNew(has); len(added) != 0 {
		t.Errorf("added %v to a list that has Do", added)
	}
	if b, _ := os.ReadFile(Path(has)); string(b) != mine {
		t.Errorf("his list changed:\n%s", b)
	}
}

func TestLoadUsesHisListElseTheDefault(t *testing.T) {
	home := t.TempDir()
	if list, _ := Load(home); len(list) != 6 {
		t.Fatalf("no file: %v, want the default", list)
	}
	if err := os.WriteFile(Path(home), []byte("- Spend: money over $20\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if list, _ := Load(home); len(list) != 1 || KindOf("Spend: a bigger runner?", list) != "Spend" {
		t.Fatalf("his list: %v", list)
	}
	if err := os.WriteFile(Path(home), []byte("nothing here\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if list, _ := Load(home); len(list) != 6 {
		t.Fatalf("a list naming no stop: %v, want the default", list)
	}
}

func TestInstallKeepsHisList(t *testing.T) {
	home := t.TempDir()
	if wrote, err := Install(home); !wrote || err != nil {
		t.Fatalf("first install: %v, %v", wrote, err)
	}
	if err := os.WriteFile(Path(home), []byte("- Spend: money\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if wrote, err := Install(home); wrote || err != nil {
		t.Fatalf("second install: %v, %v", wrote, err)
	}
	if b, _ := os.ReadFile(Path(home)); string(b) != "- Spend: money\n" {
		t.Fatalf("his list was overwritten: %q", b)
	}
}

func TestSinceReadsTheLogFromATime(t *testing.T) {
	home := t.TempDir()
	day := time.Date(2026, 11, 11, 0, 0, 0, 0, time.Local)
	for i, at := range []time.Time{day.Add(-time.Hour), day.Add(time.Hour), day.Add(2 * time.Hour)} {
		if err := Record(home, Entry{At: at, Session: "s", Question: "q", Passed: i == 2}); err != nil {
			t.Fatal(err)
		}
	}
	got := Since(home, day)
	if len(got) != 2 || got[0].Passed || !got[1].Passed {
		t.Fatalf("Since = %+v, want today's two, oldest first", got)
	}
}

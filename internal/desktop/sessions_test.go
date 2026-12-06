package desktop

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestState(t *testing.T) {
	now := time.UnixMilli(1_793_000_000_000)
	ago := func(d time.Duration) float64 { return float64(now.Add(-d).UnixMilli()) }

	cases := []struct {
		name string
		s    Session
		want State
	}{
		{"open question", Session{LastActiveMs: ago(5 * time.Hour), Summary: &Summary{Status: "blocked", NeedsAction: "Is a move to GCP planned?"}}, StateNeedsYou},
		{"blocked without text", Session{LastActiveMs: ago(time.Minute), Summary: &Summary{Status: "blocked"}}, StateNeedsYou},
		{"interrupted", Session{LastActiveMs: ago(time.Minute), Interrupted: json.RawMessage(`{"at":1}`)}, StateNeedsYou},
		{"turn running", Session{LastActiveMs: ago(2 * time.Minute)}, StateWorking},
		{"turn died", Session{LastActiveMs: ago(3 * time.Hour), Interrupted: json.RawMessage(`null`)}, StateStuck},
		{"opened, never used", Session{CreatedMs: ago(20 * time.Hour), LastActiveMs: ago(20 * time.Hour)}, StateDone},
		{"first turn running", Session{CreatedMs: ago(3 * time.Minute), LastActiveMs: ago(2 * time.Minute)}, StateWorking},
		{"first turn died", Session{CreatedMs: ago(3 * time.Hour), LastActiveMs: ago(3*time.Hour - time.Minute)}, StateStuck},
		{"open PR", Session{LastActiveMs: ago(time.Hour), Summary: &Summary{Status: "completed"}, PRs: []PR{{Number: 9670, State: "OPEN", Own: true}}}, StateInReview},
		{"review ready, PR open", Session{LastActiveMs: ago(time.Hour), Summary: &Summary{Status: "review_ready"}, PRs: []PR{{Number: 50, State: "OPEN", Own: true}}}, StateInReview},
		{"review ready, no PR", Session{LastActiveMs: ago(time.Hour), Summary: &Summary{Status: "review_ready"}}, StateDone},
		{"review ready, PRs landed", Session{LastActiveMs: ago(time.Hour), Summary: &Summary{Status: "review_ready"}, PRs: []PR{{Number: 48, State: "MERGED", Own: true}}}, StateDone},
		{"points at another's open PR", Session{LastActiveMs: ago(time.Hour), Summary: &Summary{Status: "review_ready"}, PRs: []PR{{Number: 10263, State: "OPEN"}}}, StateDone},
		{"merged PR", Session{LastActiveMs: ago(time.Hour), Summary: &Summary{Status: "completed"}, PRs: []PR{{Number: 2195, State: "MERGED"}}}, StateDone},
		{"finished, no PR", Session{LastActiveMs: ago(time.Hour), Summary: &Summary{Status: "completed"}}, StateDone},
	}
	for _, c := range cases {
		if got := c.s.State(now); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestUnusedSideChatIsDone(t *testing.T) {
	var s Session
	body := `{"sessionId":"local_s","title":"Side chat","createdAt":1793707920703,"lastActivityAt":1793707920703,"interruptedAwaitingPerson":null,"btwLoweredFrom":"xhigh","turnBoxDeclared":true}`
	if err := json.Unmarshal([]byte(body), &s); err != nil {
		t.Fatal(err)
	}
	if got := s.State(time.UnixMilli(1_793_800_000_000)); got != StateDone {
		t.Errorf("side chat opened and never used: got %q, want %q", got, StateDone)
	}
}

func TestArchivable(t *testing.T) {
	now := time.UnixMilli(1_793_000_000_000)
	done := Session{Summary: &Summary{Status: "completed"}}
	done.LastActiveMs = float64(now.Add(-72 * time.Hour).UnixMilli())
	if !done.Archivable(now) {
		t.Error("done thread idle 3 days should be archivable")
	}
	done.LastActiveMs = float64(now.Add(-time.Hour).UnixMilli())
	if done.Archivable(now) {
		t.Error("done thread idle 1 hour should not be archivable")
	}
	reviewing := Session{Summary: &Summary{Status: "completed"}, PRs: []PR{{Number: 10263, State: "OPEN"}}}
	reviewing.LastActiveMs = float64(now.Add(-72 * time.Hour).UnixMilli())
	if reviewing.State(now) != StateDone || reviewing.Archivable(now) {
		t.Error("a done thread pointing at an open PR should not be archivable")
	}
}

func TestListSkipsArchivedDeletedAndUnparseable(t *testing.T) {
	dir := t.TempDir()
	org := filepath.Join(dir, "acct", "org")
	if err := os.MkdirAll(org, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(org, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("local_a.json", `{"sessionId":"local_a","title":"older","lastActivityAt":100,"someNewField":{"x":1}}`)
	write("local_b.json", `{"sessionId":"local_b","title":"newer","lastActivityAt":200}`)
	write("local_c.json", `{"sessionId":"local_c","isArchived":true,"lastActivityAt":300}`)
	write("local_d.json", `{not json`)
	write("deleted_e.json", `{"sessionId":"deleted_e","lastActivityAt":400}`)

	got, err := List(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Title != "newer" || got[1].Title != "older" {
		t.Fatalf("got %+v, want [newer older]", got)
	}

	all, _ := List(dir, true)
	if len(all) != 3 {
		t.Fatalf("with archived: got %d threads, want 3", len(all))
	}

	none, err := List(filepath.Join(dir, "missing"), false)
	if err != nil || len(none) != 0 {
		t.Fatalf("missing dir: got %v, %v; want empty, nil", none, err)
	}
}

func TestByCLISessionFindsEarlierSessionIDs(t *testing.T) {
	sessions := []Session{
		{ID: "local_a", CLISessionID: "now-a"},
		{ID: "local_b", CLISessionID: "now-b", PriorCLIIDs: []string{"first-b", "second-b"}},
	}
	for id, want := range map[string]string{"now-a": "local_a", "second-b": "local_b", "gone": "", "": ""} {
		if got := ByCLISession(sessions, id); got != want {
			t.Errorf("ByCLISession(%q) = %q, want %q", id, got, want)
		}
	}
}

func TestParentIsTheThreadThatStartedIt(t *testing.T) {
	for body, want := range map[string]string{
		`{"sessionId":"local_s","spawnedFrom":{"sessionId":"local_ox","taskId":"task_1","sideSession":true}}`: "local_ox",
		`{"sessionId":"local_o"}`: "",
		`{"sessionId":"local_f","spawnedFrom":{"sessionId":"local_ox","sideSession":true,"userFork":true,"btw":true}}`: "",
		`{"sessionId":"local_u","spawnedFrom":{"sessionId":"local_ox","sideSession":true,"userFork":true}}`:            "",
		`{"sessionId":"local_b","spawnedFrom":{"sessionId":"local_ox","sideSession":true,"btw":true}}`:                 "",
	} {
		var s Session
		if err := json.Unmarshal([]byte(body), &s); err != nil {
			t.Fatal(err)
		}
		if got := s.Parent(); got != want {
			t.Errorf("%s: parent %q, want %q", s.ID, got, want)
		}
	}
}

func TestGroupsReadsTheSidebar(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "claude-code-sessions")
	if got := Groups(dir); len(got) != 0 {
		t.Fatalf("no config: %v", got)
	}
	cfg := `{"preferences":{"epitaxyPrefs":{"dframe-group-scopes":{"acct/org":{
		"groups":[{"id":"cg-1","name":"Onboarding","mode":"code"},{"id":"cg-2","name":"ox","mode":"code"}],
		"assignments":{"code:local_a":"cg-1","code:local_b":"cg-2","code:local_c":"cg-gone","cowork:x":"cg-1"}}}}}}`
	if err := os.WriteFile(filepath.Join(root, "claude_desktop_config.json"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	got := Groups(dir)
	want := map[string]string{"local_a": "Onboarding", "local_b": "ox"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Groups = %v, want %v", got, want)
	}
}

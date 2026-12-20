package harness

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// shipRepo is a git checkout whose origin is the GitHub repo url.
func shipRepo(t *testing.T, url string) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", url}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

// fakeShipGH puts a gh first on PATH that logs each call, answers pr view
// with $FAKE_GH_VIEW, gh api's files with $FAKE_GH_FILES and pr create with
// a URL, and passes the rest. HOME is a temp dir, with no clones.
func fakeShipGH(t *testing.T) (calls func() []string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("OX_HOME", filepath.Join(home, ".ox"))
	bin := t.TempDir()
	log := filepath.Join(t.TempDir(), "gh.log")
	script := `#!/bin/sh
printf '%s\n' "$1 $2 $3" >> "$FAKE_GH_LOG"
case "$1 $2" in
"pr view"*) printf '%s\n' "$FAKE_GH_VIEW" ;;
"api repos/"*) printf '%s\n' "$FAKE_GH_FILES" ;;
"pr create"*) echo "https://github.com/CBX1/backend/pull/9" ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_GH_LOG", log)
	return func() []string {
		b, _ := os.ReadFile(log)
		_ = os.Remove(log)
		return strings.Split(strings.TrimSpace(string(b)), "\n")
	}
}

func TestMarkReadyWaitsForTheAPIAutomationTest(t *testing.T) {
	calls := fakeShipGH(t)
	backend := shipRepo(t, "git@github.com:CBX1/backend.git")

	view := func(body string) {
		b, _ := json.Marshal(map[string]any{"url": "https://github.com/CBX1/backend/pull/9", "isDraft": true, "body": body})
		t.Setenv("FAKE_GH_VIEW", string(b))
	}
	t.Setenv("FAKE_GH_FILES", "modified application/src/main/java/ai/cbx1/Planner.java")

	view("## Summary\nFix the planner.\nAPI automation: not needed. Covered by PlannerApiTest.")
	msg, err := ghReady(backend)
	if err == nil || !strings.Contains(msg, "CBX1/backend#9 can't go ready") || !strings.Contains(msg, `has no "## API automation" section`) {
		t.Errorf("ghReady on a backend PR with only the old exception line = %q, %v", msg, err)
	}
	if got := strings.Join(calls(), "|"); got != "pr view --json|api repos/CBX1/backend/pulls/9/files --paginate" {
		t.Errorf("gh calls = %q, want only the reads", got)
	}

	view("API automation: https://github.com/CBX1/api-automation/pull/812")
	if msg, err := ghReady(backend); err == nil || !strings.Contains(msg, "CBX1/api-automation has been locked since 2026-12-19") {
		t.Errorf("ghReady on a backend PR linking the locked repo = %q, %v", msg, err)
	}
	calls()
	view("Fix the planner.")
	t.Setenv("FAKE_GH_FILES", "modified application/src/main/java/ai/cbx1/Planner.java\nadded api-automation/src/test/java/com/api/tests/PlannerApiTest.java")
	if msg, err := ghReady(backend); err != nil {
		t.Errorf("ghReady on a backend PR with its api test = %q, %v", msg, err)
	}
	if got := strings.Join(calls(), "|"); got != "pr view --json|api repos/CBX1/backend/pulls/9/files --paginate|pr ready |pr edit --add-label" {
		t.Errorf("gh calls = %q", got)
	}

	if _, err := CreatePR(backend, "CB-1: Fix", "Fix the planner.", false); err == nil || !strings.Contains(err.Error(), "A new CBX1/backend PR can't go ready") {
		t.Errorf("a ready backend PR with no test = %v", err)
	}
	if got := calls(); len(got) != 1 || got[0] != "" {
		t.Errorf("gh ran %q for a refused PR", got)
	}
	if url, err := CreatePR(backend, "CB-1: Fix", "Fix the planner.", true); err != nil || url == "" {
		t.Errorf("a backend draft = %q, %v", url, err)
	}
	ox := shipRepo(t, "git@github.com:ashvinbhat/ox.git")
	calls()
	if url, err := CreatePR(ox, "Fix", "Fix it.", false); err != nil || url == "" {
		t.Errorf("a ready ox PR = %q, %v", url, err)
	}
	if got := calls(); len(got) != 1 || got[0] != "pr create --title" {
		t.Errorf("gh calls for an ox PR = %q", got)
	}
}

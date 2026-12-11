package harness

import (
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
// with $FAKE_GH_BODY and pr create with a URL, and passes the rest.
func fakeShipGH(t *testing.T) (calls func() []string) {
	t.Helper()
	bin := t.TempDir()
	log := filepath.Join(t.TempDir(), "gh.log")
	script := `#!/bin/sh
printf '%s\n' "$1 $2 $3" >> "$FAKE_GH_LOG"
case "$1 $2" in
"pr view") printf '%s\n' "$FAKE_GH_BODY" ;;
"pr create") echo "https://github.com/CBX1/backend/pull/9" ;;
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

func TestMarkReadyWaitsForTheAPIAutomationLink(t *testing.T) {
	calls := fakeShipGH(t)
	backend := shipRepo(t, "git@github.com:CBX1/backend.git")

	t.Setenv("FAKE_GH_BODY", "## Summary\nFix the planner.")
	msg, err := ghReady(backend)
	if err == nil || !strings.Contains(msg, "CBX1/backend (the branch's PR) can't go ready") || !strings.Contains(msg, "API automation: not needed") {
		t.Errorf("ghReady on a backend PR with no link = %q, %v", msg, err)
	}
	if got := calls(); len(got) != 1 || got[0] != "pr view --json" {
		t.Errorf("gh calls = %q, want only the body read", got)
	}

	t.Setenv("FAKE_GH_BODY", "API automation: https://github.com/CBX1/api-automation/pull/812")
	if msg, err := ghReady(backend); err != nil {
		t.Errorf("ghReady on a linked backend PR = %q, %v", msg, err)
	}
	if got := strings.Join(calls(), "|"); got != "pr view --json|pr ready |pr edit --add-label" {
		t.Errorf("gh calls = %q", got)
	}

	if _, err := CreatePR(backend, "CB-1: Fix", "Fix the planner.", false); err == nil || !strings.Contains(err.Error(), "A new CBX1/backend PR can't go ready") {
		t.Errorf("a ready backend PR with no link = %v", err)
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

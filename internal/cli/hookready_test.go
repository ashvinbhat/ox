package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// readyRepo is a git checkout whose origin is the GitHub repo url.
func readyRepo(t *testing.T, url string) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", url}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

// fakeReadyGH puts a gh first on PATH that logs each call, answers pr view
// with $FAKE_GH_VIEW, pr view of a linked PR (state,body) with
// $FAKE_GH_LINKED, gh api's files of CBX1/backend#77 with
// $FAKE_GH_LINKED_FILES and of any other PR with $FAKE_GH_FILES, its tree
// of main with $FAKE_GH_TREE, and fails every call when $FAKE_GH_FAIL is set.
func fakeReadyGH(t *testing.T) (log string) {
	t.Helper()
	bin := t.TempDir()
	log = filepath.Join(t.TempDir(), "gh.log")
	script := `#!/bin/sh
printf '%s\n' "$*" >> "$FAKE_GH_LOG"
if [ -n "$FAKE_GH_FAIL" ]; then echo "$FAKE_GH_FAIL" >&2; exit 1; fi
case "$*" in
"pr view "*" state,body") printf '%s\n' "$FAKE_GH_LINKED" ;;
"pr view "*) printf '%s\n' "$FAKE_GH_VIEW" ;;
"api repos/"*"/git/trees/"*) printf '%s\n' "$FAKE_GH_TREE" ;;
"api repos/CBX1/backend/pulls/77/files "*) printf '%s\n' "$FAKE_GH_LINKED_FILES" ;;
"api repos/"*) printf '%s\n' "$FAKE_GH_FILES" ;;
*) echo "fake gh: $*" >&2; exit 2 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_GH_LOG", log)
	t.Setenv("FAKE_GH_FAIL", "")
	t.Setenv("GH_REPO", "")
	return log
}

func TestReadyHookSendsBackAReadyPRWithoutItsAPIAutomationTest(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("OX_HOME", filepath.Join(home, ".ox"))
	log := fakeReadyGH(t)
	backend := readyRepo(t, "git@github.com:CBX1/backend.git")
	ox := readyRepo(t, "git@github.com:ashvinbhat/ox.git")

	run := func(tool, cwd, command string) (int, string) {
		payload, _ := json.Marshal(map[string]any{"tool_name": tool, "cwd": cwd, "tool_input": map[string]string{"command": command}})
		var stderr bytes.Buffer
		code := readyHook(bytes.NewReader(payload), &stderr)
		return code, stderr.String()
	}
	calls := func() []string {
		b, _ := os.ReadFile(log)
		_ = os.Remove(log)
		if len(b) == 0 {
			return nil
		}
		return strings.Split(strings.TrimSpace(string(b)), "\n")
	}
	viewAt := func(url string, draft bool, body string) {
		b, _ := json.Marshal(map[string]any{"url": url, "isDraft": draft, "body": body})
		t.Setenv("FAKE_GH_VIEW", string(b))
	}
	view := func(draft bool, body string) { viewAt("https://github.com/CBX1/backend/pull/12", draft, body) }
	t.Setenv("FAKE_GH_FILES", "modified application/src/main/java/ai/cbx1/Planner.java")

	view(false, "## Summary\nFix the planner timeout.\nAPI automation: not needed. Covered by PlannerApiTest; integration tests: PlannerIT.\n")
	code, said := run("Bash", backend, "gh pr ready 12")
	if code != 2 || !strings.Contains(said, "CBX1/backend#12 can't go ready for review") || !strings.Contains(said, `has no "## API automation" section`) || !strings.Contains(said, `DARS calls it Blocking ("No api-automation test") and posts the author's name in #dev.`) {
		t.Errorf("a backend PR with only the old exception line: exit %d\n%s", code, said)
	}
	if got := calls(); len(got) != 2 || got[0] != "pr view 12 -R CBX1/backend --json url,isDraft,body" || !strings.HasPrefix(got[1], "api repos/CBX1/backend/pulls/12/files --paginate") {
		t.Errorf("gh calls = %q", got)
	}
	if code, said := run("Bash", ox, "cd "+backend+" && gh pr ready 12 && gh pr edit 12 --add-label ready-for-review"); code != 2 || !strings.Contains(said, "CBX1/backend#12") {
		t.Errorf("a cd into backend from ox: exit %d\n%s", code, said)
	}
	if got := calls(); len(got) != 2 {
		t.Errorf("one PR, two moves: gh ran %q, want one check", got)
	}

	view(false, "## API automation\nNot needed: pure refactor. The planner's retry loop moves into PlanStep; no result the suite can see changes.\n")
	if code, said := run("Bash", backend, "gh pr ready 12"); code != 0 || said != "" {
		t.Errorf("a backend PR with a refactor reason: exit %d\n%s", code, said)
	}
	calls()
	t.Setenv("FAKE_GH_TREE", "com/api/tests/PlannerApiTest.java")
	view(false, "## Addendum\n### API automation\nNot needed: covered by PlannerApiTest under backend api-automation/ on main; the results it asserts don't change.\n")
	if code, said := run("Bash", backend, "gh pr ready 12"); code != 0 || said != "" {
		t.Errorf("a backend PR covered by a test on main: exit %d\n%s", code, said)
	}
	if got := calls(); len(got) != 3 || got[2] != "api repos/CBX1/backend/git/trees/main:api-automation/src/test/java?recursive=1 --jq .tree[].path" {
		t.Errorf("gh calls for a covered reason with no clone = %q", got)
	}
	view(false, "## API automation\nNot needed: covered by PlannerMadeUpTest under backend api-automation/ on main; the results it asserts don't change.\n")
	if code, said := run("Bash", backend, "gh pr ready 12"); code != 2 || !strings.Contains(said, "aren't on CBX1/backend main under api-automation/src/test/java/: PlannerMadeUpTest") {
		t.Errorf("a backend PR covered by a made-up test: exit %d\n%s", code, said)
	}
	view(false, "## API automation\nTests to follow.\n")
	if code, said := run("Bash", backend, "gh pr ready 12"); code != 2 || !strings.Contains(said, "promises a test") {
		t.Errorf("a backend PR with tests to follow: exit %d\n%s", code, said)
	}
	calls()
	view(false, "## Testing\n- API automation: https://github.com/CBX1/api-automation/pull/812\n")
	if code, said := run("Bash", backend, "gh pr ready 12"); code != 2 || !strings.Contains(said, "it links CBX1/api-automation#812, but CBX1/api-automation has been locked since 2026-12-19") || !strings.Contains(said, "add the test under api-automation/ in this PR") {
		t.Errorf("a backend PR linking the locked repo: exit %d\n%s", code, said)
	}
	if got := calls(); len(got) != 2 {
		t.Errorf("gh calls for a link to the locked repo = %q, want only the PR's", got)
	}

	t.Setenv("FAKE_GH_FILES", "modified application/src/main/java/ai/cbx1/Planner.java\nadded api-automation/src/test/java/com/api/tests/PlannerApiTest.java")
	view(true, "## Summary\nFix the planner timeout.\n")
	if code, said := run("Bash", backend, "gh pr ready 12 && gh pr edit 12 --add-label ready-for-review"); code != 0 || said != "" {
		t.Errorf("a backend draft with its api test, readied then labelled: exit %d\n%s", code, said)
	}
	if got := calls(); len(got) != 2 {
		t.Errorf("a PR with its test, two moves: gh ran %q, want one check", got)
	}
	if code, said := run("Bash", backend, "gh pr edit 12 --add-label ready-for-review"); code != 2 || !strings.Contains(said, "it's a draft") {
		t.Errorf("the label on a backend draft with its test: exit %d\n%s", code, said)
	}
	calls()

	t.Setenv("FAKE_GH_FILES", "modified app/research/run.py")
	t.Setenv("FAKE_GH_LINKED", `{"state":"OPEN","body":"For https://github.com/CBX1/python-backend/pull/4"}`)
	t.Setenv("FAKE_GH_LINKED_FILES", "added api-automation/src/test/java/com/api/tests/ResearchRunTest.java")
	viewAt("https://github.com/CBX1/python-backend/pull/4", false, "API automation: https://github.com/CBX1/backend/pull/77\n")
	if code, said := run("Bash", ox, "gh pr ready 4 -R CBX1/python-backend"); code != 0 || said != "" {
		t.Errorf("a python-backend PR linking its backend test PR: exit %d\n%s", code, said)
	}
	if got := calls(); len(got) != 4 || got[2] != "pr view 77 -R CBX1/backend --json state,body" || !strings.HasPrefix(got[3], "api repos/CBX1/backend/pulls/77/files --paginate") {
		t.Errorf("gh calls for a backend link = %q", got)
	}
	t.Setenv("FAKE_GH_LINKED_FILES", "modified application/src/main/java/ai/cbx1/Research.java")
	if code, said := run("Bash", ox, "gh pr ready 4 -R CBX1/python-backend"); code != 2 || !strings.Contains(said, "CBX1/backend#77 adds or changes no test under api-automation/src/test/java/com/api/tests/") {
		t.Errorf("a python-backend PR linking a backend PR with no api test: exit %d\n%s", code, said)
	}
	calls()

	t.Setenv("FAKE_GH_FAIL", "error connecting to api.github.com")
	if code, said := run("Bash", backend, "gh pr ready 12"); code != 2 || !strings.Contains(said, "error connecting") {
		t.Errorf("gh failing on a backend PR: exit %d\n%s", code, said)
	}
	calls()
	for _, c := range []struct{ name, tool, cwd, command string }{
		{"an ox PR", "Bash", ox, "gh pr ready 80 && gh pr edit 80 --add-label ready-for-review"},
		{"a plain command", "Bash", backend, "ls -la"},
		{"a draft", "Bash", backend, "gh pr create --draft --title t --body b"},
		{"back to draft", "Bash", backend, "gh pr ready 12 --undo"},
		{"an unknown repo", "Bash", t.TempDir(), "gh pr ready 12"},
		{"another tool", "Read", backend, "gh pr ready 12"},
	} {
		if code, said := run(c.tool, c.cwd, c.command); code != 0 || said != "" {
			t.Errorf("%s: exit %d\n%s", c.name, code, said)
		}
	}
	if got := calls(); len(got) != 0 {
		t.Errorf("gh ran for commands that don't need it: %q", got)
	}

	t.Setenv("GH_REPO", "CBX1/python-backend")
	if code, said := run("Bash", ox, "gh pr create --title t --body 'Fix it'"); code != 2 || !strings.Contains(said, "A new CBX1/python-backend PR can't go ready for review") {
		t.Errorf("GH_REPO naming python-backend from an ox checkout: exit %d\n%s", code, said)
	}
	pyBackend := readyRepo(t, "git@github.com:CBX1/python-backend.git")
	gitIn := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", pyBackend}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	gitIn("commit", "-q", "--allow-empty", "-m", "base")
	gitIn("update-ref", "refs/remotes/origin/main", "HEAD")
	gitIn("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	if err := os.MkdirAll(filepath.Join(pyBackend, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pyBackend, "app", "run.py"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn("add", "-A")
	gitIn("commit", "-q", "-m", "fix")
	if code, said := run("Bash", pyBackend, "gh pr create --title t --body 'Fix it'"); code != 2 || !strings.Contains(said, "A new CBX1/python-backend PR can't go ready for review: its body links no CBX1/backend PR that adds its api-automation test") {
		t.Errorf("python-backend code opened ready with no link: exit %d\n%s", code, said)
	}
	t.Setenv("GH_REPO", "")
	if code, said := run("Bash", backend, "gh pr create --title t --body 'Fix it'"); code != 2 || !strings.Contains(said, "A new CBX1/backend PR can't go ready") {
		t.Errorf("a backend PR opened ready with no test: exit %d\n%s", code, said)
	}
	if code, said := run("Bash", ox, "gh pr create -R CBX1/dars --draft --label ready-for-review --title t"); code != 2 || !strings.Contains(said, "A new CBX1/dars draft") {
		t.Errorf("a dars draft opened with the label: exit %d\n%s", code, said)
	}
	if got := calls(); len(got) != 0 {
		t.Errorf("gh ran for a new PR: %q", got)
	}
	if code, said := run("Bash", backend, "gh pr ready 12 &&"); code != 2 || !strings.Contains(said, "couldn't parse") {
		t.Errorf("a ready command that doesn't parse: exit %d\n%s", code, said)
	}
	var stderr bytes.Buffer
	if code := readyHook(strings.NewReader("not json"), &stderr); code != 0 || stderr.Len() != 0 {
		t.Errorf("input that isn't JSON: exit %d %q", code, stderr.String())
	}
}

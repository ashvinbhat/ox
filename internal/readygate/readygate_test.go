package readygate

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestScopeIsTheReposAPIAutomationCalls(t *testing.T) {
	for repo, want := range map[string]Scope{
		"CBX1/backend":              In,
		"cbx1/python-backend":       In,
		"CBX1/hermes":               In,
		"CBX1/backend.git":          In,
		"CBX1/frontend":             IfServer,
		"ashvinbhat/ox":             Out,
		"CBX1/skills":               Out,
		"CBX1/dars":                 Out,
		"CBX1/infra-configurations": Out,
		"CBX1/api-automation":       Out,
		"someone/backend":           Out,
		"":                          Out,
	} {
		if got := ScopeOf(repo); got != want {
			t.Errorf("ScopeOf(%q) = %d, want %d", repo, got, want)
		}
	}
}

func TestServerIsTypescriptBackendCode(t *testing.T) {
	for _, c := range []struct {
		files []string
		want  string
	}{
		{[]string{"app/(app)/campaigns/page.tsx", "app/api/agentic/chat/route.ts"}, "app/api/agentic/chat/route.ts"},
		{[]string{"agentic/tools/search.ts"}, "agentic/tools/search.ts"},
		{[]string{"./instrumentation.ts"}, "instrumentation.ts"},
		{[]string{"app/(app)/campaigns/page.tsx", "components/ui/button.tsx", "lib/utils/app-host.ts", "messages/en.json"}, ""},
		{[]string{"app/apiary/page.tsx", "instrumentation.test.ts"}, ""},
		{nil, ""},
	} {
		if got := Server(c.files); got != c.want {
			t.Errorf("Server(%q) = %q, want %q", c.files, got, c.want)
		}
	}
}

func TestLinkedWantsTheTestsPRorTheExceptionNamingItsTests(t *testing.T) {
	for body, want := range map[string]bool{
		"## Testing\n- API automation: https://github.com/CBX1/api-automation/pull/812\n":                      true,
		"See HTTPS://GITHUB.COM/cbx1/API-AUTOMATION/pull/9 for the test.":                                      true,
		"## Testing\nAPI automation: not needed. Covered by CampaignApiTest; integration tests: CampaignIT.\n": true,
		"- **API automation:** not needed. Covered by SegmentApiTest#create.":                                  true,
		"> api automation: Not needed, covered by HermesIngestTest":                                            true,
		"API automation: https://github.com/CBX1/api-automation/pull/<n>":                                      false,
		"API automation: not needed.":                                                                          false,
		"API automation: not needed because it's small":                                                        false,
		"We decided API automation: not needed. Covered by X":                                                  false,
		"Depends on https://github.com/CBX1/backend/pull/7000":                                                 false,
		"": false,
	} {
		if got := Linked(body); got != want {
			t.Errorf("Linked(%q) = %v, want %v", body, got, want)
		}
	}
}

// fakeGH answers gh pr diff and gh pr view from a PR's files and body, and
// logs every call.
type fakeGH struct {
	files, body string
	fail        bool
	calls       []string
}

func (f *fakeGH) run(_ context.Context, dir string, args ...string) (string, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	if f.fail {
		return "", errors.New("HTTP 502: Bad Gateway")
	}
	switch {
	case slices.Equal(args[:2], []string{"pr", "diff"}):
		return f.files, nil
	case slices.Equal(args[:2], []string{"pr", "view"}):
		return f.body, nil
	}
	return "", errors.New("fakeGH: " + strings.Join(args, " "))
}

func TestCheckReadsTheBodyOnlyInScope(t *testing.T) {
	ctx := context.Background()

	gh := &fakeGH{body: "## Summary\nFix the planner.\n"}
	err := Check(ctx, gh.run, "", "CBX1/backend", "123")
	var d *Denied
	if !errors.As(err, &d) || d.PR != "CBX1/backend#123" || !strings.Contains(d.Why, "links no api-automation PR") {
		t.Fatalf("a backend PR with no link: %v", err)
	}
	if !slices.Equal(gh.calls, []string{"pr view 123 -R CBX1/backend --json body --jq .body"}) {
		t.Errorf("gh calls = %q", gh.calls)
	}
	if !strings.Contains(Explain(err), "API automation: not needed. Covered by <tests>") || !strings.Contains(Explain(err), "--draft") {
		t.Errorf("Explain doesn't say what to add: %s", Explain(err))
	}

	gh = &fakeGH{body: "API automation: https://github.com/CBX1/api-automation/pull/77\n"}
	if err := Check(ctx, gh.run, "/w", "CBX1/python-backend", ""); err != nil {
		t.Errorf("a linked PR was refused: %v", err)
	}
	if !slices.Equal(gh.calls, []string{"pr view --json body --jq .body"}) {
		t.Errorf("the branch's PR: gh calls = %q", gh.calls)
	}

	gh = &fakeGH{fail: true}
	if err := Check(ctx, gh.run, "", "CBX1/hermes", "4"); !errors.As(err, &d) || !strings.Contains(d.Why, "502") {
		t.Errorf("gh failing on an in-scope repo: %v", err)
	}
	if err := Check(ctx, gh.run, "", "ashvinbhat/ox", "4"); err != nil || len(gh.calls) != 1 {
		t.Errorf("an ox PR: %v, gh calls %q", err, gh.calls)
	}

	gh = &fakeGH{files: "app/(app)/campaigns/page.tsx\ncomponents/ui/button.tsx\n"}
	if err := Check(ctx, gh.run, "", "CBX1/frontend", "11342"); err != nil {
		t.Errorf("a UI-only frontend PR was refused: %v", err)
	}
	if !slices.Equal(gh.calls, []string{"pr diff 11342 -R CBX1/frontend --name-only"}) {
		t.Errorf("a UI-only frontend PR: gh calls = %q", gh.calls)
	}
	gh = &fakeGH{files: "components/x.tsx\napp/api/agentic/chat/route.ts\n", body: "no link"}
	if err := Check(ctx, gh.run, "", "CBX1/frontend", "11313"); !errors.As(err, &d) || !strings.Contains(d.Why, "app/api/agentic/chat/route.ts") {
		t.Errorf("a frontend PR touching an API route: %v", err)
	}
	gh = &fakeGH{fail: true}
	if err := Check(ctx, gh.run, "", "CBX1/frontend", "11313"); !errors.As(err, &d) || !strings.Contains(d.Why, "diff") {
		t.Errorf("a frontend diff gh can't read: %v", err)
	}
}

func TestMovesFindsEveryWayToMarkReady(t *testing.T) {
	home, cwd := "/Users/a", "/Users/a/w"
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "body.md"), []byte("API automation: https://github.com/CBX1/api-automation/pull/5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	heredoc := "gh pr create --title \"CB-1: x\" --body \"$(cat <<'EOF'\n## Testing\nAPI automation: https://github.com/CBX1/api-automation/pull/9\nEOF\n)\""
	for _, c := range []struct {
		cmd  string
		want []Move
	}{
		{"ls -la", nil},
		{"gh pr view 12 --json body", nil},
		{"gh pr checks 12", nil},
		{`echo "gh pr ready 12"`, nil},
		{`grep -rn "gh pr ready" internal`, nil},
		{`git commit -m "gh pr ready now"`, nil},
		{"gh pr ready 12", []Move{{Verb: "ready", PR: "12", Dir: cwd}}},
		{"gh pr ready 12 --undo", nil},
		{"cd ~/.ox/repos/backend && gh pr ready 12", []Move{{Verb: "ready", PR: "12", Dir: "/Users/a/.ox/repos/backend"}}},
		{"cd /x; cd y && gh pr ready", []Move{{Verb: "ready", Dir: "/x/y"}}},
		{`cd "$REPO" && gh pr ready 3`, []Move{{Verb: "ready", PR: "3"}}},
		{"gh pr ready https://github.com/CBX1/backend/pull/7", []Move{{Verb: "ready", PR: "https://github.com/CBX1/backend/pull/7", Repo: "CBX1/backend", Dir: cwd}}},
		{"gh pr ready -R CBX1/hermes 3", []Move{{Verb: "ready", PR: "3", Repo: "CBX1/hermes", Dir: cwd}}},
		{"gh pr ready 3 --repo=CBX1/hermes", []Move{{Verb: "ready", PR: "3", Repo: "CBX1/hermes", Dir: cwd}}},
		{"gh pr -R CBX1/hermes ready 3", []Move{{Verb: "ready", PR: "3", Repo: "CBX1/hermes", Dir: cwd}}},
		{"GH_REPO=CBX1/backend gh pr ready 4", []Move{{Verb: "ready", PR: "4", Repo: "CBX1/backend", Dir: cwd}}},
		{"env GH_REPO=CBX1/backend command /opt/homebrew/bin/gh pr ready 4", []Move{{Verb: "ready", PR: "4", Repo: "CBX1/backend", Dir: cwd}}},
		{"gh pr ready $N", []Move{{Verb: "ready", Dir: cwd, Unread: "ox can't tell which PR $N is; write the number or URL out"}}},
		{"gh pr edit 5 --add-label ready-for-review", []Move{{Verb: "edit", PR: "5", Dir: cwd}}},
		{`gh pr edit 5 --add-label "bug,ready-for-review"`, []Move{{Verb: "edit", PR: "5", Dir: cwd}}},
		{"gh pr edit --add-label=ready-for-review 5", []Move{{Verb: "edit", PR: "5", Dir: cwd}}},
		{"gh pr edit 5 --add-label bug", nil},
		{"gh pr edit 5 --remove-label ready-for-review", nil},
		{"gh pr ready 12 && gh pr edit 12 --add-label ready-for-review", []Move{{Verb: "ready", PR: "12", Dir: cwd}, {Verb: "edit", PR: "12", Dir: cwd}}},
		{"gh pr create --title t --body 'Fix it'", []Move{{Verb: "create", Dir: cwd, Body: "Fix it"}}},
		{"gh pr create --title t --body b --base release -H me:fix", []Move{{Verb: "create", Dir: cwd, Body: "b", Base: "release", Head: "fix"}}},
		{"gh pr create --draft --title t --body b", nil},
		{"gh pr create -d --title t", nil},
		{"gh pr create -d -l ready-for-review --title t", []Move{{Verb: "create", Dir: cwd}}},
		{"gh pr create --dry-run --title t", nil},
		{"gh pr create --web", nil},
		{"cd " + dir + " && gh pr create --title t -F body.md", []Move{{Verb: "create", Dir: dir, Body: "API automation: https://github.com/CBX1/api-automation/pull/5\n"}}},
		{`bash -c "gh pr ready 12"`, []Move{{Verb: "ready", PR: "12", Dir: cwd}}},
	} {
		got, err := Moves(c.cmd, cwd, home)
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("Moves(%q) = %+v, %v\nwant %+v", c.cmd, got, err, c.want)
		}
	}

	got, err := Moves(heredoc, cwd, home)
	if err != nil || len(got) != 1 || got[0].Verb != "create" || !Linked(got[0].Body) {
		t.Errorf("a create with a heredoc body = %+v, %v", got, err)
	}
	if _, err := Moves("gh pr ready 12 &&", cwd, home); !errors.Is(err, ErrUnread) {
		t.Errorf("a ready command that doesn't parse: %v", err)
	}
	if got, err := Moves("ls &&", cwd, home); err != nil || got != nil {
		t.Errorf("a broken command with no gh in it: %+v, %v", got, err)
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// checkout makes a git repo with the remote origin at url, a main that
// origin/main and origin/HEAD point at, and a branch that changes files.
func checkout(t *testing.T, url string, files ...string) string {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	git(t, dir, "remote", "add", "origin", url)
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "base")
	git(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	git(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	git(t, dir, "checkout", "-q", "-b", "fix")
	for _, f := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, f)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, f), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "fix")
	return dir
}

func TestRepoOfTakesTheRemoteGHWould(t *testing.T) {
	ctx := context.Background()
	if got := RepoOf(ctx, checkout(t, "git@github.com:CBX1/backend.git")); got != "CBX1/backend" {
		t.Errorf("ssh origin: %q", got)
	}
	if got := RepoOf(ctx, checkout(t, "https://x-access-token@github.com/ashvinbhat/ox")); got != "ashvinbhat/ox" {
		t.Errorf("https origin: %q", got)
	}
	fork := checkout(t, "git@github.com:me/backend.git")
	git(t, fork, "remote", "add", "upstream", "https://github.com/CBX1/backend.git")
	if got := RepoOf(ctx, fork); got != "CBX1/backend" {
		t.Errorf("a fork with upstream: %q", got)
	}
	if got := RepoOf(ctx, checkout(t, "/srv/git/scratch.git")); got != "" {
		t.Errorf("a remote off GitHub: %q", got)
	}
	if got := RepoOf(ctx, t.TempDir()); got != "" {
		t.Errorf("not a checkout: %q", got)
	}
}

func TestJudgeTakesTheRepoFromWhereItRuns(t *testing.T) {
	ctx := context.Background()
	backend := checkout(t, "git@github.com:CBX1/backend.git")
	ox := checkout(t, "git@github.com:ashvinbhat/ox.git")
	gh := &fakeGH{body: "no link"}
	var d *Denied
	if err := Judge(ctx, gh.run, Move{Verb: "ready", PR: "12", Dir: backend}); !errors.As(err, &d) || d.PR != "CBX1/backend#12" {
		t.Errorf("gh pr ready in a backend checkout: %v", err)
	}
	gh.calls = nil
	for _, m := range []Move{
		{Verb: "ready", PR: "12", Dir: ox},
		{Verb: "ready", PR: "12"},
		{Verb: "ready", Dir: t.TempDir()},
		{Verb: "ready", PR: "https://github.com/ashvinbhat/ox/pull/80", Repo: "ashvinbhat/ox", Dir: backend},
		{Verb: "ready", Dir: ox, Unread: "ox can't tell"},
	} {
		if err := Judge(ctx, gh.run, m); err != nil {
			t.Errorf("Judge(%+v) = %v", m, err)
		}
	}
	if len(gh.calls) != 0 {
		t.Errorf("gh ran for repos out of scope: %q", gh.calls)
	}
	if err := Judge(ctx, gh.run, Move{Verb: "ready", Dir: backend, Unread: "ox can't tell which PR $N is"}); !errors.As(err, &d) || !strings.Contains(d.Why, "$N") {
		t.Errorf("an unread PR in scope: %v", err)
	}
	if err := Judge(ctx, gh.run, Move{Verb: "create", Dir: backend, Body: "Fix it"}); !errors.As(err, &d) || !strings.HasPrefix(d.PR, "A new CBX1/backend PR") {
		t.Errorf("a ready create in backend: %v", err)
	}
	if err := Judge(ctx, gh.run, Move{Verb: "create", Dir: backend, Body: "API automation: not needed. Covered by PlannerApiTest; integration tests: PlannerIT."}); err != nil {
		t.Errorf("a ready create with the exception: %v", err)
	}
}

func TestMayOpenReadyReadsTheFrontendDiffFromGit(t *testing.T) {
	ctx := context.Background()
	ui := checkout(t, "git@github.com:CBX1/frontend.git", "app/(app)/x/page.tsx", "components/y.tsx")
	api := checkout(t, "git@github.com:CBX1/frontend.git", "components/y.tsx", "app/api/agentic/chat/route.ts")
	if err := MayOpenReady(ctx, ui, "CBX1/frontend", "", "", "Fix the button"); err != nil {
		t.Errorf("a UI-only frontend PR: %v", err)
	}
	if err := MayOpenReady(ctx, ui, "CBX1/frontend", "main", "fix", "Fix the button"); err != nil {
		t.Errorf("a UI-only frontend PR, base and head named: %v", err)
	}
	var d *Denied
	if err := MayOpenReady(ctx, api, "CBX1/frontend", "", "", "Fix the route"); !errors.As(err, &d) || !strings.Contains(d.Why, "app/api/agentic/chat/route.ts") {
		t.Errorf("a frontend PR touching an API route: %v", err)
	}
	if err := MayOpenReady(ctx, ui, "CBX1/frontend", "no-such-base", "", "Fix"); !errors.As(err, &d) || !strings.Contains(d.Why, "couldn't read its diff") {
		t.Errorf("a diff git can't read: %v", err)
	}
	if err := MayOpenReady(ctx, api, "CBX1/frontend", "", "", "API automation: https://github.com/CBX1/api-automation/pull/3"); err != nil {
		t.Errorf("a linked frontend PR: %v", err)
	}
}

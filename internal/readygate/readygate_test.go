package readygate

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestScopeIsWhatEachRepoNeeds(t *testing.T) {
	for repo, want := range map[string]Scope{
		"CBX1/backend":              Backend,
		"cbx1/backend.git":          Backend,
		"cbx1/python-backend":       In,
		"CBX1/hermes":               In,
		"CBX1/frontend":             Frontend,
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
	for repo, want := range map[string]bool{"CBX1/dars": true, "cbx1/frontend": true, "ashvinbhat/ox": false, "cbx1": false, "": false} {
		if got := CBX1(repo); got != want {
			t.Errorf("CBX1(%q) = %v", repo, got)
		}
	}
}

func TestPlainIsDocsConfigCIAndTests(t *testing.T) {
	for p, want := range map[string]bool{
		"README.md":               true,
		"docs/runbook.md":         true,
		"docs/architecture.png":   true,
		"tests/fixtures/org.json": true,
		"application/src/main/java/ai/cbx1/migration/AGENTS.md": true,
		".github/workflows/ci.yml":                              true,
		"buildspec.yml":                                         true,
		"application/src/main/resources/application-qa.yml":     true,
		"Dockerfile":           true,
		".gitignore":           true,
		"playwright.config.ts": true,
		"tsconfig.json":        true,
		"application/src/test/java/ai/cbx1/PlannerTest.java":                         true,
		"application/src/test/resources/fixtures/plan.json":                          true,
		"campaign/src/main/java/ai/cbx1/CampaignIT.java":                             true,
		"tests/test-agentic-schema-research.spec.ts":                                 true,
		"components/research-record/field-view.test.tsx":                             true,
		"lib/__tests__/x.ts":                                                         true,
		"agentic/AGENTS.md":                                                          true,
		".agents/skills/df-agentic-metrics/SKILL.md":                                 true,
		"application/src/main/java/ai/cbx1/Planner.java":                             false,
		"application/src/main/java/ai/cbx1/Edit.java":                                false,
		"workflowsdk/src/main/java/ai/cbx1/workflowsdk/service/test/TestRunner.java": false,
		"commons/src/main/resources/non-business-domains.txt":                        false,
		"agentic/SKILL_INJECTION.md":                                                 false,
		"app/api/test/agent-runs/route.ts":                                           false,
		"components/research-record/field-view.tsx":                                  false,
		"messages/en/company.json":                                                   false,
		"package.json":                                                               false,
		"pom.xml":                                                                    false,
	} {
		if got := Plain(p); got != want {
			t.Errorf("Plain(%q) = %v, want %v", p, got, want)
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
		{[]string{"agentic/tools/search.test.ts", "app/api/chat/route.test.ts", "agentic/AGENTS.md"}, ""},
		{[]string{"app/(app)/campaigns/page.tsx", "components/ui/button.tsx", "lib/utils/app-host.ts", "messages/en.json"}, ""},
		{[]string{"app/apiary/page.tsx", "instrumentation.test.ts"}, ""},
		{nil, ""},
	} {
		if got := Server(c.files); got != c.want {
			t.Errorf("Server(%q) = %q, want %q", c.files, got, c.want)
		}
	}
}

func TestLinkedIsTheTestsPRAndExceptedNamesItsTests(t *testing.T) {
	for body, want := range map[string]bool{
		"## Testing\n- API automation: https://github.com/CBX1/api-automation/pull/812\n": true,
		"See HTTPS://GITHUB.COM/cbx1/API-AUTOMATION/pull/9 for the test.":                 true,
		"Tests: CBX1/api-automation#940":                                                  true,
		"API automation: https://github.com/CBX1/api-automation/pull/<n>":                 false,
		"Tests to follow in api-automation, branch ab/planner-test":                       false,
		"Depends on https://github.com/CBX1/backend/pull/7000":                            false,
		"": false,
	} {
		if got := Linked(body); got != want {
			t.Errorf("Linked(%q) = %v, want %v", body, got, want)
		}
	}
	for body, want := range map[string]bool{
		"## Testing\nAPI automation: not needed. Covered by CampaignApiTest; integration tests: CampaignIT.\n": true,
		"- **API automation:** not needed. Covered by SegmentApiTest#create.":                                  true,
		"> api automation: Not needed, covered by HermesIngestTest":                                            true,
		"API automation: not needed.":                         false,
		"API automation: not needed because it's small":       false,
		"We decided API automation: not needed. Covered by X": false,
	} {
		if got := Excepted(body); got != want {
			t.Errorf("Excepted(%q) = %v, want %v", body, got, want)
		}
	}
}

// fakeGH answers gh pr view with a PR's URL, draft state and body, and gh
// api's files with its files, and logs every call.
type fakeGH struct {
	url, body string
	draft     bool
	files     []string // "status path"
	fail      bool
	failFiles bool // only gh api's files fails
	calls     []string
}

func (f *fakeGH) run(_ context.Context, dir string, args ...string) (string, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	if f.fail {
		return "", errors.New("HTTP 502: Bad Gateway")
	}
	switch {
	case slices.Equal(args[:2], []string{"pr", "view"}):
		b, _ := json.Marshal(map[string]any{"url": f.url, "isDraft": f.draft, "body": f.body})
		return string(b), nil
	case args[0] == "api" && strings.HasSuffix(args[1], "/files") && f.failFiles:
		return "", errors.New("HTTP 504: Gateway Timeout")
	case args[0] == "api" && strings.HasSuffix(args[1], "/files"):
		return strings.Join(f.files, "\n") + "\n", nil
	}
	return "", errors.New("fakeGH: " + strings.Join(args, " "))
}

const filesJQ = `--paginate --jq .[] | .status + " " + .filename`

func TestCheckAsksWhatEachRepoNeeds(t *testing.T) {
	ctx := context.Background()
	backendURL := "https://github.com/CBX1/backend/pull/123"
	code := []string{"modified application/src/main/java/ai/cbx1/Planner.java", "modified application/src/test/java/ai/cbx1/PlannerTest.java"}
	var d *Denied

	gh := &fakeGH{url: backendURL, body: "## Summary\nFix the planner.\n", files: code}
	err := Check(ctx, gh.run, PR{Repo: "CBX1/backend", Sel: "123"})
	if !errors.As(err, &d) || d.PR != "CBX1/backend#123" || !strings.Contains(d.Why, "only the link passes") {
		t.Fatalf("a backend PR with no link: %v", err)
	}
	if want := []string{"pr view 123 -R CBX1/backend --json url,isDraft,body", "api repos/CBX1/backend/pulls/123/files " + filesJQ}; !slices.Equal(gh.calls, want) {
		t.Errorf("gh calls = %q\nwant %q", gh.calls, want)
	}
	if e := Explain(err); !strings.Contains(e, "DARS posts every backend PR") || !strings.Contains(e, "Playwright spec") {
		t.Errorf("Explain doesn't say what to add: %s", e)
	}
	for body, want := range map[string]bool{
		"API automation: not needed. Covered by PlannerApiTest; integration tests: PlannerIT.": false,
		"API automation: https://github.com/CBX1/api-automation/pull/77":                       true,
		"Testing: CBX1/api-automation#77":                                                      true,
	} {
		gh = &fakeGH{url: backendURL, body: body, files: code}
		if err := Check(ctx, gh.run, PR{Dir: "/w", Repo: "CBX1/backend"}); (err == nil) != want {
			t.Errorf("a backend PR with %q: %v", body, err)
		}
	}
	gh = &fakeGH{url: backendURL, body: "Bump the timeout.", files: []string{"modified application/src/main/resources/application-qa.yml", "modified README.md", "added .github/workflows/x.yml"}}
	if err := Check(ctx, gh.run, PR{Repo: "CBX1/backend", Sel: "123"}); err != nil {
		t.Errorf("a config-only backend PR: %v", err)
	}

	gh = &fakeGH{url: "https://github.com/CBX1/python-backend/pull/4", body: "API automation: not needed. Covered by ResearchApiTest; integration tests: test_research.py."}
	if err := Check(ctx, gh.run, PR{Repo: "CBX1/python-backend", Sel: "4"}); err != nil || len(gh.calls) != 1 {
		t.Errorf("a python-backend PR with the exception: %v, gh calls %q", err, gh.calls)
	}
	gh = &fakeGH{url: "https://github.com/CBX1/hermes/pull/4", body: "Fix it."}
	if err := Check(ctx, gh.run, PR{Repo: "CBX1/hermes", Sel: "4"}); !errors.As(err, &d) || d.Why != noLink {
		t.Errorf("a hermes PR with neither: %v", err)
	}

	gh = &fakeGH{url: backendURL, body: "API automation: CBX1/api-automation#77", failFiles: true}
	if err := Check(ctx, gh.run, PR{Repo: "CBX1/backend", Sel: "123"}); !errors.As(err, &d) || !strings.Contains(d.Why, "couldn't read its files (gh: HTTP 504") {
		t.Errorf("gh failing to list a backend PR's files: %v", err)
	}
	gh = &fakeGH{fail: true}
	if err := Check(ctx, gh.run, PR{Repo: "CBX1/backend", Sel: "4"}); !errors.As(err, &d) || !strings.Contains(d.Why, "502") {
		t.Errorf("gh failing on an in-scope repo: %v", err)
	}
	if err := Check(ctx, gh.run, PR{Repo: "ashvinbhat/ox", Sel: "4", Labels: true}); err != nil || len(gh.calls) != 1 {
		t.Errorf("an ox PR: %v, gh calls %q", err, gh.calls)
	}
	if err := Check(ctx, gh.run, PR{Repo: "CBX1/dars", Sel: "4"}); err != nil || len(gh.calls) != 1 {
		t.Errorf("gh pr ready on a dars PR: %v, gh calls %q", err, gh.calls)
	}
}

func TestCheckWantsAFrontendSpec(t *testing.T) {
	ctx := context.Background()
	url := "https://github.com/CBX1/frontend/pull/11344"
	ui := []string{"modified components/research-record/field-view.tsx", "modified components/research-record/field-view.test.tsx", "modified messages/en/company.json"}
	spec := "added tests/test-research-record.spec.ts"
	var d *Denied
	for _, c := range []struct {
		name, body string
		files      []string
		want       string // in Why; "" passes
	}{
		{"a UI change with no spec", "Fix it.", ui, "no Playwright spec"},
		{"a UI change with its spec", "Fix it.", append(ui, spec), ""},
		{"a spec changed", "Fix it.", append(ui, "modified tests/test-research-record.spec.ts"), ""},
		{"a spec removed", "Fix it.", append(ui, "removed tests/test-research-record.spec.ts"), "no Playwright spec"},
		{"a unit spec outside tests/", "Fix it.", append(ui, "added components/research-record/field-view.spec.ts"), "no Playwright spec"},
		{"a unit test only", "Fix it.", []string{"modified components/x.test.tsx", "modified README.md"}, ""},
		{"a route with its spec but no link", "Fix it.", []string{"modified app/api/agentic/chat/route.ts", spec}, "typescript-backend code (app/api/agentic/chat/route.ts)"},
		{"a route with no spec and no link", "Fix it.", []string{"modified agentic/tools/search.ts"}, "no Playwright spec under tests/ (*.spec.ts) in its own diff; and it touches"},
		{"a route with its spec and the exception", "API automation: not needed. Covered by AgentApiTest; integration tests: chat.test.ts.", []string{"modified app/api/agentic/chat/route.ts", spec}, ""},
		{"a route with its spec and the link", "API automation: CBX1/api-automation#950", []string{"modified app/api/agentic/chat/route.ts", spec}, ""},
	} {
		gh := &fakeGH{url: url, body: c.body, files: c.files}
		err := Check(ctx, gh.run, PR{Repo: "CBX1/frontend", Sel: "11344"})
		if c.want == "" && err != nil || c.want != "" && (!errors.As(err, &d) || !strings.Contains(d.Why, c.want)) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestADraftNeverCarriesTheLabel(t *testing.T) {
	ctx := context.Background()
	var d *Denied
	gh := &fakeGH{url: "https://github.com/CBX1/backend/pull/9", draft: true, body: "API automation: CBX1/api-automation#1"}
	if err := Check(ctx, gh.run, PR{Repo: "CBX1/backend", Sel: "9", Labels: true}); !errors.As(err, &d) || d.Why != draftLabel {
		t.Errorf("the label on a linked backend draft: %v", err)
	}
	if err := Check(ctx, gh.run, PR{Repo: "CBX1/backend", Sel: "9"}); err != nil {
		t.Errorf("gh pr ready on a linked backend draft: %v", err)
	}
	gh = &fakeGH{url: "https://github.com/CBX1/dars/pull/1096", draft: true}
	if err := Check(ctx, gh.run, PR{Repo: "CBX1/dars", Sel: "1096", Labels: true}); !errors.As(err, &d) || d.PR != "CBX1/dars#1096" || d.Why != draftLabel {
		t.Errorf("the label on a dars draft: %v", err)
	}
	gh.draft = false
	if err := Check(ctx, gh.run, PR{Repo: "CBX1/dars", Sel: "1096", Labels: true}); err != nil {
		t.Errorf("the label on a ready dars PR: %v", err)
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
		{"gh pr ready 12 && gh pr edit 12 --add-label ready-for-review", []Move{{Verb: "ready", PR: "12", Dir: cwd}, {Verb: "edit", PR: "12", Dir: cwd, Readied: true}}},
		{"gh pr edit 12 --add-label ready-for-review && gh pr ready 12", []Move{{Verb: "edit", PR: "12", Dir: cwd}, {Verb: "ready", PR: "12", Dir: cwd}}},
		{"gh pr ready 11 && gh pr edit 12 --add-label ready-for-review", []Move{{Verb: "ready", PR: "11", Dir: cwd}, {Verb: "edit", PR: "12", Dir: cwd}}},
		{"gh pr create --title t --body 'Fix it'", []Move{{Verb: "create", Dir: cwd, Body: "Fix it"}}},
		{"gh pr create --title t --body b --base release -H me:fix", []Move{{Verb: "create", Dir: cwd, Body: "b", Base: "release", Head: "fix"}}},
		{"gh pr create --draft --title t --body b", nil},
		{"gh pr create -d --title t", nil},
		{"gh pr create -d -l ready-for-review --title t", []Move{{Verb: "create", Dir: cwd, Draft: true}}},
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
	backend := checkout(t, "git@github.com:CBX1/backend.git", "application/src/main/java/Planner.java")
	ox := checkout(t, "git@github.com:ashvinbhat/ox.git", "main.go")
	gh := &fakeGH{url: "https://github.com/CBX1/backend/pull/12", body: "no link", files: []string{"modified application/src/main/java/Planner.java"}}
	var d *Denied
	if err := Judge(ctx, gh.run, Move{Verb: "ready", PR: "12", Dir: backend}); !errors.As(err, &d) || d.PR != "CBX1/backend#12" {
		t.Errorf("gh pr ready in a backend checkout: %v", err)
	}
	gh.calls = nil
	for _, m := range []Move{
		{Verb: "ready", PR: "12", Dir: ox},
		{Verb: "edit", PR: "12", Dir: ox},
		{Verb: "create", Dir: ox, Draft: true},
		{Verb: "ready", PR: "12"},
		{Verb: "ready", Dir: t.TempDir()},
		{Verb: "ready", PR: "https://github.com/ashvinbhat/ox/pull/80", Repo: "ashvinbhat/ox", Dir: backend},
		{Verb: "ready", Dir: ox, Unread: "ox can't tell"},
		{Verb: "edit", Repo: "CBX1/dars", Unread: "ox can't tell"},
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
	gh = &fakeGH{url: "https://github.com/CBX1/backend/pull/12", draft: true, body: "API automation: CBX1/api-automation#3", files: []string{"modified application/src/main/java/Planner.java"}}
	if err := Judge(ctx, gh.run, Move{Verb: "edit", PR: "12", Dir: backend}); !errors.As(err, &d) || d.Why != draftLabel {
		t.Errorf("the label on a backend draft: %v", err)
	}
	if err := Judge(ctx, gh.run, Move{Verb: "edit", PR: "12", Dir: backend, Readied: true}); err != nil {
		t.Errorf("the label right after gh pr ready: %v", err)
	}
	for _, repo := range []string{"CBX1/backend", "CBX1/dars"} {
		if err := Judge(ctx, gh.run, Move{Verb: "create", Repo: repo, Draft: true, Body: "API automation: CBX1/api-automation#3"}); !errors.As(err, &d) || d.Why != newDraftWhy {
			t.Errorf("a %s draft opened with the label: %v", repo, err)
		}
	}
	if err := Judge(ctx, gh.run, Move{Verb: "create", Dir: backend, Body: "Fix it"}); !errors.As(err, &d) || !strings.HasPrefix(d.PR, "A new CBX1/backend PR") {
		t.Errorf("a ready create in backend: %v", err)
	}
	if err := Judge(ctx, gh.run, Move{Verb: "create", Dir: backend, Body: "API automation: not needed. Covered by PlannerApiTest; integration tests: PlannerIT."}); !errors.As(err, &d) {
		t.Errorf("a ready backend create with only the exception passed")
	}
}

func TestMayOpenReadyReadsTheDiffFromGit(t *testing.T) {
	ctx := context.Background()
	var d *Denied
	for _, c := range []struct {
		name, url, body string
		files           []string
		want            string // in Why; "" passes
	}{
		{"a frontend UI change with no spec", "git@github.com:CBX1/frontend.git", "Fix", []string{"app/(app)/x/page.tsx", "components/y.tsx"}, "no Playwright spec"},
		{"a frontend UI change with its spec", "git@github.com:CBX1/frontend.git", "Fix", []string{"components/y.tsx", "tests/test-y.spec.ts"}, ""},
		{"a frontend route with its spec", "git@github.com:CBX1/frontend.git", "Fix", []string{"tests/test-y.spec.ts", "app/api/agentic/chat/route.ts"}, "app/api/agentic/chat/route.ts"},
		{"a frontend route with its spec and the link", "git@github.com:CBX1/frontend.git", "API automation: https://github.com/CBX1/api-automation/pull/3", []string{"tests/test-y.spec.ts", "app/api/agentic/chat/route.ts"}, ""},
		{"a frontend docs change", "git@github.com:CBX1/frontend.git", "Docs", []string{"docs/agentic.md", ".github/workflows/e2e.yml"}, ""},
		{"backend code with no link", "git@github.com:CBX1/backend.git", "Fix", []string{"application/src/main/java/Planner.java"}, "only the link passes"},
		{"backend code with the link", "git@github.com:CBX1/backend.git", "CBX1/api-automation#4", []string{"application/src/main/java/Planner.java"}, ""},
		{"backend config", "git@github.com:CBX1/backend.git", "Fix", []string{"application/src/main/resources/application-qa.yml"}, ""},
	} {
		dir := checkout(t, c.url, c.files...)
		err := MayOpenReady(ctx, dir, RepoOf(ctx, dir), "", "", c.body)
		if c.want == "" && err != nil || c.want != "" && (!errors.As(err, &d) || !strings.Contains(d.Why, c.want)) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	ui := checkout(t, "git@github.com:CBX1/frontend.git", "components/y.tsx", "tests/test-y.spec.ts")
	if err := MayOpenReady(ctx, ui, "CBX1/frontend", "main", "fix", "Fix"); err != nil {
		t.Errorf("base and head named: %v", err)
	}
	git(t, ui, "checkout", "-q", "-b", "drop")
	git(t, ui, "rm", "-q", "tests/test-y.spec.ts")
	if err := os.WriteFile(filepath.Join(ui, "components/y.tsx"), []byte("y\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, ui, "commit", "-q", "-am", "change the UI, drop the spec")
	if err := MayOpenReady(ctx, ui, "CBX1/frontend", "fix", "drop", "Fix"); !errors.As(err, &d) || !strings.Contains(d.Why, "no Playwright spec") {
		t.Errorf("a branch that removes its spec: %v", err)
	}
	if err := MayOpenReady(ctx, ui, "CBX1/frontend", "no-such-base", "", "Fix"); !errors.As(err, &d) || !strings.Contains(d.Why, "couldn't read its diff") {
		t.Errorf("a diff git can't read: %v", err)
	}
}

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
		"CBX1/backend":              API,
		"cbx1/backend.git":          API,
		"cbx1/python-backend":       API,
		"CBX1/hermes":               API,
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

func TestLinkedIsTheTestsPR(t *testing.T) {
	for body, want := range map[string]bool{
		"## Testing\n- API automation: https://github.com/CBX1/api-automation/pull/812\n": true,
		"See HTTPS://GITHUB.COM/cbx1/API-AUTOMATION/pull/9 for the test.":                 true,
		"Tests: CBX1/api-automation#940":                                                  true,
		"API automation: https://github.com/CBX1/api-automation/pull/<n>":                 false,
		"Tests to follow in api-automation, branch ab/planner-test":                       false,
		"Depends on https://github.com/CBX1/backend/pull/7000":                            false,
		"<!-- Link it: CBX1/api-automation#123 -->\nFix it.":                              false,
		"": false,
	} {
		if got := Linked(body); got != want {
			t.Errorf("Linked(%q) = %v, want %v", body, got, want)
		}
	}
	if got := links("CBX1/api-automation#5, https://github.com/CBX1/api-automation/pull/5, CBX1/api-automation#6, CBX1/api-automation#7, CBX1/api-automation#8"); !slices.Equal(got, []string{"5", "6", "7"}) {
		t.Errorf("links read %q, want each PR once and at most three", got)
	}
}

// linkedPR is an api-automation PR gh answers about.
type linkedPR struct{ state, body string }

// fakeGH answers gh pr view with a PR's URL, draft state and body, gh pr
// view of an api-automation PR from linked, gh api's files with its files
// and gh api's tree of main from tree, and logs every call.
type fakeGH struct {
	url, body string
	draft     bool
	files     []string // "status path"
	linked    map[string]linkedPR
	tree      map[string][]string // repo: the files on its main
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
	case slices.Equal(args[:2], []string{"pr", "view"}) && args[len(args)-1] == "state,body":
		pr, ok := f.linked[args[2]]
		if !ok || args[4] != "CBX1/api-automation" {
			return "", errors.New("GraphQL: Could not resolve to a PullRequest with the number of " + args[2] + ".")
		}
		b, _ := json.Marshal(map[string]any{"state": pr.state, "body": pr.body})
		return string(b), nil
	case slices.Equal(args[:2], []string{"pr", "view"}):
		b, _ := json.Marshal(map[string]any{"url": f.url, "isDraft": f.draft, "body": f.body})
		return string(b), nil
	case args[0] == "api" && strings.HasSuffix(args[1], "/files") && f.failFiles:
		return "", errors.New("HTTP 504: Gateway Timeout")
	case args[0] == "api" && strings.HasSuffix(args[1], "/files"):
		return strings.Join(f.files, "\n") + "\n", nil
	case args[0] == "api" && strings.HasSuffix(args[1], "/git/trees/main?recursive=1"):
		files, ok := f.tree[strings.TrimSuffix(strings.TrimPrefix(args[1], "repos/"), "/git/trees/main?recursive=1")]
		if !ok {
			return "", errors.New("HTTP 404: Not Found")
		}
		return strings.Join(files, "\n") + "\n", nil
	}
	return "", errors.New("fakeGH: " + strings.Join(args, " "))
}

const filesJQ = `--paginate --jq .[] | .status + " " + .filename`

// apiMain is what api-automation's main holds, for gh's tree.
var apiMain = map[string][]string{
	"CBX1/api-automation": {"pom.xml", "src/test/java/com/api/tests/segment/SegmentApiTest.java", "src/test/java/com/api/tests/research/ResearchCitationStatusTest.java"},
	"CBX1/frontend":       {"package.json", "tests/test-research-record.spec.ts", "tests/node-config/test-dm2-step-audience-change.spec.ts"},
}

func TestCheckAsksWhatEachRepoNeeds(t *testing.T) {
	ctx := context.Background()
	backendURL := "https://github.com/CBX1/backend/pull/123"
	code := []string{"modified application/src/main/java/ai/cbx1/Planner.java", "modified application/src/test/java/ai/cbx1/PlannerTest.java"}
	back := linkedPR{"OPEN", "API test for https://github.com/CBX1/backend/pull/123."}
	var d *Denied

	gh := &fakeGH{url: backendURL, body: "## Summary\nFix the planner.\n", files: code}
	err := Check(ctx, Env{GH: gh.run}, PR{Repo: "CBX1/backend", Sel: "123"})
	if !errors.As(err, &d) || d.PR != "CBX1/backend#123" || !strings.Contains(d.Why, `has no "## API automation" section`) {
		t.Fatalf("a backend PR with neither: %v", err)
	}
	if want := []string{"pr view 123 -R CBX1/backend --json url,isDraft,body", "api repos/CBX1/backend/pulls/123/files " + filesJQ}; !slices.Equal(gh.calls, want) {
		t.Errorf("gh calls = %q\nwant %q", gh.calls, want)
	}
	e := Explain(err)
	for _, want := range []string{
		"- Not needed: pure refactor. <What stays the same>; no result the suite can see changes.",
		"- Not needed: covered by <TestClass>, <TestClass> on api-automation main; the results they assert don't change.",
		"- Not needed: the suite can't reach it. <What blocks it>.",
		"If the API suite can see a new, changed or fixed result (a response, an error, saved state, an async effect), link the test PR instead: DARS posts the author in #dev otherwise.",
		"Playwright spec",
	} {
		if !strings.Contains(e, want) {
			t.Errorf("Explain doesn't say %q:\n%s", want, e)
		}
	}
	for _, c := range []struct {
		name, body string
		linked     map[string]linkedPR
		want       string // in Why; "" passes
	}{
		{"its test PR, linking back", "API automation: https://github.com/CBX1/api-automation/pull/77", map[string]linkedPR{"77": back}, ""},
		{"its test PR as a reference, merged", "Testing: CBX1/api-automation#77", map[string]linkedPR{"77": {"MERGED", "Backend: CBX1/backend#123"}}, ""},
		{"a closed test PR", "Testing: CBX1/api-automation#77", map[string]linkedPR{"77": {"CLOSED", back.body}}, "CBX1/api-automation#77 is closed without merging"},
		{"a test PR that doesn't link back", "Testing: CBX1/api-automation#77", map[string]linkedPR{"77": {"OPEN", "API test for CBX1/backend#1234."}}, "CBX1/api-automation#77 doesn't link back to CBX1/backend#123"},
		{"a refactor", "## API automation\nNot needed: pure refactor. The planner's loop moves into PlanStep; no result the suite can see changes.", nil, ""},
		{"a covered reason gh's tree holds", "## API automation\nNot needed: covered by SegmentApiTest on api-automation main; the results they assert don't change.", nil, ""},
		{"a covered reason naming a made-up test", "## API automation\nNot needed: covered by PlannerMadeUpApiTest on api-automation main; the results they assert don't change.", nil, "aren't on CBX1/api-automation main: PlannerMadeUpApiTest"},
		{"the old exception line", "API automation: not needed. Covered by PlannerApiTest; integration tests: PlannerIT.", nil, `has no "## API automation" section`},
	} {
		gh = &fakeGH{url: backendURL, body: c.body, files: code, linked: c.linked, tree: apiMain}
		err := Check(ctx, Env{GH: gh.run}, PR{Dir: "/w", Repo: "CBX1/backend"})
		if c.want == "" && err != nil || c.want != "" && (!errors.As(err, &d) || !strings.Contains(d.Why, c.want)) {
			t.Errorf("a backend PR with %s: %v", c.name, err)
		}
	}
	gh = &fakeGH{url: backendURL, body: "Bump the timeout.", files: []string{"modified application/src/main/resources/application-qa.yml", "modified README.md", "added .github/workflows/x.yml"}}
	if err := Check(ctx, Env{GH: gh.run}, PR{Repo: "CBX1/backend", Sel: "123"}); err != nil {
		t.Errorf("a config-only backend PR: %v", err)
	}
	gh = &fakeGH{url: backendURL, body: "Add the planner's missing test.", files: []string{"added application/src/test/java/ai/cbx1/PlannerTimeoutTest.java"}}
	if err := Check(ctx, Env{GH: gh.run}, PR{Repo: "CBX1/backend", Sel: "123"}); err != nil {
		t.Errorf("a test-only backend PR: %v", err)
	}

	pyURL := "https://github.com/CBX1/python-backend/pull/4"
	gh = &fakeGH{url: pyURL, body: "## API automation\nNot needed: the suite can't reach it. It runs only in the nightly cron with a vendor's key.", files: []string{"modified app/research/run.py"}}
	if err := Check(ctx, Env{GH: gh.run}, PR{Repo: "CBX1/python-backend", Sel: "4"}); err != nil {
		t.Errorf("a python-backend PR with an unreachable reason: %v", err)
	}
	gh = &fakeGH{url: pyURL, body: "Fix the flaky test.", files: []string{"modified tests/test_research.py"}}
	if err := Check(ctx, Env{GH: gh.run}, PR{Repo: "CBX1/python-backend", Sel: "4"}); err != nil {
		t.Errorf("a test-only python-backend PR: %v", err)
	}
	gh = &fakeGH{url: "https://github.com/CBX1/hermes/pull/4", body: "Fix it.", files: []string{"modified src/ingest.ts"}}
	if err := Check(ctx, Env{GH: gh.run}, PR{Repo: "CBX1/hermes", Sel: "4"}); !errors.As(err, &d) || d.Why != apiTest.none {
		t.Errorf("a hermes PR with neither: %v", err)
	}

	gh = &fakeGH{url: backendURL, body: "API automation: CBX1/api-automation#77", failFiles: true}
	if err := Check(ctx, Env{GH: gh.run}, PR{Repo: "CBX1/backend", Sel: "123"}); !errors.As(err, &d) || !strings.Contains(d.Why, "couldn't read its files (gh: HTTP 504") {
		t.Errorf("gh failing to list a backend PR's files: %v", err)
	}
	gh = &fakeGH{fail: true}
	if err := Check(ctx, Env{GH: gh.run}, PR{Repo: "CBX1/backend", Sel: "4"}); !errors.As(err, &d) || !strings.Contains(d.Why, "502") {
		t.Errorf("gh failing on an in-scope repo: %v", err)
	}
	if err := Check(ctx, Env{GH: gh.run}, PR{Repo: "ashvinbhat/ox", Sel: "4", Labels: true}); err != nil || len(gh.calls) != 1 {
		t.Errorf("an ox PR: %v, gh calls %q", err, gh.calls)
	}
	if err := Check(ctx, Env{GH: gh.run}, PR{Repo: "CBX1/dars", Sel: "4"}); err != nil || len(gh.calls) != 1 {
		t.Errorf("gh pr ready on a dars PR: %v, gh calls %q", err, gh.calls)
	}
}

func TestCheckWantsAFrontendSpecOrWhyNone(t *testing.T) {
	ctx := context.Background()
	url := "https://github.com/CBX1/frontend/pull/11344"
	ui := []string{"modified components/research-record/field-view.tsx", "modified components/research-record/field-view.test.tsx", "modified messages/en/company.json"}
	spec := "added tests/test-research-record.spec.ts"
	route := "modified app/api/agentic/chat/route.ts"
	linked := map[string]linkedPR{"950": {"OPEN", "Frontend: https://github.com/CBX1/frontend/pull/11344"}}
	var d *Denied
	for _, c := range []struct {
		name, body string
		files      []string
		want       string // in Why; "" passes
	}{
		{"a UI change with no spec", "Fix it.", ui, `no Playwright spec under tests/ (*.spec.ts) in its own diff, and its body has no "## E2E" section`},
		{"a UI change with its spec", "Fix it.", append(ui, spec), ""},
		{"a spec changed", "Fix it.", append(ui, "modified tests/test-research-record.spec.ts"), ""},
		{"a spec removed", "Fix it.", append(ui, "removed tests/test-research-record.spec.ts"), "no Playwright spec"},
		{"a unit spec outside tests/", "Fix it.", append(ui, "added components/research-record/field-view.spec.ts"), "no Playwright spec"},
		{"a unit test only", "Fix it.", []string{"modified components/x.test.tsx", "modified README.md"}, ""},
		{"a UI change covered by a spec on main", "## E2E\nNot needed: covered by tests/test-research-record.spec.ts on main; what it checks doesn't change.", ui, ""},
		{"a UI change covered by a spec not on main", "## E2E\nNot needed: covered by tests/test-made-up.spec.ts on main; what it checks doesn't change.", ui, `its "## E2E" section names tests that aren't on CBX1/frontend main: tests/test-made-up.spec.ts`},
		{"a UI change covered by a class", "## E2E\nNot needed: covered by SegmentApiTest on main; what it checks doesn't change at all.", ui, "names no test: name its Playwright spec as tests/<name>.spec.ts"},
		{"a UI refactor", "## E2E\nNot needed: pure refactor. The field view's markup is unchanged; nothing a user sees changes.", ui, ""},
		{"a UI change with tests to follow", "## E2E\nNot needed yet: the spec will follow in the next PR once QA is ready.", ui, "promises a test"},
		{"a route with its spec but neither link nor reason", "Fix it.", []string{route, spec}, "typescript-backend code (app/api/agentic/chat/route.ts) and its body links no api-automation PR"},
		{"a route with no spec and neither", "Fix it.", []string{"modified agentic/tools/search.ts"}, `section saying why none is needed; and it touches`},
		{"a route with its spec and a refactor reason", "## API automation\nNot needed: pure refactor. The chat route's handler moves to a helper; no result the suite can see changes.", []string{route, spec}, ""},
		{"a route with its spec and the link", "API automation: CBX1/api-automation#950", []string{route, spec}, ""},
	} {
		gh := &fakeGH{url: url, body: c.body, files: c.files, linked: linked, tree: apiMain}
		err := Check(ctx, Env{GH: gh.run}, PR{Repo: "CBX1/frontend", Sel: "11344"})
		if c.want == "" && err != nil || c.want != "" && (!errors.As(err, &d) || !strings.Contains(d.Why, c.want)) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestADraftNeverCarriesTheLabel(t *testing.T) {
	ctx := context.Background()
	var d *Denied
	back := map[string]linkedPR{"1": {"OPEN", "For CBX1/backend#9"}}
	gh := &fakeGH{url: "https://github.com/CBX1/backend/pull/9", draft: true, body: "API automation: CBX1/api-automation#1", linked: back, files: []string{"modified a/src/main/java/A.java"}}
	if err := Check(ctx, Env{GH: gh.run}, PR{Repo: "CBX1/backend", Sel: "9", Labels: true}); !errors.As(err, &d) || d.Why != draftLabel {
		t.Errorf("the label on a linked backend draft: %v", err)
	}
	if err := Check(ctx, Env{GH: gh.run}, PR{Repo: "CBX1/backend", Sel: "9"}); err != nil {
		t.Errorf("gh pr ready on a linked backend draft: %v", err)
	}
	gh = &fakeGH{url: "https://github.com/CBX1/dars/pull/1096", draft: true}
	if err := Check(ctx, Env{GH: gh.run}, PR{Repo: "CBX1/dars", Sel: "1096", Labels: true}); !errors.As(err, &d) || d.PR != "CBX1/dars#1096" || d.Why != draftLabel {
		t.Errorf("the label on a dars draft: %v", err)
	}
	gh.draft = false
	if err := Check(ctx, Env{GH: gh.run}, PR{Repo: "CBX1/dars", Sel: "1096", Labels: true}); err != nil {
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
	env := Env{GH: gh.run}
	var d *Denied
	if err := Judge(ctx, env, Move{Verb: "ready", PR: "12", Dir: backend}); !errors.As(err, &d) || d.PR != "CBX1/backend#12" {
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
		if err := Judge(ctx, env, m); err != nil {
			t.Errorf("Judge(%+v) = %v", m, err)
		}
	}
	if len(gh.calls) != 0 {
		t.Errorf("gh ran for repos out of scope: %q", gh.calls)
	}
	if err := Judge(ctx, env, Move{Verb: "ready", Dir: backend, Unread: "ox can't tell which PR $N is"}); !errors.As(err, &d) || !strings.Contains(d.Why, "$N") {
		t.Errorf("an unread PR in scope: %v", err)
	}
	gh = &fakeGH{url: "https://github.com/CBX1/backend/pull/12", draft: true, body: "API automation: CBX1/api-automation#3", linked: map[string]linkedPR{"3": {"OPEN", "CBX1/backend#12"}}, files: []string{"modified application/src/main/java/Planner.java"}}
	env = Env{GH: gh.run}
	if err := Judge(ctx, env, Move{Verb: "edit", PR: "12", Dir: backend}); !errors.As(err, &d) || d.Why != draftLabel {
		t.Errorf("the label on a backend draft: %v", err)
	}
	if err := Judge(ctx, env, Move{Verb: "edit", PR: "12", Dir: backend, Readied: true}); err != nil {
		t.Errorf("the label right after gh pr ready: %v", err)
	}
	for _, repo := range []string{"CBX1/backend", "CBX1/dars"} {
		if err := Judge(ctx, env, Move{Verb: "create", Repo: repo, Draft: true, Body: "API automation: CBX1/api-automation#3"}); !errors.As(err, &d) || d.Why != newDraftWhy {
			t.Errorf("a %s draft opened with the label: %v", repo, err)
		}
	}
	if err := Judge(ctx, env, Move{Verb: "create", Dir: backend, Body: "Fix it"}); !errors.As(err, &d) || !strings.HasPrefix(d.PR, "A new CBX1/backend PR") {
		t.Errorf("a ready create in backend: %v", err)
	}
	if err := Judge(ctx, env, Move{Verb: "create", Dir: backend, Body: "API automation: not needed. Covered by PlannerApiTest; integration tests: PlannerIT."}); !errors.As(err, &d) {
		t.Errorf("a ready backend create with only the old exception line passed")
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
		{"a frontend route with its spec and a refactor reason", "git@github.com:CBX1/frontend.git", "## API automation\nNot needed: pure refactor. The route's handler moves to a helper; no result the suite can see changes.", []string{"tests/test-y.spec.ts", "app/api/agentic/chat/route.ts"}, ""},
		{"a frontend docs change", "git@github.com:CBX1/frontend.git", "Docs", []string{"docs/agentic.md", ".github/workflows/e2e.yml"}, ""},
		{"backend code with no link", "git@github.com:CBX1/backend.git", "Fix", []string{"application/src/main/java/Planner.java"}, `no "## API automation" section`},
		{"backend code with the link, before it's open", "git@github.com:CBX1/backend.git", "CBX1/api-automation#4", []string{"application/src/main/java/Planner.java"}, "can't link back to a PR that isn't open yet. Open it as a draft"},
		{"backend code with a reason", "git@github.com:CBX1/backend.git", "## API automation\nNot needed: the suite can't reach it. It needs a third-party account the QA org lacks.", []string{"application/src/main/java/Planner.java"}, ""},
		{"backend tests only", "git@github.com:CBX1/backend.git", "Fix", []string{"application/src/test/java/PlannerTest.java"}, ""},
		{"backend config", "git@github.com:CBX1/backend.git", "Fix", []string{"application/src/main/resources/application-qa.yml"}, ""},
	} {
		dir := checkout(t, c.url, c.files...)
		err := MayOpenReady(ctx, Env{GH: (&fakeGH{}).run}, dir, RepoOf(ctx, dir), "", "", c.body)
		if c.want == "" && err != nil || c.want != "" && (!errors.As(err, &d) || !strings.Contains(d.Why, c.want)) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	ui := checkout(t, "git@github.com:CBX1/frontend.git", "components/y.tsx", "tests/test-y.spec.ts")
	if err := MayOpenReady(ctx, Env{}, ui, "CBX1/frontend", "main", "fix", "Fix"); err != nil {
		t.Errorf("base and head named: %v", err)
	}
	git(t, ui, "checkout", "-q", "-b", "drop")
	git(t, ui, "rm", "-q", "tests/test-y.spec.ts")
	if err := os.WriteFile(filepath.Join(ui, "components/y.tsx"), []byte("y\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, ui, "commit", "-q", "-am", "change the UI, drop the spec")
	if err := MayOpenReady(ctx, Env{}, ui, "CBX1/frontend", "fix", "drop", "Fix"); !errors.As(err, &d) || !strings.Contains(d.Why, "no Playwright spec") {
		t.Errorf("a branch that removes its spec: %v", err)
	}
	if err := MayOpenReady(ctx, Env{}, ui, "CBX1/frontend", "no-such-base", "", "Fix"); !errors.As(err, &d) || !strings.Contains(d.Why, "couldn't read its diff") {
		t.Errorf("a diff git can't read: %v", err)
	}
}

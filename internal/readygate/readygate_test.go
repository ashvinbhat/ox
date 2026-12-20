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
		"application/src/test/java/ai/cbx1/PlannerTest.java":                                true,
		"application/src/test/resources/fixtures/plan.json":                                 true,
		"campaign/src/main/java/ai/cbx1/CampaignIT.java":                                    true,
		"tests/test-agentic-schema-research.spec.ts":                                        true,
		"components/research-record/field-view.test.tsx":                                    true,
		"lib/__tests__/x.ts":                                                                true,
		"agentic/AGENTS.md":                                                                 true,
		".agents/skills/df-agentic-metrics/SKILL.md":                                        true,
		"api-automation/src/test/java/com/api/tests/harness/CampaignDeleteConfirmTest.java": true,
		"api-automation/src/main/java/com/api/utils/HttpClient.java":                        true,
		"api-automation/pom.xml":                                                            true,
		"application/src/main/java/ai/cbx1/Planner.java":                                    false,
		"application/src/main/java/ai/cbx1/Edit.java":                                       false,
		"workflowsdk/src/main/java/ai/cbx1/workflowsdk/service/test/TestRunner.java":        false,
		"commons/src/main/resources/non-business-domains.txt":                               false,
		"agentic/SKILL_INJECTION.md":                                                        false,
		"app/api/test/agent-runs/route.ts":                                                  false,
		"components/research-record/field-view.tsx":                                         false,
		"messages/en/company.json":                                                          false,
		"package.json":                                                                      false,
		"pom.xml":                                                                           false,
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

func TestLinksAreBackendPRsAndLockedOnes(t *testing.T) {
	for body, want := range map[string][]string{
		"## Testing\n- API automation: https://github.com/CBX1/backend/pull/812\n": {"812"},
		"See HTTPS://GITHUB.COM/cbx1/BACKEND/pull/9/files for the test.":           {"9"},
		"Tests: CBX1/backend#940":                                      {"940"},
		"API automation: https://github.com/CBX1/backend/pull/<n>":     nil,
		"Depends on CBX1/python-backend#7000 and CBX1/backend-tools#3": nil,
		"Old test: CBX1/api-automation#1069":                           nil,
		"<!-- Link it: CBX1/backend#123 -->\nFix it.":                  nil,
		"": nil,
	} {
		if got := links(body, backendLink); !slices.Equal(got, want) {
			t.Errorf("backend links(%q) = %q, want %q", body, got, want)
		}
	}
	for body, want := range map[string][]string{
		"API automation: https://github.com/CBX1/api-automation/pull/1069": {"1069"},
		"Tests: cbx1/api-automation#940":                                   {"940"},
		"Tests: CBX1/backend#940":                                          nil,
		"<!-- CBX1/api-automation#1 -->":                                   nil,
	} {
		if got := links(body, lockedLink); !slices.Equal(got, want) {
			t.Errorf("locked links(%q) = %q, want %q", body, got, want)
		}
	}
	if got := links("CBX1/backend#5, https://github.com/CBX1/backend/pull/5, CBX1/backend#6, CBX1/backend#7, CBX1/backend#8", backendLink); !slices.Equal(got, []string{"5", "6", "7"}) {
		t.Errorf("links read %q, want each PR once and at most three", got)
	}
}

func TestAPITestIsUnderTheBackendsTestsFolder(t *testing.T) {
	for _, c := range []struct {
		files []File
		want  string
	}{
		{[]File{{Path: "application/src/main/java/Planner.java"}, {Path: "api-automation/src/test/java/com/api/tests/planner/PlannerApiTest.java"}}, "api-automation/src/test/java/com/api/tests/planner/PlannerApiTest.java"},
		{[]File{{Path: "./api-automation/src/test/java/com/api/tests/x/XTest.java"}}, "./api-automation/src/test/java/com/api/tests/x/XTest.java"},
		{[]File{{Path: "api-automation/src/test/java/com/api/tests/x/XTest.java", Removed: true}}, ""},
		{[]File{{Path: "api-automation/src/test/java/com/api/utils/Waits.java"}, {Path: "api-automation/src/main/java/com/api/Http.java"}}, ""},
		{[]File{{Path: "application/src/test/java/com/api/tests/PlannerTest.java"}}, ""},
		{nil, ""},
	} {
		if got := APITest(c.files); got != c.want {
			t.Errorf("APITest(%+v) = %q, want %q", c.files, got, c.want)
		}
	}
}

// linkedPR is a CBX1/backend PR gh answers about: its state, body and
// files ("status path").
type linkedPR struct {
	state, body string
	files       []string
}

// apiFile is a test the backend's api-automation suite holds.
const apiFile = "added api-automation/src/test/java/com/api/tests/planner/PlannerApiTest.java"

// fakeGH answers gh pr view with a PR's URL, draft state and body, gh pr
// view of a CBX1/backend PR from linked, gh api's files with its files (a
// linked backend PR's from linked), gh api's tree of main (or of a folder on
// it) from tree, and logs every call.
type fakeGH struct {
	url, body  string
	draft      bool
	files      []string // "status path"
	linked     map[string]linkedPR
	tree       map[string][]string // repo: the files on its main
	fail       bool
	failFiles  bool // only gh api's files fails
	failLinked bool // only gh api's files of a linked PR fails
	calls      []string
}

func (f *fakeGH) run(_ context.Context, dir string, args ...string) (string, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	if f.fail {
		return "", errors.New("HTTP 502: Bad Gateway")
	}
	switch {
	case slices.Equal(args[:2], []string{"pr", "view"}) && args[len(args)-1] == "state,body":
		pr, ok := f.linked[args[2]]
		if !ok || args[4] != "CBX1/backend" {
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
		n := strings.TrimSuffix(strings.TrimPrefix(args[1], "repos/CBX1/backend/pulls/"), "/files")
		if pr, ok := f.linked[n]; ok && strings.HasPrefix(args[1], "repos/CBX1/backend/") {
			if f.failLinked {
				return "", errors.New("HTTP 504: Gateway Timeout")
			}
			return strings.Join(pr.files, "\n") + "\n", nil
		}
		return strings.Join(f.files, "\n") + "\n", nil
	case args[0] == "api" && strings.Contains(args[1], "/git/trees/main") && strings.HasSuffix(args[1], "?recursive=1"):
		repo, tree, _ := strings.Cut(strings.TrimPrefix(args[1], "repos/"), "/git/trees/")
		files, ok := f.tree[repo]
		if !ok {
			return "", errors.New("HTTP 404: Not Found")
		}
		_, sub, in := strings.Cut(strings.TrimSuffix(tree, "?recursive=1"), ":")
		var out []string
		for _, p := range files {
			if !in {
				out = append(out, p)
			} else if rest, ok := strings.CutPrefix(p, sub+"/"); ok {
				out = append(out, rest)
			}
		}
		return strings.Join(out, "\n") + "\n", nil
	}
	return "", errors.New("fakeGH: " + strings.Join(args, " "))
}

const filesJQ = `--paginate --jq .[] | .status + " " + .filename`

// apiMain is what backend's and frontend's main hold, for gh's tree.
var apiMain = map[string][]string{
	"CBX1/backend": {
		"pom.xml",
		"application/src/test/java/ai/cbx1/PlannerTest.java",
		"api-automation/pom.xml",
		"api-automation/src/test/java/com/api/tests/harness/CampaignDeleteConfirmTest.java",
		"api-automation/src/test/java/com/api/tests/segment/SegmentApiTest.java",
	},
	"CBX1/frontend": {"package.json", "tests/test-research-record.spec.ts", "tests/node-config/test-dm2-step-audience-change.spec.ts"},
}

func TestCheckAsksWhatEachRepoNeeds(t *testing.T) {
	ctx := context.Background()
	backendURL := "https://github.com/CBX1/backend/pull/123"
	code := []string{"modified application/src/main/java/ai/cbx1/Planner.java", "modified application/src/test/java/ai/cbx1/PlannerTest.java"}
	var d *Denied

	gh := &fakeGH{url: backendURL, body: "## Summary\nFix the planner.\n", files: code}
	err := Check(ctx, Env{GH: gh.run}, PR{Repo: "CBX1/backend", Sel: "123"})
	if !errors.As(err, &d) || d.PR != "CBX1/backend#123" || d.Why != backendTest.none {
		t.Fatalf("a backend PR with neither: %v", err)
	}
	if !strings.Contains(d.Why, `adds or changes no test under api-automation/src/test/java/com/api/tests/, and has no "## API automation" section`) {
		t.Errorf("a backend PR with neither says %q", d.Why)
	}
	if want := []string{"pr view 123 -R CBX1/backend --json url,isDraft,body", "api repos/CBX1/backend/pulls/123/files " + filesJQ}; !slices.Equal(gh.calls, want) {
		t.Errorf("gh calls = %q\nwant %q", gh.calls, want)
	}
	e := Explain(err)
	for _, want := range []string{
		"The standalone CBX1/api-automation repo has been locked since 2026-12-19, and a link to it no longer counts.",
		"add or change the test under api-automation/src/test/java/com/api/tests/ in the same PR",
		"(API automation: https://github.com/CBX1/backend/pull/<n>)",
		"- Not needed: pure refactor. <What stays the same>; no result the suite can see changes.",
		"- Not needed: covered by <TestClass>, <TestClass> under backend api-automation/ on main; the results they assert don't change.",
		"- Not needed: the suite can't reach it. <What blocks it>.",
		`No explanation excuses such a change. DARS calls it Blocking ("No api-automation test") and posts the author's name in #dev.`,
		"Playwright spec",
	} {
		if !strings.Contains(e, want) {
			t.Errorf("Explain doesn't say %q:\n%s", want, e)
		}
	}
	if strings.Contains(e, "api-automation/pull/<n>") {
		t.Errorf("Explain still asks for a link to the locked repo:\n%s", e)
	}
	for _, c := range []struct {
		name, body string
		files      []string
		want       string // in Why; "" passes
	}{
		{"its test added in its own diff", "Fix it.", append(code, apiFile), ""},
		{"its test changed in its own diff", "Fix it.", append(code, "modified api-automation/src/test/java/com/api/tests/segment/SegmentApiTest.java"), ""},
		{"its test removed", "Fix it.", append(code, "removed api-automation/src/test/java/com/api/tests/segment/SegmentApiTest.java"), "adds or changes no test under api-automation/src/test/java/com/api/tests/"},
		{"only a suite helper changed", "Fix it.", append(code, "modified api-automation/src/test/java/com/api/utils/Waits.java"), "adds or changes no test under"},
		{"a link to the locked repo", "API automation: CBX1/api-automation#1069", code, "it links CBX1/api-automation#1069, but CBX1/api-automation has been locked since 2026-12-19 and a link there no longer counts: add the test under api-automation/ in this PR"},
		{"a URL to the locked repo", "API automation: https://github.com/CBX1/api-automation/pull/1069", code, "has been locked since 2026-12-19"},
		{"a link to the locked repo and a reason", "CBX1/api-automation#1069\n## API automation\nNot needed: pure refactor. The planner's loop moves into PlanStep; no result the suite can see changes.", code, `take the link out and say why in "## API automation"`},
		{"a link to the locked repo and its test in the diff", "Was CBX1/api-automation#1069, now in this PR.", append(code, apiFile), ""},
		{"a refactor", "## API automation\nNot needed: pure refactor. The planner's loop moves into PlanStep; no result the suite can see changes.", code, ""},
		{"an empty section, then the Addendum's that holds", "## API automation\n\n## Addendum\n### API automation\nNot needed: pure refactor. The planner's loop moves into PlanStep; no result the suite can see changes.", code, ""},
		{"two sections that don't hold", "## API automation\nN/A\n## Addendum\n### API automation\nTests to follow.", code, `its "## API automation" section gives no reason`},
		{"a covered reason gh's tree holds", "## API automation\nNot needed: covered by CampaignDeleteConfirmTest under backend api-automation/ on main; the results they assert don't change.", code, ""},
		{"a covered reason naming a made-up test", "## API automation\nNot needed: covered by PlannerMadeUpApiTest under backend api-automation/ on main; the results they assert don't change.", code, `section names tests that aren't on CBX1/backend main under api-automation/src/test/java/: PlannerMadeUpApiTest`},
		{"a covered reason naming a unit test outside the suite", "## API automation\nNot needed: covered by PlannerTest under backend api-automation/ on main; the results they assert don't change.", code, "aren't on CBX1/backend main under api-automation/src/test/java/: PlannerTest"},
		{"the old exception line", "API automation: not needed. Covered by PlannerApiTest; integration tests: PlannerIT.", code, `has no "## API automation" section`},
		{"only api-automation/ files", "Fix the suite.", []string{"modified api-automation/src/main/java/com/api/Http.java", "modified api-automation/pom.xml", "modified api-automation/src/test/java/com/api/utils/Waits.java"}, ""},
	} {
		gh = &fakeGH{url: backendURL, body: c.body, files: c.files, tree: apiMain}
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
	py := []string{"modified app/research/run.py"}
	back := "API test for https://github.com/CBX1/python-backend/pull/4."
	refactor := "## API automation\nNot needed: pure refactor. The run loop moves into a helper; no result the suite can see changes."
	for _, c := range []struct {
		name, body string
		linked     map[string]linkedPR
		want       string // in Why; "" passes
	}{
		{"its backend test PR, linking back", "API automation: https://github.com/CBX1/backend/pull/77", map[string]linkedPR{"77": {"OPEN", back, []string{apiFile}}}, ""},
		{"its backend test PR as a reference, merged", "Testing: CBX1/backend#77", map[string]linkedPR{"77": {"MERGED", "For CBX1/python-backend#4", []string{"modified api-automation/src/test/java/com/api/tests/segment/SegmentApiTest.java"}}}, ""},
		{"a closed backend PR", "Testing: CBX1/backend#77", map[string]linkedPR{"77": {"CLOSED", back, []string{apiFile}}}, "CBX1/backend#77 is closed without merging"},
		{"a backend PR that doesn't link back", "Testing: CBX1/backend#77", map[string]linkedPR{"77": {"OPEN", "API test for CBX1/python-backend#44.", []string{apiFile}}}, "CBX1/backend#77 doesn't link back to CBX1/python-backend#4"},
		{"a backend PR with no api test", "Testing: CBX1/backend#77", map[string]linkedPR{"77": {"OPEN", back, []string{"modified application/src/main/java/Planner.java"}}}, `CBX1/backend#77 adds or changes no test under api-automation/src/test/java/com/api/tests/; and its body has no "## API automation" section`},
		{"a dependency link and a refactor reason", "Depends on CBX1/backend#77.\n" + refactor, map[string]linkedPR{"77": {"OPEN", "Fix the planner.", []string{"modified application/src/main/java/Planner.java"}}}, ""},
		{"a dependency link and a bad reason", "Depends on CBX1/backend#77.\n## API automation\nN/A", map[string]linkedPR{"77": {"OPEN", "Fix it.", nil}}, `to its body; and its "## API automation" section gives no reason`},
		{"a link to the locked repo", "API automation: CBX1/api-automation#1069", nil, "it links CBX1/api-automation#1069, but CBX1/api-automation has been locked since 2026-12-19 and a link there no longer counts: add the test under api-automation/ in a CBX1/backend PR on the same ticket"},
		{"a link to the locked repo and a reason", "CBX1/api-automation#1069\n" + refactor, nil, "has been locked since 2026-12-19"},
		{"a link to the locked repo and a backend PR that holds", "Moved from CBX1/api-automation#1069 to CBX1/backend#77.", map[string]linkedPR{"77": {"OPEN", back, []string{apiFile}}}, ""},
		{"a covered reason", "## API automation\nNot needed: covered by SegmentApiTest under backend api-automation/ on main; the results they assert don't change.", nil, ""},
		{"an unreachable reason", "## API automation\nNot needed: the suite can't reach it. It runs only in the nightly cron with a vendor's key.", nil, ""},
	} {
		gh = &fakeGH{url: pyURL, body: c.body, files: py, linked: c.linked, tree: apiMain}
		err := Check(ctx, Env{GH: gh.run}, PR{Repo: "CBX1/python-backend", Sel: "4"})
		if c.want == "" && err != nil || c.want != "" && (!errors.As(err, &d) || !strings.Contains(d.Why, c.want)) {
			t.Errorf("a python-backend PR with %s: %v", c.name, err)
		}
	}
	gh = &fakeGH{url: pyURL, body: "Testing: CBX1/backend#77", files: py, linked: map[string]linkedPR{"77": {"OPEN", back, []string{apiFile}}}, failLinked: true}
	if err := Check(ctx, Env{GH: gh.run}, PR{Repo: "CBX1/python-backend", Sel: "4"}); !errors.As(err, &d) || !strings.Contains(d.Why, "ox couldn't read CBX1/backend#77's files (gh: HTTP 504") {
		t.Errorf("gh failing to list a linked backend PR's files: %v", err)
	}
	gh = &fakeGH{url: pyURL, body: "Fix the flaky test.", files: []string{"modified tests/test_research.py"}}
	if err := Check(ctx, Env{GH: gh.run}, PR{Repo: "CBX1/python-backend", Sel: "4"}); err != nil {
		t.Errorf("a test-only python-backend PR: %v", err)
	}
	gh = &fakeGH{url: "https://github.com/CBX1/hermes/pull/4", body: "Fix it.", files: []string{"modified src/ingest.ts"}}
	if err := Check(ctx, Env{GH: gh.run}, PR{Repo: "CBX1/hermes", Sel: "4"}); !errors.As(err, &d) || d.Why != apiTest.none {
		t.Errorf("a hermes PR with neither: %v", err)
	}

	gh = &fakeGH{url: backendURL, body: "Fix it.", failFiles: true}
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
	linked := map[string]linkedPR{"950": {"OPEN", "Frontend: https://github.com/CBX1/frontend/pull/11344", []string{apiFile}}}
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
		{"a route with its spec but neither link nor reason", "Fix it.", []string{route, spec}, "typescript-backend code (app/api/agentic/chat/route.ts) and its body links no CBX1/backend PR that adds its api-automation test"},
		{"a route with no spec and neither", "Fix it.", []string{"modified agentic/tools/search.ts"}, `section saying why none is needed; and it touches`},
		{"a route with its spec and a refactor reason", "## API automation\nNot needed: pure refactor. The chat route's handler moves to a helper; no result the suite can see changes.", []string{route, spec}, ""},
		{"a route with its spec and the backend link", "API automation: CBX1/backend#950", []string{route, spec}, ""},
		{"a route with its spec and a link to the locked repo", "API automation: CBX1/api-automation#950", []string{route, spec}, "typescript-backend code (app/api/agentic/chat/route.ts) and it links CBX1/api-automation#950, but CBX1/api-automation has been locked"},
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
	gh := &fakeGH{url: "https://github.com/CBX1/backend/pull/9", draft: true, body: "Fix it.", files: []string{"modified a/src/main/java/A.java", apiFile}}
	if err := Check(ctx, Env{GH: gh.run}, PR{Repo: "CBX1/backend", Sel: "9", Labels: true}); !errors.As(err, &d) || d.Why != draftLabel {
		t.Errorf("the label on a backend draft with its test: %v", err)
	}
	if err := Check(ctx, Env{GH: gh.run}, PR{Repo: "CBX1/backend", Sel: "9"}); err != nil {
		t.Errorf("gh pr ready on a backend draft with its test: %v", err)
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
	if err := os.WriteFile(filepath.Join(dir, "body.md"), []byte("API automation: https://github.com/CBX1/backend/pull/5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	heredoc := "gh pr create --title \"CB-1: x\" --body \"$(cat <<'EOF'\n## Testing\nAPI automation: https://github.com/CBX1/backend/pull/9\nEOF\n)\""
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
		{"cd " + dir + " && gh pr create --title t -F body.md", []Move{{Verb: "create", Dir: dir, Body: "API automation: https://github.com/CBX1/backend/pull/5\n"}}},
		{`bash -c "gh pr ready 12"`, []Move{{Verb: "ready", PR: "12", Dir: cwd}}},
	} {
		got, err := Moves(c.cmd, cwd, home)
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("Moves(%q) = %+v, %v\nwant %+v", c.cmd, got, err, c.want)
		}
	}

	got, err := Moves(heredoc, cwd, home)
	if err != nil || len(got) != 1 || got[0].Verb != "create" || !slices.Equal(links(got[0].Body, backendLink), []string{"9"}) {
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
	gh = &fakeGH{url: "https://github.com/CBX1/backend/pull/12", draft: true, body: "Fix it.", files: []string{"modified application/src/main/java/Planner.java", apiFile}}
	env = Env{GH: gh.run}
	if err := Judge(ctx, env, Move{Verb: "edit", PR: "12", Dir: backend}); !errors.As(err, &d) || d.Why != draftLabel {
		t.Errorf("the label on a backend draft: %v", err)
	}
	if err := Judge(ctx, env, Move{Verb: "edit", PR: "12", Dir: backend, Readied: true}); err != nil {
		t.Errorf("the label right after gh pr ready: %v", err)
	}
	for _, repo := range []string{"CBX1/backend", "CBX1/dars"} {
		if err := Judge(ctx, env, Move{Verb: "create", Repo: repo, Draft: true, Body: "Fix it."}); !errors.As(err, &d) || d.Why != newDraftWhy {
			t.Errorf("a %s draft opened with the label: %v", repo, err)
		}
	}
	if err := Judge(ctx, env, Move{Verb: "create", Dir: backend, Body: "Fix it"}); !errors.As(err, &d) || !strings.HasPrefix(d.PR, "A new CBX1/backend PR") {
		t.Errorf("a ready create in backend: %v", err)
	}
	if err := Judge(ctx, env, Move{Verb: "create", Dir: backend, Body: "API automation: not needed. Covered by PlannerApiTest; integration tests: PlannerIT."}); !errors.As(err, &d) {
		t.Errorf("a ready backend create with only the old exception line passed")
	}
	withTest := checkout(t, "git@github.com:CBX1/backend.git", "application/src/main/java/Planner.java", "api-automation/src/test/java/com/api/tests/planner/PlannerApiTest.java")
	if err := Judge(ctx, env, Move{Verb: "create", Dir: withTest, Body: "Fix it"}); err != nil {
		t.Errorf("a ready create in backend with its api test: %v", err)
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
		{"backend code with its api test", "git@github.com:CBX1/backend.git", "Fix", []string{"application/src/main/java/Planner.java", "api-automation/src/test/java/com/api/tests/planner/PlannerApiTest.java"}, ""},
		{"backend code with a link to the locked repo", "git@github.com:CBX1/backend.git", "CBX1/api-automation#4", []string{"application/src/main/java/Planner.java"}, "has been locked since 2026-12-19"},
		{"backend api-automation only", "git@github.com:CBX1/backend.git", "Fix the suite", []string{"api-automation/src/main/java/com/api/Http.java", "api-automation/pom.xml"}, ""},
		{"python-backend code with the backend link, before it's open", "git@github.com:CBX1/python-backend.git", "CBX1/backend#4", []string{"app/research/run.py"}, "can't link back to a PR that isn't open yet. Open it as a draft"},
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

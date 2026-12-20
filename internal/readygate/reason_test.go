package readygate

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSectionsFindTheReasonWhereverItSits(t *testing.T) {
	for _, c := range []struct {
		name, body string
		want       []string
	}{
		{"at the top level, to the next heading", "## Summary\nFix.\n## API automation\nNot needed: why.\n## Notes\nMore.", []string{"Not needed: why.\n"}},
		{"deeper, any case", "### api Automation\nwhy\n", []string{"why\n"}},
		{"in bold, with a colon", "## **API automation:**\nwhy\n", []string{"why\n"}},
		{"with more words", "## API automation tests\nwhy\n", []string{"why\n"}},
		{"spelled with a hyphen", "#### API-automation\nwhy\n", []string{"why\n"}},
		{"a subheading stays in it", "## API automation\nwhy\n### Detail\nmore\n## Notes\nx", []string{"why\n### Detail\nmore\n"}},
		{"in the folded Addendum", "## Summary\nFix.\n<details><summary>Addendum</summary>\n\n## Addendum\n### API automation\nNot needed: why.\n</details>\n\nAfter.", []string{"Not needed: why.\n"}},
		{"to </details> on its line", "<details>\n\n## API automation\nwhy</details>\nAfter.", []string{"why"}},
		{"the Addendum ends it", "### API automation\nwhy\n## Addendum\nx", []string{"why\n"}},
		{"two of them", "## API automation\n\n## Addendum\n### API automation\nwhy\n", []string{"\n", "why\n"}},
		{"not a level-1 heading", "# API automation\nwhy\n", nil},
		{"not another word", "## API automations\nwhy\n", nil},
		{"not in a code fence", "```\n## API automation\nwhy\n```\n", nil},
		{"not in a comment", "<!--\n## API automation\nwhy\n-->\n", nil},
		{"not a line that names it", "API automation: not needed. Covered by X.", nil},
	} {
		if got := Sections(c.body, "api automation"); !slices.Equal(got, c.want) {
			t.Errorf("%s: Sections = %q, want %q", c.name, got, c.want)
		}
	}
	if got := Sections("## E2E\nwhy\n## E2E tests\nmore\n## E2Ex\nno", "e2e"); !slices.Equal(got, []string{"why\n", "more\n"}) {
		t.Errorf("E2E sections = %q", got)
	}
}

// mainClone makes clones/<name>: a git repo whose origin/main holds files.
func mainClone(t *testing.T, clones, name string, files ...string) string {
	t.Helper()
	dir := filepath.Join(clones, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "init", "-q", "-b", "main")
	commitFiles(t, dir, files...)
	git(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	return dir
}

func commitFiles(t *testing.T, dir string, files ...string) {
	t.Helper()
	for _, f := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, f)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, f), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "files")
}

func TestAReasonHoldsOnlyWhenChecked(t *testing.T) {
	ctx := context.Background()
	clones := t.TempDir()
	mainClone(t, clones, "backend",
		"api-automation/src/test/java/com/api/tests/segment/SegmentApiTest.java",
		"api-automation/src/test/java/com/api/tests/campaign/CampaignFlowIT.java",
		"api-automation/src/test/java/com/api/tests/campaign/CampaignTestData.java",
		"application/src/test/java/ai/cbx1/PlannerTest.java",
	)
	for _, c := range []struct {
		name, text string
		want       string // in the why; "" holds
	}{
		{"the refactor form", "Not needed: pure refactor. PlanStep takes the planner's loop as it was; no result the suite can see changes.", ""},
		{"a refactor said another way", "No behaviour change: the service is split in two and every response stays the same as before.", ""},
		{"the covered form", "Not needed: covered by SegmentApiTest, CampaignFlowIT under backend api-automation/ on main; the results they assert don't change.", ""},
		{"covered by a path", "- Not needed: covered by `api-automation/src/test/java/com/api/tests/segment/SegmentApiTest.java#create`; the results it asserts don't change.", ""},
		{"covered by a path from src/test", "Not needed: covered by src/test/java/com/api/tests/segment/SegmentApiTest.java on main; the results it asserts don't change.", ""},
		{"covered in bold", "**Not needed:** covered by **SegmentApiTest** under backend api-automation/ on main; the results it asserts don't change.", ""},
		{"covered by a made-up class", "Not needed: covered by SegmentApiTest and PlannerMadeUpTest under backend api-automation/ on main; the results they assert don't change.", "names tests that aren't on CBX1/backend main under api-automation/src/test/java/: PlannerMadeUpTest"},
		{"covered by a unit test outside the suite", "Not needed: covered by PlannerTest under backend api-automation/ on main; the results it asserts don't change.", "aren't on CBX1/backend main under api-automation/src/test/java/: PlannerTest"},
		{"covered by a class only a helper's name starts with", "Not needed: covered by CampaignTest under backend api-automation/ on main; the results it asserts don't change.", "under api-automation/src/test/java/: CampaignTest"},
		{"covered by a path that moved", "Not needed: covered by src/test/java/com/api/tests/old/SegmentApiTest.java on main; the results it asserts don't change.", "under api-automation/src/test/java/: src/test/java/com/api/tests/old/SegmentApiTest.java"},
		{"covered by a made-up path", "Not needed: covered by src/test/java/com/api/tests/NoSuchApiTest.java on main; the results it asserts don't change.", "src/test/java/com/api/tests/NoSuchApiTest.java, NoSuchApiTest"},
		{"covered, naming nothing", "Not needed: covered by the existing segment tests on main; the results they assert don't change.", "says it's covered but names no test: name an api-automation test class (CampaignDeleteConfirmTest)"},
		{"existing tests, naming nothing", "Not needed: existing tests already exercise this endpoint from end to end, so nothing new.", "names no test"},
		{"a word in capitals isn't a test", "Not needed: covered by the SUBMIT path the AUDIT job runs on main every single day.", "names no test"},
		{"the unreachable form", "Not needed: the suite can't reach it. It runs only in the nightly Temporal cron on prod.", ""},
		{"unreachable, curly", "Not needed: the suite can’t reach it, since the webhook needs a signed vendor callback.", ""},
		{"blocked", "Not needed: blocked on the QA org having no LinkedIn ad account to post from.", ""},
		{"tests to follow", "Tests to follow.", "promises a test"},
		{"a promise long enough", "Not needed for now; the api-automation test will be added in a separate PR next week.", `promises a test ("will be added")`},
		{"a TODO", "TODO: write the api-automation test for the planner timeout and link it here.", `promises a test ("TODO")`},
		{"a follow-up", "Not needed: a follow up ticket covers writing the test for this endpoint soon.", `promises a test ("follow up")`},
		{"later", "Not needed: the suite reaches it, and we will write the test for it later on.", `promises a test ("later")`},
		{"N/A", "N/A", "gives no reason"},
		{"bare not needed", "Not needed.", "gives no reason"},
		{"none in a list", "- None", "gives no reason"},
		{"empty", "\n\n", "gives no reason"},
		{"too short", "Not needed: pure refactor of the planner.", "gives a reason of 5 words; it takes at least 8"},
		{"the template left in", "Not needed: pure refactor. <What stays the same>; no result the suite can see changes.", "still has the template's placeholder <What stays the same>"},
		{"none of the three", "Not needed: this is a small change to the planner and it is quite safe to ship.", "gives none of the three reasons"},
	} {
		gh := &fakeGH{}
		got := (Env{GH: gh.run, Clones: clones}).reasonWhy(ctx, c.text, backendTest)
		if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%s: reasonWhy = %q, want %q", c.name, got, c.want)
		}
		if c.want == "" && len(gh.calls) != 0 {
			t.Errorf("%s: gh ran with every test in the clone: %q", c.name, gh.calls)
		}
	}
}

func TestATestMissingFromTheCloneIsFetchedOnce(t *testing.T) {
	ctx := context.Background()
	upstream := t.TempDir()
	git(t, upstream, "init", "-q", "-b", "main")
	commitFiles(t, upstream, "api-automation/src/test/java/com/api/tests/SegmentApiTest.java", "application/src/test/java/PlannerTest.java")
	clones := t.TempDir()
	git(t, clones, "clone", "-q", upstream, "backend")
	commitFiles(t, upstream, "api-automation/src/test/java/com/api/tests/ResearchCitationStatusTest.java")

	gh := &fakeGH{}
	env := Env{GH: gh.run, Clones: clones}
	missing, err := env.notOnMain(ctx, "CBX1/backend", apiTestDir, []string{"SegmentApiTest", "ResearchCitationStatusTest"})
	if err != nil || len(missing) != 0 {
		t.Errorf("a test merged since the clone last fetched: missing %q, %v", missing, err)
	}
	missing, err = env.notOnMain(ctx, "CBX1/backend", apiTestDir, []string{"ResearchCitationStatusTest", "MadeUpApiTest", "PlannerTest"})
	if err != nil || !slices.Equal(missing, []string{"MadeUpApiTest", "PlannerTest"}) {
		t.Errorf("a made-up test and one outside api-automation/: missing %q, %v", missing, err)
	}
	if len(gh.calls) != 0 {
		t.Errorf("gh ran after a fetch that worked: %q", gh.calls)
	}
}

func TestAFetchThatFailsAsksGH(t *testing.T) {
	ctx := context.Background()
	clones := t.TempDir()
	stale := mainClone(t, clones, "backend", "api-automation/src/test/java/com/api/tests/SegmentApiTest.java")
	git(t, stale, "remote", "add", "origin", filepath.Join(t.TempDir(), "gone"))
	gh := &fakeGH{tree: apiMain}
	env := Env{GH: gh.run, Clones: clones}
	missing, err := env.notOnMain(ctx, "CBX1/backend", apiTestDir, []string{"SegmentApiTest", "CampaignDeleteConfirmTest", "MadeUpApiTest"})
	if err != nil || !slices.Equal(missing, []string{"MadeUpApiTest"}) {
		t.Errorf("a stale clone that can't fetch, then gh: missing %q, %v", missing, err)
	}
	if want := []string{"api repos/CBX1/backend/git/trees/main:api-automation/src/test/java?recursive=1 --jq .tree[].path"}; !slices.Equal(gh.calls, want) {
		t.Errorf("gh calls = %q, want %q", gh.calls, want)
	}
	env.GH = (&fakeGH{fail: true}).run
	missing, err = env.notOnMain(ctx, "CBX1/backend", apiTestDir, []string{"SegmentApiTest", "CampaignDeleteConfirmTest"})
	if err != nil || !slices.Equal(missing, []string{"CampaignDeleteConfirmTest"}) {
		t.Errorf("gh failing too keeps the clone's answer: missing %q, %v", missing, err)
	}
}

func TestWithNoCloneGHListsMain(t *testing.T) {
	ctx := context.Background()
	gh := &fakeGH{tree: apiMain}
	env := Env{GH: gh.run, Clones: t.TempDir()}
	missing, err := env.notOnMain(ctx, "CBX1/frontend", "", []string{"tests/test-research-record.spec.ts", "tests/test-made-up.spec.ts"})
	if err != nil || !slices.Equal(missing, []string{"tests/test-made-up.spec.ts"}) {
		t.Errorf("gh's tree of frontend main: missing %q, %v", missing, err)
	}
	if want := []string{"api repos/CBX1/frontend/git/trees/main?recursive=1 --jq .tree[].path"}; !slices.Equal(gh.calls, want) {
		t.Errorf("gh calls = %q, want %q", gh.calls, want)
	}
	gh = &fakeGH{tree: apiMain}
	env.GH = gh.run
	missing, err = env.notOnMain(ctx, "CBX1/backend", apiTestDir, []string{"CampaignDeleteConfirmTest", "src/test/java/com/api/tests/segment/SegmentApiTest.java", "PlannerTest"})
	if err != nil || !slices.Equal(missing, []string{"PlannerTest"}) {
		t.Errorf("gh's tree of backend's api-automation/: missing %q, %v", missing, err)
	}
	if want := []string{"api repos/CBX1/backend/git/trees/main:api-automation/src/test/java?recursive=1 --jq .tree[].path"}; !slices.Equal(gh.calls, want) {
		t.Errorf("gh calls = %q, want %q", gh.calls, want)
	}
	gh = &fakeGH{fail: true}
	if got := (Env{GH: gh.run}).reasonWhy(ctx, "Not needed: covered by SegmentApiTest under backend api-automation/ on main; the results it asserts don't change.", apiTest); !strings.Contains(got, "couldn't look for on CBX1/backend main under api-automation/src/test/java/ (HTTP 502") {
		t.Errorf("gh failing to list main: %q", got)
	}
}

func TestALinkHoldsOnlyOpenOrMergedLinkingBackWithItsTest(t *testing.T) {
	ctx := context.Background()
	self := "CBX1/python-backend#1643"
	test := []string{apiFile}
	for _, c := range []struct {
		name   string
		nums   []string
		linked map[string]linkedPR
		want   string // in the why; "" holds
	}{
		{"open, linking back by URL, adding its test", []string{"7776"}, map[string]linkedPR{"7776": {"OPEN", "For https://github.com/CBX1/python-backend/pull/1643, which removes the flag.", test}}, ""},
		{"merged, linking back by reference, changing a test", []string{"7776"}, map[string]linkedPR{"7776": {"MERGED", "API test for cbx1/python-backend#1643 (CB-1).", []string{"modified api-automation/src/test/java/com/api/tests/segment/SegmentApiTest.java"}}}, ""},
		{"closed without merging", []string{"7002"}, map[string]linkedPR{"7002": {"CLOSED", "API test for CBX1/python-backend#1643.", test}}, "CBX1/backend#7002 is closed without merging"},
		{"open, linking another PR", []string{"7776"}, map[string]linkedPR{"7776": {"OPEN", "For CBX1/python-backend#16431 and https://github.com/CBX1/python-backend/pull/164.", test}}, "CBX1/backend#7776 doesn't link back to CBX1/python-backend#1643"},
		{"open, linking back only in a comment", []string{"7776"}, map[string]linkedPR{"7776": {"OPEN", "<!-- CBX1/python-backend#1643 -->", test}}, "doesn't link back"},
		{"open, linking back, with no api test", []string{"7776"}, map[string]linkedPR{"7776": {"OPEN", "For CBX1/python-backend#1643.", []string{"modified application/src/main/java/Planner.java", "added application/src/test/java/PlannerTest.java"}}}, "CBX1/backend#7776 adds or changes no test under api-automation/src/test/java/com/api/tests/"},
		{"open, linking back, only removing a test", []string{"7776"}, map[string]linkedPR{"7776": {"OPEN", "For CBX1/python-backend#1643.", []string{"removed api-automation/src/test/java/com/api/tests/segment/SegmentApiTest.java"}}}, "adds or changes no test"},
		{"no such PR", []string{"9"}, nil, "ox couldn't read CBX1/backend#9 (gh: GraphQL"},
		{"a closed one, then one that holds", []string{"7002", "7776"}, map[string]linkedPR{"7002": {"CLOSED", "", test}, "7776": {"OPEN", "CBX1/python-backend#1643", test}}, ""},
		{"two that don't", []string{"7002", "7776"}, map[string]linkedPR{"7002": {"CLOSED", "", test}, "7776": {"OPEN", "", test}}, "its CBX1/backend link doesn't hold: CBX1/backend#7002 is closed without merging: link the backend PR that's open or merged; CBX1/backend#7776 doesn't link back"},
	} {
		gh := &fakeGH{linked: c.linked}
		got := (Env{GH: gh.run}).linkWhy(ctx, c.nums, self)
		if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%s: linkWhy = %q, want %q", c.name, got, c.want)
		}
	}
	gh := &fakeGH{}
	if got := (Env{GH: gh.run}).linkWhy(ctx, []string{"7776"}, ""); !strings.Contains(got, "isn't open yet") || len(gh.calls) != 0 {
		t.Errorf("a PR not open yet: %q, gh calls %q", got, gh.calls)
	}
}

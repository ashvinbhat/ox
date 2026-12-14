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
	mainClone(t, clones, "api-automation", "src/test/java/com/api/tests/segment/SegmentApiTest.java", "src/test/java/com/api/tests/campaign/CampaignFlowIT.java", "src/test/java/com/api/tests/campaign/CampaignTestData.java")
	gh := &fakeGH{}
	env := Env{GH: gh.run, Clones: clones}
	for _, c := range []struct {
		name, text string
		want       string // in the why; "" holds
	}{
		{"the refactor form", "Not needed: pure refactor. PlanStep takes the planner's loop as it was; no result the suite can see changes.", ""},
		{"a refactor said another way", "No behaviour change: the service is split in two and every response stays the same as before.", ""},
		{"the covered form", "Not needed: covered by SegmentApiTest, CampaignFlowIT on api-automation main; the results they assert don't change.", ""},
		{"covered by a path", "- Not needed: covered by `src/test/java/com/api/tests/segment/SegmentApiTest.java#create`; the results it asserts don't change.", ""},
		{"covered in bold", "**Not needed:** covered by **SegmentApiTest** on api-automation main; the results it asserts don't change.", ""},
		{"covered by a made-up class", "Not needed: covered by SegmentApiTest and PlannerMadeUpTest on api-automation main; the results they assert don't change.", "names tests that aren't on CBX1/api-automation main: PlannerMadeUpTest"},
		{"covered by a class only a helper's name starts with", "Not needed: covered by CampaignTest on api-automation main; the results it asserts don't change.", "aren't on CBX1/api-automation main: CampaignTest"},
		{"covered by a path that moved", "Not needed: covered by src/test/java/com/api/tests/old/SegmentApiTest.java on main; the results it asserts don't change.", "aren't on CBX1/api-automation main: src/test/java/com/api/tests/old/SegmentApiTest.java"},
		{"covered by a made-up path", "Not needed: covered by src/test/java/com/api/tests/NoSuchApiTest.java on main; the results it asserts don't change.", "src/test/java/com/api/tests/NoSuchApiTest.java, NoSuchApiTest"},
		{"covered, naming nothing", "Not needed: covered by the existing segment tests on main; the results they assert don't change.", "says it's covered but names no test: name an api-automation test class"},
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
		got := env.reasonWhy(ctx, c.text, apiTest)
		if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%s: reasonWhy = %q, want %q", c.name, got, c.want)
		}
	}
	if len(gh.calls) != 0 {
		t.Errorf("gh ran with a clone to read: %q", gh.calls)
	}
}

func TestATestMissingFromTheCloneIsFetchedOnce(t *testing.T) {
	ctx := context.Background()
	upstream := t.TempDir()
	git(t, upstream, "init", "-q", "-b", "main")
	commitFiles(t, upstream, "src/test/java/com/api/tests/SegmentApiTest.java")
	clones := t.TempDir()
	git(t, clones, "clone", "-q", upstream, "api-automation")
	commitFiles(t, upstream, "src/test/java/com/api/tests/ResearchCitationStatusTest.java")

	env := Env{GH: (&fakeGH{}).run, Clones: clones}
	missing, err := env.notOnMain(ctx, "CBX1/api-automation", []string{"SegmentApiTest", "ResearchCitationStatusTest"})
	if err != nil || len(missing) != 0 {
		t.Errorf("a test merged since the clone last fetched: missing %q, %v", missing, err)
	}
	missing, err = env.notOnMain(ctx, "CBX1/api-automation", []string{"ResearchCitationStatusTest", "MadeUpApiTest"})
	if err != nil || !slices.Equal(missing, []string{"MadeUpApiTest"}) {
		t.Errorf("a made-up test: missing %q, %v", missing, err)
	}
}

func TestWithNoCloneGHListsMain(t *testing.T) {
	ctx := context.Background()
	gh := &fakeGH{tree: apiMain}
	env := Env{GH: gh.run, Clones: t.TempDir()}
	missing, err := env.notOnMain(ctx, "CBX1/frontend", []string{"tests/test-research-record.spec.ts", "tests/test-made-up.spec.ts"})
	if err != nil || !slices.Equal(missing, []string{"tests/test-made-up.spec.ts"}) {
		t.Errorf("gh's tree of frontend main: missing %q, %v", missing, err)
	}
	if want := []string{"api repos/CBX1/frontend/git/trees/main?recursive=1 --jq .tree[].path"}; !slices.Equal(gh.calls, want) {
		t.Errorf("gh calls = %q, want %q", gh.calls, want)
	}
	gh = &fakeGH{fail: true}
	if got := (Env{GH: gh.run}).reasonWhy(ctx, "Not needed: covered by SegmentApiTest on api-automation main; the results it asserts don't change.", apiTest); !strings.Contains(got, "couldn't look for on CBX1/api-automation main (HTTP 502") {
		t.Errorf("gh failing to list main: %q", got)
	}
}

func TestALinkHoldsOnlyOpenOrMergedAndLinkingBack(t *testing.T) {
	ctx := context.Background()
	self := "CBX1/backend#7776"
	for _, c := range []struct {
		name   string
		nums   []string
		linked map[string]linkedPR
		want   string // in the why; "" holds
	}{
		{"open, linking back by URL", []string{"1069"}, map[string]linkedPR{"1069": {"OPEN", "Backend: https://github.com/CBX1/backend/pull/7776, which removes the flag."}}, ""},
		{"merged, linking back by reference", []string{"1069"}, map[string]linkedPR{"1069": {"MERGED", "API test for cbx1/backend#7776 (CB-1)."}}, ""},
		{"closed without merging", []string{"1002"}, map[string]linkedPR{"1002": {"CLOSED", "API test for CBX1/backend#7776."}}, "CBX1/api-automation#1002 is closed without merging"},
		{"open, linking another PR", []string{"1069"}, map[string]linkedPR{"1069": {"OPEN", "API test for CBX1/backend#77761 and https://github.com/CBX1/backend/pull/777."}}, "CBX1/api-automation#1069 doesn't link back to CBX1/backend#7776"},
		{"open, linking back only in a comment", []string{"1069"}, map[string]linkedPR{"1069": {"OPEN", "<!-- CBX1/backend#7776 -->"}}, "doesn't link back"},
		{"no such PR", []string{"9"}, nil, "ox couldn't read CBX1/api-automation#9 (gh: GraphQL"},
		{"a closed one, then one that holds", []string{"1002", "1069"}, map[string]linkedPR{"1002": {"CLOSED", ""}, "1069": {"OPEN", "CBX1/backend#7776"}}, ""},
		{"two that don't", []string{"1002", "1069"}, map[string]linkedPR{"1002": {"CLOSED", ""}, "1069": {"OPEN", ""}}, "closed without merging: link the test PR that's open or merged; CBX1/api-automation#1069 doesn't link back"},
	} {
		gh := &fakeGH{linked: c.linked}
		got := (Env{GH: gh.run}).linkWhy(ctx, c.nums, self)
		if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%s: linkWhy = %q, want %q", c.name, got, c.want)
		}
	}
	gh := &fakeGH{}
	if got := (Env{GH: gh.run}).linkWhy(ctx, []string{"1069"}, ""); !strings.Contains(got, "isn't open yet") || len(gh.calls) != 0 {
		t.Errorf("a PR not open yet: %q, gh calls %q", got, gh.calls)
	}
}

package readygate

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// test is a test a PR owes, and the section that says why it has none.
type test struct {
	title   string // the section's heading, lowercase: "api automation"
	heading string // as messages write it
	lacks   string // what the PR lacks when that section is all it has
	none    string // why, when it has no section either
	repo    string // where a test named as cover must be, on main
	dir     string // the folder of repo it must be under; "" for anywhere
	where   string // repo's main and dir, as messages write it
	names   func(text string) []string
	example string // what a covered reason names
}

const (
	backendRepo = "CBX1/backend"
	// apiTestDir is where a test named as cover must be on backend main.
	apiTestDir = "api-automation/src/test/java"
	apiWhere   = "CBX1/backend main under " + apiTestDir + "/"
	apiExample = "an api-automation test class (CampaignDeleteConfirmTest) or its " + apiTestDir + "/…java path"
	noSection  = ` and has no "## API automation" section saying why none is needed`
)

var (
	// backendTest is a CBX1/backend PR's: in its own diff.
	backendTest = &test{
		title:   "api automation",
		heading: "## API automation",
		lacks:   "its diff adds or changes no test under " + APITests,
		none:    "its diff adds or changes no test under " + APITests + "," + noSection,
		repo:    backendRepo,
		dir:     apiTestDir,
		where:   apiWhere,
		names:   apiNames,
		example: apiExample,
	}
	// apiTest is python-backend's, hermes's and the frontend's
	// typescript-backend code's: in a linked CBX1/backend PR.
	apiTest = &test{
		title:   "api automation",
		heading: "## API automation",
		lacks:   "its body links no CBX1/backend PR that adds its api-automation test",
		none:    "its body links no CBX1/backend PR that adds its api-automation test (github.com/CBX1/backend/pull/<n> or CBX1/backend#<n>)," + noSection,
		repo:    backendRepo,
		dir:     apiTestDir,
		where:   apiWhere,
		names:   apiNames,
		example: apiExample,
	}
	e2eTest = &test{
		title:   "e2e",
		heading: "## E2E",
		lacks:   "it adds or changes no Playwright spec under tests/ (*.spec.ts) in its own diff",
		none:    `it adds or changes no Playwright spec under tests/ (*.spec.ts) in its own diff, and its body has no "## E2E" section saying why none is needed`,
		repo:    "CBX1/frontend",
		where:   "CBX1/frontend main",
		names:   specNames,
		example: "its Playwright spec as tests/<name>.spec.ts",
	}
)

// comment is an HTML comment: a template's hint, never the PR's words.
var comment = regexp.MustCompile(`(?s)<!--.*?-->`)

var (
	// backendLink is a CBX1/backend PR: its URL or CBX1/backend#<n>.
	backendLink = regexp.MustCompile(`(?i)github\.com/CBX1/backend/pull/([0-9]+)|\bCBX1/backend#([0-9]+)`)
	// lockedLink is a PR in the standalone api-automation repo, locked on
	// 2026-12-19: a link there no longer counts.
	lockedLink = regexp.MustCompile(`(?i)github\.com/CBX1/api-automation/pull/([0-9]+)|\bCBX1/api-automation#([0-9]+)`)
)

// maxLinks bounds the PRs one check reads.
const maxLinks = 3

// links are the PRs body links as re finds them, by number, the first
// maxLinks of them.
func links(body string, re *regexp.Regexp) []string {
	var nums []string
	for _, m := range re.FindAllStringSubmatch(comment.ReplaceAllString(body, ""), -1) {
		if n := m[1] + m[2]; !slices.Contains(nums, n) && len(nums) < maxLinks {
			nums = append(nums, n)
		}
	}
	return nums
}

// lockedWhy refuses a link to the locked api-automation repo, saying where
// the test goes now.
func lockedWhy(nums []string, goes string) string {
	refs := make([]string, len(nums))
	for i, n := range nums {
		refs[i] = "CBX1/api-automation#" + n
	}
	return "it links " + strings.Join(refs, ", ") + `, but CBX1/api-automation has been locked since 2026-12-19 and a link there no longer counts: ` + goes + `. If no test is needed, take the link out and say why in "## API automation"`
}

// backendWhy is what a CBX1/backend PR changing files lacks, "" for
// nothing: a test under APITests in its own diff, else a reason that holds.
// A link to the locked repo is refused.
func (e Env) backendWhy(ctx context.Context, files []File, body string) string {
	if APITest(files) != "" {
		return ""
	}
	if nums := links(body, lockedLink); len(nums) > 0 {
		return lockedWhy(nums, "add the test under api-automation/ in this PR, at "+APITests)
	}
	return e.sectionWhy(ctx, body, backendTest)
}

// apiWhy is what a PR whose test lives in a CBX1/backend PR lacks, "" for
// nothing: a linked backend PR that holds, else a reason that does. A link
// to the locked repo is refused.
func (e Env) apiWhy(ctx context.Context, body, self string) string {
	var linked string
	if nums := links(body, backendLink); len(nums) > 0 {
		if linked = e.linkWhy(ctx, nums, self); linked == "" {
			return ""
		}
	}
	if nums := links(body, lockedLink); len(nums) > 0 {
		return both(linked, lockedWhy(nums, "add the test under api-automation/ in a CBX1/backend PR on the same ticket, and link the two PRs both ways"))
	}
	if linked == "" {
		return e.sectionWhy(ctx, body, apiTest)
	}
	why, has := e.reasonsWhy(ctx, body, apiTest)
	switch {
	case !has:
		return both(linked, `its body has no "## API automation" section saying why none is needed`)
	case why == "":
		return ""
	}
	return both(linked, `its "## API automation" section `+why)
}

// both is two whys as one, either of them "".
func both(a, b string) string {
	if a == "" || b == "" {
		return a + b
	}
	return a + "; and " + b
}

// linkWhy reads each linked CBX1/backend PR: "" once one is open or
// merged, links back to self, and adds or changes a test under APITests.
func (e Env) linkWhy(ctx context.Context, nums []string, self string) string {
	if self == "" {
		return "it links a CBX1/backend PR for its test, which can't link back to a PR that isn't open yet. Open it as a draft (--draft), link the backend PR back to it, then gh pr ready"
	}
	var whys []string
	for _, n := range nums {
		ref := backendRepo + "#" + n
		out, err := e.GH(ctx, "", "pr", "view", n, "-R", backendRepo, "--json", "state,body")
		if err != nil {
			whys = append(whys, "ox couldn't read "+ref+" (gh: "+err.Error()+")")
			continue
		}
		var v struct {
			State string `json:"state"`
			Body  string `json:"body"`
		}
		if json.Unmarshal([]byte(out), &v) != nil {
			whys = append(whys, "ox couldn't read what gh said about "+ref)
			continue
		}
		if v.State != "OPEN" && v.State != "MERGED" {
			whys = append(whys, ref+" is closed without merging: link the backend PR that's open or merged")
			continue
		}
		if !linksBack(v.Body, self) {
			whys = append(whys, ref+" doesn't link back to "+self+": add this PR's URL or "+self+" to its body")
			continue
		}
		files, err := prFiles(ctx, e.GH, "", backendRepo, n)
		if err != nil {
			whys = append(whys, "ox couldn't read "+ref+"'s files (gh: "+err.Error()+")")
			continue
		}
		if APITest(files) == "" {
			whys = append(whys, ref+" adds or changes no test under "+APITests)
			continue
		}
		return ""
	}
	return "its CBX1/backend link doesn't hold: " + strings.Join(whys, "; ")
}

// linksBack says body links the PR self (CBX1/python-backend#123): its URL
// or CBX1/python-backend#123.
func linksBack(body, self string) bool {
	repo, n, ok := strings.Cut(self, "#")
	if !ok || n == "" {
		return false
	}
	q, n := regexp.QuoteMeta(repo), regexp.QuoteMeta(n)
	return regexp.MustCompile(`(?i)github\.com/` + q + `/pull/` + n + `\b|\b` + q + `#` + n + `\b`).MatchString(comment.ReplaceAllString(body, ""))
}

// sectionWhy is what body lacks for t when its only way out is a section
// saying why there is no test: "" once one of its t sections holds.
func (e Env) sectionWhy(ctx context.Context, body string, t *test) string {
	why, has := e.reasonsWhy(ctx, body, t)
	switch {
	case !has:
		return t.none
	case why == "":
		return ""
	}
	return t.lacks + `, and its "` + t.heading + `" section ` + why
}

// reasonsWhy is "" once one of body's t sections holds, else what's wrong
// with the first; has says body has one.
func (e Env) reasonsWhy(ctx context.Context, body string, t *test) (why string, has bool) {
	secs := Sections(body, t.title)
	for _, s := range secs {
		w := e.reasonWhy(ctx, s, t)
		if w == "" {
			return "", true
		}
		if why == "" {
			why = w
		}
	}
	return why, len(secs) > 0
}

// heading is a markdown heading: its level and its text.
var heading = regexp.MustCompile(`^ {0,3}(#{1,6})\s+(.*?)\s*#*\s*$`)

// Sections are the texts of body's sections titled title, at any level
// from ## down and in any case, read at the top level or inside a folded
// <details>. Each runs to the next heading of its level or higher, or to
// </details>.
func Sections(body, title string) []string {
	var out []string
	var cur *strings.Builder
	level, fence := 0, false
	end := func() {
		if cur != nil {
			out = append(out, cur.String())
			cur = nil
		}
	}
	body = strings.TrimSuffix(comment.ReplaceAllString(strings.ReplaceAll(body, "\r\n", "\n"), ""), "\n")
	for line := range strings.SplitSeq(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fence = !fence
		} else if !fence {
			if m := heading.FindStringSubmatch(line); m != nil {
				n := len(m[1])
				if cur != nil && n <= level {
					end()
				}
				if cur == nil && n >= 2 && titled(m[2], title) {
					cur, level = &strings.Builder{}, n
					continue
				}
			}
			if i := strings.Index(strings.ToLower(line), "</details>"); i >= 0 && cur != nil {
				cur.WriteString(line[:i])
				end()
				continue
			}
		}
		if cur != nil {
			cur.WriteString(line + "\n")
		}
	}
	end()
	return out
}

// titled says a heading's text is title, or starts with it as a word.
func titled(text, title string) bool {
	t := strings.ToLower(strings.Trim(strings.NewReplacer("*", "", "_", "", "`", "").Replace(text), " :"))
	t = strings.ReplaceAll(t, "api-automation", "api automation")
	rest, ok := strings.CutPrefix(t, title)
	return ok && (rest == "" || !isWordByte(rest[0]))
}

func isWordByte(b byte) bool {
	return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

var (
	// placeholder is a template's <What stays the same>, left unfilled.
	placeholder = regexp.MustCompile(`<[A-Z][^<>\n]*>`)
	// tag is an HTML tag (<details>, <br>), not words.
	tag = regexp.MustCompile(`</?[a-zA-Z][^<>\n]*>`)
	// lead is the "API automation: Not needed:" a reason may open with.
	lead = regexp.MustCompile(`(?i)^(?:(?:api[- ]automation|e2e)\s*[:\-–—]\s*)?not\s+(?:needed|required)\b[\s:.,;\-–—]*`)
	// promise is a test promised for later, not a reason why none.
	promise = regexp.MustCompile(`(?i)\b(?:todo|tbd|follow[- ]?ups?|later|will add|to be added|will be added|next pr|separate pr|to follow|will follow)\b`)
	// bare is a reason of one word or phrase that says nothing.
	bare = regexp.MustCompile(`(?i)^(?:n/?a|none|no|nil|not needed|not required|not applicable)$`)

	refactorWords    = regexp.MustCompile(`(?i)\brefactor|\bno behaviou?r(?:al)? change|\bno observable\b|\bunchanged\b|\bsame results?\b`)
	coveredWords     = regexp.MustCompile(`(?i)\bcovered by\b|\bexisting (?:api[- ]automation |e2e |playwright )?tests?\b|\balready cover`)
	unreachableWords = regexp.MustCompile(`(?i)\bcan'?t reach\b|\bcan ?not reach\b|\bcan ?not be tested\b|\bcan'?t be tested\b|\bnot reachable\b|\bblocked\b|\bonly in prod|\bneeds a third[- ]party account\b`)
)

// minWords is the shortest reason that can say what stays the same, what
// covers it or what blocks the suite.
const minWords = 8

// reasonWhy is what's wrong with text as the reason a PR has no t test,
// "" when it holds: a pure refactor, cover by tests that are on t's repo's
// main, or what the suite can't reach. A promise, a bare N/A, an unfilled
// placeholder or a reason under minWords words never holds.
func (e Env) reasonWhy(ctx context.Context, text string, t *test) string {
	if p := placeholder.FindString(text); p != "" {
		return "still has the template's placeholder " + p + ": write the reason out"
	}
	words := strings.Fields(strings.NewReplacer("’", "'", "`", " ", "*", " ", "_", " ", ">", " ").Replace(tag.ReplaceAllString(text, " ")))
	for len(words) > 0 && strings.Trim(words[0], "-+") == "" {
		words = words[1:]
	}
	clean := strings.Join(words, " ")
	if clean == "" || bare.MatchString(strings.Trim(clean, " .!")) {
		return "gives no reason"
	}
	if p := promise.FindString(clean); p != "" {
		return `promises a test ("` + p + `") instead of saying why none is needed`
	}
	reason := lead.ReplaceAllString(clean, "")
	if n := len(strings.Fields(reason)); n < minWords {
		return "gives a reason of " + strconv.Itoa(n) + " words; it takes at least " + strconv.Itoa(minWords) + " to say why"
	}
	switch {
	case coveredWords.MatchString(reason):
		names := t.names(reason)
		if len(names) == 0 {
			return "says it's covered but names no test: name " + t.example
		}
		missing, err := e.notOnMain(ctx, t.repo, t.dir, names)
		if err != nil {
			return "names tests ox couldn't look for on " + t.where + " (" + err.Error() + ")"
		}
		if len(missing) > 0 {
			return "names tests that aren't on " + t.where + ": " + strings.Join(missing, ", ")
		}
		return ""
	case refactorWords.MatchString(reason), unreachableWords.MatchString(reason):
		return ""
	}
	return "gives none of the three reasons: a pure refactor, covered by tests it names, or what the suite can't reach"
}

var (
	// className is a test class: FooTest, FooTests, FooIT.
	className = regexp.MustCompile(`\b[A-Z]\w+(?:Test|Tests|IT)\b`)
	// javaPath is a test's path under api-automation/.
	javaPath = regexp.MustCompile(`\bsrc/test/[\w./-]+\.java\b`)
	// specPath is a Playwright spec's path in the frontend.
	specPath = regexp.MustCompile(`\btests/[\w./-]+?\.spec\.ts\b`)
)

// apiNames are the api-automation tests a reason names: classes and
// src/test paths. A word in capitals (SUBMIT, AUDIT) isn't a class.
func apiNames(text string) []string {
	var out []string
	for _, p := range javaPath.FindAllString(text, -1) {
		out = appendNew(out, p)
	}
	for _, c := range className.FindAllString(text, -1) {
		if strings.ToUpper(c) != c {
			out = appendNew(out, c)
		}
	}
	return out
}

// specNames are the Playwright specs a reason names.
func specNames(text string) []string {
	var out []string
	for _, p := range specPath.FindAllString(text, -1) {
		out = appendNew(out, p)
	}
	return out
}

func appendNew(list []string, s string) []string {
	if slices.Contains(list, s) {
		return list
	}
	return append(list, s)
}

// fetchWait bounds the one fetch a missing test gets.
const fetchWait = 15 * time.Second

// notOnMain are the names not on repo's main under dir ("" for anywhere):
// a path as that file (or a path ending in it), a class as <Name>.java. It
// reads the clone under Clones, fetching main once when a name is missing,
// and asks gh's tree of main when there is no clone, or the clone can't be
// read or fetched.
func (e Env) notOnMain(ctx context.Context, repo, dir string, names []string) ([]string, error) {
	var missing []string
	read := false
	if clone := e.clone(repo); clone != "" {
		if files, err := cloneFiles(ctx, clone, dir); err == nil {
			if missing, read = absent(files, names), true; len(missing) == 0 {
				return nil, nil
			}
			if fetchMain(ctx, clone) {
				if files, err := cloneFiles(ctx, clone, dir); err == nil {
					return absent(files, names), nil
				}
			}
		}
	}
	files, err := e.ghFiles(ctx, repo, dir)
	switch {
	case err == nil:
		return absent(files, names), nil
	case read:
		return missing, nil
	}
	return nil, err
}

// fetchMain fetches clone's main from origin once, within fetchWait.
func fetchMain(ctx context.Context, clone string) bool {
	fctx, cancel := context.WithTimeout(ctx, fetchWait)
	defer cancel()
	cmd := exec.CommandContext(fctx, "git", "-C", clone, "fetch", "-q", "origin", "main")
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	return cmd.Run() == nil
}

// clone is repo's clone under Clones, "" when there is none.
func (e Env) clone(repo string) string {
	_, name, ok := strings.Cut(repo, "/")
	if e.Clones == "" || !ok {
		return ""
	}
	dir := filepath.Join(e.Clones, name)
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return ""
	}
	return dir
}

// cloneFiles are the files under dir on clone's origin/main.
func cloneFiles(ctx context.Context, clone, dir string) ([]string, error) {
	args := []string{"-C", clone, "ls-tree", "-r", "--name-only", "origin/main"}
	if dir != "" {
		args = append(args, "--", dir)
	}
	out, err := exec.CommandContext(ctx, "git", args...).Output()
	if err != nil {
		return nil, err
	}
	return lines(string(out)), nil
}

// ghFiles are the files under dir on repo's main, from gh's tree.
func (e Env) ghFiles(ctx context.Context, repo, dir string) ([]string, error) {
	tree := "main"
	if dir != "" {
		tree += ":" + dir
	}
	out, err := e.GH(ctx, "", "api", "repos/"+repo+"/git/trees/"+tree+"?recursive=1", "--jq", ".tree[].path")
	if err != nil {
		return nil, err
	}
	files := lines(out)
	if dir != "" {
		for i, f := range files {
			files[i] = dir + "/" + f
		}
	}
	return files, nil
}

// absent are the names files don't hold.
func absent(files, names []string) []string {
	var out []string
	for _, n := range names {
		found := slices.ContainsFunc(files, func(f string) bool {
			if strings.Contains(n, "/") {
				return f == n || strings.HasSuffix(f, "/"+n)
			}
			return path.Base(f) == n+".java"
		})
		if !found {
			out = append(out, n)
		}
	}
	return out
}

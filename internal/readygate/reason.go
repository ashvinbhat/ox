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
	names   func(text string) []string
	example string // what a covered reason names
}

var (
	apiTest = &test{
		title:   "api automation",
		heading: "## API automation",
		lacks:   "its body links no api-automation PR",
		none:    `its body links no api-automation PR (github.com/CBX1/api-automation/pull/<n> or CBX1/api-automation#<n>) and has no "## API automation" section saying why none is needed`,
		repo:    "CBX1/api-automation",
		names:   apiNames,
		example: "an api-automation test class (SegmentApiTest) or its src/test/…java path",
	}
	e2eTest = &test{
		title:   "e2e",
		heading: "## E2E",
		lacks:   "it adds or changes no Playwright spec under tests/ (*.spec.ts) in its own diff",
		none:    `it adds or changes no Playwright spec under tests/ (*.spec.ts) in its own diff, and its body has no "## E2E" section saying why none is needed`,
		repo:    "CBX1/frontend",
		names:   specNames,
		example: "its Playwright spec as tests/<name>.spec.ts",
	}
)

// comment is an HTML comment: a template's hint, never the PR's words.
var comment = regexp.MustCompile(`(?s)<!--.*?-->`)

// link is an api-automation PR, as DARS takes one: its URL or
// CBX1/api-automation#<n>.
var link = regexp.MustCompile(`(?i)github\.com/CBX1/api-automation/pull/([0-9]+)|\bCBX1/api-automation#([0-9]+)`)

// maxLinks bounds the api-automation PRs one check reads.
const maxLinks = 3

// links are the api-automation PRs body links, by number, the first
// maxLinks of them.
func links(body string) []string {
	var nums []string
	for _, m := range link.FindAllStringSubmatch(comment.ReplaceAllString(body, ""), -1) {
		if n := m[1] + m[2]; !slices.Contains(nums, n) && len(nums) < maxLinks {
			nums = append(nums, n)
		}
	}
	return nums
}

// Linked says body links an api-automation PR.
func Linked(body string) bool { return len(links(body)) > 0 }

// apiWhy is what a PR owing an api-automation test lacks, "" for nothing:
// a link that holds, else a reason that does.
func (e Env) apiWhy(ctx context.Context, body, self string) string {
	if nums := links(body); len(nums) > 0 {
		return e.linkWhy(ctx, nums, self)
	}
	return e.sectionWhy(ctx, body, apiTest)
}

// linkWhy reads each linked api-automation PR: "" once one is open or
// merged and its body links back to self.
func (e Env) linkWhy(ctx context.Context, nums []string, self string) string {
	if self == "" {
		return "it links its api-automation PR, which can't link back to a PR that isn't open yet. Open it as a draft (--draft), link the api-automation PR back to it, then gh pr ready"
	}
	var whys []string
	for _, n := range nums {
		ref := apiTest.repo + "#" + n
		out, err := e.GH(ctx, "", "pr", "view", n, "-R", apiTest.repo, "--json", "state,body")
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
		switch {
		case v.State != "OPEN" && v.State != "MERGED":
			whys = append(whys, ref+" is closed without merging: link the test PR that's open or merged")
		case !linksBack(v.Body, self):
			whys = append(whys, ref+" doesn't link back to "+self+": add this PR's URL or "+self+" to its body")
		default:
			return ""
		}
	}
	return "its api-automation link doesn't hold: " + strings.Join(whys, "; ")
}

// linksBack says body links the PR self (CBX1/backend#123): its URL or
// CBX1/backend#123.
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
	secs := Sections(body, t.title)
	if len(secs) == 0 {
		return t.none
	}
	var first string
	for _, s := range secs {
		why := e.reasonWhy(ctx, s, t)
		if why == "" {
			return ""
		}
		if first == "" {
			first = why
		}
	}
	return t.lacks + `, and its "` + t.heading + `" section ` + first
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
		missing, err := e.notOnMain(ctx, t.repo, names)
		if err != nil {
			return "names tests ox couldn't look for on " + t.repo + " main (" + err.Error() + ")"
		}
		if len(missing) > 0 {
			return "names tests that aren't on " + t.repo + " main: " + strings.Join(missing, ", ")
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
	// javaPath is a test's path in api-automation.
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

// notOnMain are the names not on repo's main: a path as that file (or a
// path ending in it), a class as <Name>.java anywhere. It reads the clone
// under Clones, fetching main once when a name is missing, else gh's tree
// of main.
func (e Env) notOnMain(ctx context.Context, repo string, names []string) ([]string, error) {
	clone := e.clone(repo)
	files, err := e.mainFiles(ctx, repo, clone)
	if err != nil {
		return nil, err
	}
	missing := absent(files, names)
	if len(missing) > 0 && clone != "" {
		fctx, cancel := context.WithTimeout(ctx, fetchWait)
		defer cancel()
		cmd := exec.CommandContext(fctx, "git", "-C", clone, "fetch", "-q", "origin", "main")
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		if cmd.Run() == nil {
			if files, err = e.mainFiles(ctx, repo, clone); err == nil {
				missing = absent(files, names)
			}
		}
	}
	return missing, nil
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

// mainFiles are the files on repo's main: from clone's origin/main, else
// from gh.
func (e Env) mainFiles(ctx context.Context, repo, clone string) ([]string, error) {
	if clone != "" {
		if out, err := exec.CommandContext(ctx, "git", "-C", clone, "ls-tree", "-r", "--name-only", "origin/main").Output(); err == nil {
			return lines(string(out)), nil
		}
	}
	out, err := e.GH(ctx, "", "api", "repos/"+repo+"/git/trees/main?recursive=1", "--jq", ".tree[].path")
	if err != nil {
		return nil, err
	}
	return lines(out), nil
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

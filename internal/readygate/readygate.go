// Package readygate is Ashvin's rule from 2026-12-11: a PR goes ready for
// review only once its tests are in. A CBX1/backend PR links its
// api-automation PR, with no exception: DARS posts every backend PR without
// one in #dev. python-backend and hermes link theirs or name the narrow
// exception. A frontend PR adds or changes a Playwright spec in its own diff,
// and a change to its typescript-backend code also links an api-automation
// PR or names the exception. A draft never carries the ready-for-review
// label: CI and DARS skip it. The PreToolUse hook (`ox hook ready`), the goal
// engine and the frozen harness all ask it.
package readygate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"path"
	"regexp"
	"slices"
	"strings"
)

// Scope says what a repo's PRs need before ready.
type Scope int

const (
	// Out: no test is asked for (ox, skills, dars, infra-configurations,
	// api-automation itself, any other repo).
	Out Scope = iota
	// In: the api-automation link or the exception line (python-backend,
	// hermes).
	In
	// Backend: the api-automation link alone, unless every changed file is
	// Plain.
	Backend
	// Frontend: a Playwright spec in its own diff, unless every changed file
	// is Plain; typescript-backend code also needs the link or the exception.
	Frontend
)

// ScopeOf is repo's scope; repo is owner/name in any case.
func ScopeOf(repo string) Scope {
	switch strings.ToLower(strings.TrimSuffix(strings.TrimSpace(repo), ".git")) {
	case "cbx1/backend":
		return Backend
	case "cbx1/python-backend", "cbx1/hermes":
		return In
	case "cbx1/frontend":
		return Frontend
	}
	return Out
}

// CBX1 says repo is one of CBX1's, where CI and DARS start on the
// ready-for-review label and skip drafts.
func CBX1(repo string) bool {
	owner, _, ok := strings.Cut(strings.TrimSpace(repo), "/")
	return ok && strings.EqualFold(owner, "cbx1")
}

// File is one file a PR changes.
type File struct {
	Path    string
	Removed bool
}

// Paths are files' paths.
func Paths(files []File) []string {
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = f.Path
	}
	return out
}

// plainTop are top-level folders of docs, tests, CI and agent tooling.
var plainTop = []string{"docs", "doc", "test", "tests", "e2e", ".github", ".circleci", ".buildkite", ".husky", ".agents", ".claude", ".cursor"}

// plainExt are docs and config by extension.
var (
	docsExt   = []string{".md", ".mdx", ".rst", ".adoc", ".txt"}
	configExt = []string{".yml", ".yaml", ".properties", ".toml", ".ini", ".cfg", ".conf"}
)

// docNames are docs by name, wherever they sit.
var docNames = regexp.MustCompile(`^(readme|changelog|license|agents|claude|gemini|contributing)(\..*)?$|^codeowners$`)

// testName is a test file by name: Java's FooTest, FooTests and FooIT, a
// .test or .spec file, Python's and Go's.
var testName = regexp.MustCompile(`[A-Za-z0-9](Test|Tests|IT)\.java$|\.(test|spec)\.[cm]?[jt]sx?$|^test_.*\.py$|_test\.(py|go)$|^conftest\.py$|\.snap$`)

// configName is tooling config by name: a *.config.* file, tsconfig,
// Dockerfiles, Jenkinsfile.
var configName = regexp.MustCompile(`^[^/]+\.config\.[cm]?[jt]s(on)?$|^tsconfig.*\.json$|^dockerfile.*|^jenkinsfile$|^docker-compose.*`)

// Plain says a file is docs, config, CI or a test: nothing an api-automation
// or e2e test would cover. It is DARS's skip for backend PRs, in code. Text
// under src/main/ or the frontend's agentic/ is read at runtime, so it isn't
// docs; package manifests and lockfiles change what runs, so they count.
func Plain(p string) bool {
	p = strings.TrimPrefix(strings.TrimSpace(p), "./")
	base := path.Base(p)
	lower := strings.ToLower(base)
	top, _, nested := strings.Cut(p, "/")
	runtime := strings.Contains("/"+p, "/src/main/") || strings.HasPrefix(p, "agentic/")
	switch {
	case nested && slices.Contains(plainTop, top),
		strings.Contains("/"+p, "/src/test/"), strings.Contains(p, "/__tests__/"),
		testName.MatchString(base),
		docNames.MatchString(lower),
		slices.Contains(docsExt, path.Ext(lower)) && !runtime,
		slices.Contains(configExt, path.Ext(lower)),
		strings.HasPrefix(base, ".") && base != ".",
		configName.MatchString(lower):
		return true
	}
	return false
}

// allPlain says every file is Plain: the skip.
func allPlain(files []File) bool {
	return !slices.ContainsFunc(files, func(f File) bool { return !Plain(f.Path) })
}

// serverCode is the frontend's typescript-backend code: the API routes the
// `api` role serves, the agentic code they and the agentic-worker run, and
// instrumentation.ts, which starts the worker. lib/ is shared with the web
// app and left out.
var serverCode = []string{"app/api/", "agentic/", "instrumentation.ts"}

// Server is the first of files that is typescript-backend code and not a
// test or docs, "" for none.
func Server(files []string) string {
	for _, f := range files {
		f = strings.TrimPrefix(strings.TrimSpace(f), "./")
		if Plain(f) {
			continue
		}
		for _, p := range serverCode {
			if f == p || strings.HasSuffix(p, "/") && strings.HasPrefix(f, p) {
				return f
			}
		}
	}
	return ""
}

// Spec is the first Playwright spec under tests/ the files add or change,
// "" for none.
func Spec(files []File) string {
	for _, f := range files {
		if !f.Removed && strings.HasPrefix(f.Path, "tests/") && strings.HasSuffix(f.Path, ".spec.ts") {
			return f.Path
		}
	}
	return ""
}

// link is an api-automation PR, as DARS takes one: its URL or
// CBX1/api-automation#<n>.
var link = regexp.MustCompile(`(?i)github\.com/CBX1/api-automation/pull/[0-9]+|\bCBX1/api-automation#[0-9]+`)

// notNeeded is the exception's line, and covered the tests it must name.
var (
	notNeeded = regexp.MustCompile(`(?i)^api automation:\s*not needed\b(.*)$`)
	covered   = regexp.MustCompile(`(?i)\bcovered by\s+\S`)
)

// Linked says body links an api-automation PR.
func Linked(body string) bool { return link.MatchString(body) }

// Excepted says body has a line that starts "API automation: not needed" and
// names the tests that cover it ("Covered by …"), as plain text, a list
// item, a quote or in bold.
func Excepted(body string) bool {
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimLeft(strings.ReplaceAll(line, "**", ""), " \t>-*+\"'")
		if m := notNeeded.FindStringSubmatch(strings.TrimSpace(line)); m != nil && covered.MatchString(m[1]) {
			return true
		}
	}
	return false
}

const (
	noLink      = `its body links no api-automation PR and has no "API automation: not needed. Covered by …" line`
	noBackend   = `its body links no api-automation PR (github.com/CBX1/api-automation/pull/<n> or CBX1/api-automation#<n>); on backend only the link passes, so DARS doesn't post it in #dev`
	noSpec      = `it adds or changes no Playwright spec under tests/ (*.spec.ts) in its own diff`
	draftLabel  = `it's a draft, and a draft never carries the ready-for-review label: CI and DARS skip it. Mark it ready first (gh pr ready, in the same command before the label is fine)`
	newDraftWhy = `a draft never carries the ready-for-review label: CI and DARS skip it. Open it as a draft without the label`
)

// need is what a PR of scope with files and body still lacks, "" for
// nothing.
func need(scope Scope, files []File, body string) string {
	switch scope {
	case In:
		if !Linked(body) && !Excepted(body) {
			return noLink
		}
	case Backend:
		if !allPlain(files) && !Linked(body) {
			return noBackend
		}
	case Frontend:
		if allPlain(files) {
			return ""
		}
		var whys []string
		if Spec(files) == "" {
			whys = append(whys, noSpec)
		}
		if f := Server(Paths(files)); f != "" && !Linked(body) && !Excepted(body) {
			whys = append(whys, "it touches typescript-backend code ("+f+") and "+noLink)
		}
		return strings.Join(whys, "; and ")
	}
	return ""
}

// Denied is a ready move the rule refuses: which PR, and why.
type Denied struct {
	PR  string // CBX1/backend#123, or what stands for it
	Why string
}

func (d *Denied) Error() string { return d.PR + " can't go ready for review: " + d.Why + "." }

// HowTo is what a thread does about a Denied.
const HowTo = `Ashvin's rule: a PR goes ready for review only once its tests are in.
- CBX1/backend: the body links its api-automation PR ("API automation: https://github.com/CBX1/api-automation/pull/<n>", or CBX1/api-automation#<n>). Only the link passes: DARS posts every backend PR without one in #dev. The one skip: every changed file is docs, config, CI or tests.
- CBX1/python-backend and hermes: the same link, or the narrow exception line "API automation: not needed. Covered by <tests>; integration tests: <tests>." It needs all four: the fix is trivial, api-automation tests on main already cover the path, the PR adds real integration tests, and an api-automation test would add nothing. Unsure means write the test.
- CBX1/frontend: the PR's own diff adds or changes a Playwright spec under tests/ (*.spec.ts), unless every changed file is docs, config, CI or tests. A change to typescript-backend code (app/api/, agentic/, instrumentation.ts) also needs the link or the exception line.
Write the api-automation test in an api-automation worktree on the same CB ticket, open its PR, and link the two PRs both ways.
Until then the PR stays a draft, and a draft never carries the ready-for-review label. Then gh pr ready, then the label.
`

// Explain is err with what to do about it when it's a Denied.
func Explain(err error) string {
	if d, ok := errors.AsType[*Denied](err); ok {
		return d.Error() + "\n" + HowTo
	}
	return err.Error()
}

// Run runs gh with args in dir and returns what it printed on stdout.
type Run func(ctx context.Context, dir string, args ...string) (string, error)

// GH runs the gh binary bin, or gh on PATH when bin is "".
func GH(bin string) Run {
	if bin == "" {
		bin = "gh"
	}
	return func(ctx context.Context, dir string, args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Dir = dir
		var out, errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errb
		if err := cmd.Run(); err != nil {
			said := strings.TrimSpace(errb.String())
			if said == "" {
				said = err.Error()
			}
			return "", errors.New(firstLine(said))
		}
		return out.String(), nil
	}
}

// PR is an open PR a ready move names.
type PR struct {
	Dir  string // where gh runs
	Repo string // owner/name
	Sel  string // number, URL or branch; "" for the branch checked out in Dir
	// Labels: the move adds ready-for-review without taking the PR out of
	// draft first.
	Labels bool
}

// Check says whether p may go ready: nil when it may. A repo out of scope
// is never asked about, unless the move labels a CBX1 PR that may be a
// draft. On a repo it asks about, gh failing is a refusal.
func Check(ctx context.Context, run Run, p PR) error {
	scope := ScopeOf(p.Repo)
	draftCheck := p.Labels && CBX1(p.Repo)
	if scope == Out && !draftCheck {
		return nil
	}
	name := label(p.Repo, p.Sel)
	var sel []string
	if p.Sel != "" {
		sel = []string{p.Sel, "-R", p.Repo}
	}
	out, err := run(ctx, p.Dir, append(append([]string{"pr", "view"}, sel...), "--json", "url,isDraft,body")...)
	if err != nil {
		return &Denied{PR: name, Why: "ox couldn't read it (gh: " + err.Error() + ")"}
	}
	var v struct {
		URL     string `json:"url"`
		IsDraft bool   `json:"isDraft"`
		Body    string `json:"body"`
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		return &Denied{PR: name, Why: "ox couldn't read what gh said about it"}
	}
	repo, n := FromURL(v.URL)
	if n != "" {
		name = repo + "#" + n
	}
	switch {
	case draftCheck && v.IsDraft:
		return &Denied{PR: name, Why: draftLabel}
	case scope == Out:
		return nil
	}
	var files []File
	if scope == Backend || scope == Frontend {
		if n == "" {
			return &Denied{PR: name, Why: "ox couldn't tell its number to read its files"}
		}
		if files, err = prFiles(ctx, run, p.Dir, repo, n); err != nil {
			return &Denied{PR: name, Why: "ox couldn't read its files (gh: " + err.Error() + ")"}
		}
	}
	if why := need(scope, files, v.Body); why != "" {
		return &Denied{PR: name, Why: why}
	}
	return nil
}

// prFiles are the files PR n of repo changes, every page of them.
func prFiles(ctx context.Context, run Run, dir, repo, n string) ([]File, error) {
	out, err := run(ctx, dir, "api", "repos/"+repo+"/pulls/"+n+"/files", "--paginate", "--jq", `.[] | .status + " " + .filename`)
	if err != nil {
		return nil, err
	}
	var files []File
	for _, l := range lines(out) {
		status, name, _ := strings.Cut(l, " ")
		files = append(files, File{Path: name, Removed: status == "removed"})
	}
	return files, nil
}

// MayOpenReady says whether a PR of repo from head onto base, opened in dir
// with body, may open ready for review: nil when it may. base "" is the
// remote's default branch, head "" the branch checked out. The files come
// from git in dir; a diff git can't read is a refusal.
func MayOpenReady(ctx context.Context, dir, repo, base, head, body string) error {
	scope := ScopeOf(repo)
	if scope == Out {
		return nil
	}
	name := "A new " + repo + " PR"
	var files []File
	if scope == Backend || scope == Frontend {
		var err error
		if files, err = LocalFiles(ctx, dir, base, head); err != nil {
			return &Denied{PR: name, Why: "ox couldn't read its diff from git to see what it changes"}
		}
	}
	if why := need(scope, files, body); why != "" {
		return &Denied{PR: name, Why: why}
	}
	return nil
}

// LocalFiles are the files head changes since it left base, from git in
// dir: origin/<base> first, then base; origin/HEAD when base is "".
func LocalFiles(ctx context.Context, dir, base, head string) ([]File, error) {
	if head == "" {
		head = "HEAD"
	}
	bases := []string{"origin/HEAD"}
	if base != "" {
		bases = []string{"origin/" + base, base}
	}
	var last error
	for _, b := range bases {
		out, err := exec.CommandContext(ctx, "git", "-C", dir, "diff", "--name-status", "--no-renames", b+"..."+head).Output()
		if err != nil {
			last = err
			continue
		}
		var files []File
		for _, l := range lines(string(out)) {
			status, name, _ := strings.Cut(l, "\t")
			files = append(files, File{Path: name, Removed: status == "D"})
		}
		return files, nil
	}
	return nil, last
}

// remote is a GitHub repo's clone URL, over https or ssh.
var remote = regexp.MustCompile(`^(?:https?://(?:[^@/]+@)?github\.com/|ssh://git@github\.com/|git@github\.com:)([^/\s]+)/([^/\s]+?)(?:\.git)?/?$`)

// RepoOf is the GitHub owner/name gh takes for dir: the first of its git
// remotes upstream, github and origin that is a GitHub repo, then any other.
// "" when none is, or dir isn't a checkout.
func RepoOf(ctx context.Context, dir string) string {
	if dir == "" {
		return ""
	}
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "config", "--get-regexp", `^remote\..*\.url$`).Output()
	if err != nil {
		return ""
	}
	repos := map[string]string{}
	var first string
	for _, line := range lines(string(out)) {
		key, url, _ := strings.Cut(line, " ")
		m := remote.FindStringSubmatch(strings.TrimSpace(url))
		if m == nil {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(key, "remote."), ".url")
		repos[name] = m[1] + "/" + m[2]
		if first == "" {
			first = name
		}
	}
	for _, name := range []string{"upstream", "github", "origin", first} {
		if r, ok := repos[name]; ok {
			return r
		}
	}
	return ""
}

// prURL is a PR's page: its repo and number.
var prURL = regexp.MustCompile(`^https?://(?:www\.)?github\.com/([^/\s]+)/([^/\s]+)/pull/([0-9]+)`)

// FromURL is the repo and number a PR URL names, "" for anything else.
func FromURL(s string) (repo, number string) {
	if m := prURL.FindStringSubmatch(s); m != nil {
		return m[1] + "/" + m[2], m[3]
	}
	return "", ""
}

// label names a PR for a refusal.
func label(repo, pr string) string {
	if _, n := FromURL(pr); n != "" {
		return repo + "#" + n
	}
	switch {
	case pr == "":
		return repo + " (the branch's PR)"
	case strings.Trim(pr, "0123456789") == "":
		return repo + "#" + pr
	}
	return repo + " (" + pr + "'s PR)"
}

func lines(s string) []string {
	var out []string
	for l := range strings.SplitSeq(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	if len(line) > 200 {
		line = line[:200] + "…"
	}
	return line
}

// Package readygate is Ashvin's rule from 2026-12-11: a PR api-automation can
// call goes ready for review only once its api-automation test is written and
// linked from the PR's body, or the body names why it isn't needed. The
// PreToolUse hook (`ox hook ready`), the goal engine and the frozen harness
// all ask it.
package readygate

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"regexp"
	"slices"
	"strings"
)

// Scope says whether a repo's PRs need the api-automation test.
type Scope int

const (
	// Out: api-automation can't call it (ox, skills, dars,
	// infra-configurations, api-automation itself, any other repo).
	Out Scope = iota
	// In: every PR needs the test.
	In
	// IfServer: a PR needs it only when its diff touches typescript-backend code.
	IfServer
)

// always are the repos behind the services api-automation's QA config calls:
// java-backend, python-backend and hermes-ingestion.
var always = []string{"cbx1/backend", "cbx1/python-backend", "cbx1/hermes"}

// frontend builds one image for three roles: the web app, typescript-backend
// and agentic-worker. api-automation calls the second.
const frontend = "cbx1/frontend"

// ScopeOf is repo's scope; repo is owner/name in any case.
func ScopeOf(repo string) Scope {
	r := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(repo), ".git"))
	switch {
	case slices.Contains(always, r):
		return In
	case r == frontend:
		return IfServer
	}
	return Out
}

// serverCode is the frontend's typescript-backend code: the API routes the
// `api` role serves, the agentic code they and the agentic-worker run, and
// instrumentation.ts, which starts the worker. lib/ is shared with the web
// app and left out.
var serverCode = []string{"app/api/", "agentic/", "instrumentation.ts"}

// Server is the first of files that is typescript-backend code, "" for none.
func Server(files []string) string {
	for _, f := range files {
		f = strings.TrimPrefix(strings.TrimSpace(f), "./")
		for _, p := range serverCode {
			if f == p || strings.HasSuffix(p, "/") && strings.HasPrefix(f, p) {
				return f
			}
		}
	}
	return ""
}

// link is an api-automation PR.
var link = regexp.MustCompile(`(?i)https://github\.com/CBX1/api-automation/pull/[0-9]+`)

// notNeeded is the exception's line, and covered the tests it must name.
var (
	notNeeded = regexp.MustCompile(`(?i)^api automation:\s*not needed\b(.*)$`)
	covered   = regexp.MustCompile(`(?i)\bcovered by\s+\S`)
)

// Linked says body links an api-automation PR, or has a line that starts
// "API automation: not needed" and names the tests that cover it ("Covered
// by …"), as plain text, a list item, a quote or in bold.
func Linked(body string) bool {
	if link.MatchString(body) {
		return true
	}
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimLeft(strings.ReplaceAll(line, "**", ""), " \t>-*+\"'")
		if m := notNeeded.FindStringSubmatch(strings.TrimSpace(line)); m != nil && covered.MatchString(m[1]) {
			return true
		}
	}
	return false
}

// Denied is a ready move the rule refuses: which PR, and why.
type Denied struct {
	PR  string // CBX1/backend#123, or what stands for it
	Why string
}

func (d *Denied) Error() string { return d.PR + " can't go ready for review: " + d.Why + "." }

// HowTo is what a thread does about a Denied.
const HowTo = `Ashvin's rule: a PR api-automation can call goes ready only once its api-automation test is written and linked.
- Write the test in an api-automation worktree on the same CB ticket and open its PR (a draft is fine until the change reaches QA).
- Put "API automation: https://github.com/CBX1/api-automation/pull/<n>" under Testing in this PR's body, and link this PR from that one.
- The one exception needs all four: the fix is trivial, api-automation tests on main already cover the path, this PR adds real integration tests, and an api-automation test would add nothing. Then the body says "API automation: not needed. Covered by <tests>; integration tests: <tests>." Unsure means write the test.
Until then the PR stays a draft (gh pr create --draft, no ready-for-review label). Then mark it ready again.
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

const noLink = `its body links no api-automation PR and has no "API automation: not needed. Covered by …" line`

// Check says whether the PR pr of repo may go ready: nil when it may. pr is
// a number, URL or branch, "" for the PR of the branch checked out in dir. A
// repo out of scope is never asked about; on one in scope, gh failing is a
// refusal.
func Check(ctx context.Context, run Run, dir, repo, pr string) error {
	scope := ScopeOf(repo)
	if scope == Out {
		return nil
	}
	name := label(repo, pr)
	var sel []string
	if pr != "" {
		sel = []string{pr, "-R", repo}
	}
	why := noLink
	if scope == IfServer {
		out, err := run(ctx, dir, append(append([]string{"pr", "diff"}, sel...), "--name-only")...)
		if err != nil {
			return &Denied{PR: name, Why: "ox couldn't read its diff to see whether it touches typescript-backend code (gh: " + err.Error() + ")"}
		}
		f := Server(strings.Split(out, "\n"))
		if f == "" {
			return nil
		}
		why = "it touches typescript-backend code (" + f + ") and " + noLink
	}
	body, err := run(ctx, dir, append(append([]string{"pr", "view"}, sel...), "--json", "body", "--jq", ".body")...)
	if err != nil {
		return &Denied{PR: name, Why: "ox couldn't read its body (gh: " + err.Error() + ")"}
	}
	if Linked(body) {
		return nil
	}
	return &Denied{PR: name, Why: why}
}

// MayOpenReady says whether a PR of repo from head onto base, opened in
// dir with body, may open ready for review: nil when it may. base "" is the
// remote's default branch, head "" the branch checked out. The frontend's
// diff comes from git in dir; a diff git can't read counts as server code.
func MayOpenReady(ctx context.Context, dir, repo, base, head, body string) error {
	scope := ScopeOf(repo)
	if scope == Out || Linked(body) {
		return nil
	}
	why := noLink
	if scope == IfServer {
		files, err := LocalFiles(ctx, dir, base, head)
		f := Server(files)
		switch {
		case err != nil:
			why = "ox couldn't read its diff from git to see whether it touches typescript-backend code, and " + noLink
		case f == "":
			return nil
		default:
			why = "it touches typescript-backend code (" + f + ") and " + noLink
		}
	}
	return &Denied{PR: "A new " + repo + " PR", Why: why}
}

// LocalFiles are the files head changes since it left base, from git in
// dir: origin/<base> first, then base; origin/HEAD when base is "".
func LocalFiles(ctx context.Context, dir, base, head string) ([]string, error) {
	if head == "" {
		head = "HEAD"
	}
	bases := []string{"origin/HEAD"}
	if base != "" {
		bases = []string{"origin/" + base, base}
	}
	var last error
	for _, b := range bases {
		out, err := exec.CommandContext(ctx, "git", "-C", dir, "diff", "--name-only", b+"..."+head).Output()
		if err == nil {
			return lines(string(out)), nil
		}
		last = err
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

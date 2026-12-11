package crew

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/ashvinbhat/ox/internal/config"
	"github.com/ashvinbhat/ox/internal/gitutil"
)

// Profile is a repo's profile as a crew run uses it, from its entry under
// repos: in ox.yaml: the test recipe, the line that proves a pass, the
// hosts its sandbox reaches, the commands that are his, the PR's title,
// and the main checkout's files it never reads.
type Profile struct {
	Repo    string   `json:"repo,omitempty"` // its name under repos:
	Test    string   `json:"test"`
	Pass    string   `json:"pass,omitempty"`
	Hosts   []string `json:"hosts,omitempty"`
	His     []string `json:"his,omitempty"`
	PRTitle string   `json:"pr_title,omitempty"`
	// NoRead are the main checkout's copy_files: .env and the like hold
	// secrets, so a run never gets them in its worktree and its sandbox
	// can't read them where they are.
	NoRead []string `json:"no_read,omitempty"`
}

// ProfileOf is the profile in a repo's entry, with its copy_files under
// the main checkout main.
func ProfileOf(name, main string, rc config.RepoConfig) Profile {
	p := Profile{Repo: name, Test: strings.TrimSpace(rc.Test), Pass: strings.TrimSpace(rc.Pass),
		Hosts: clean(rc.Hosts), His: clean(rc.His), PRTitle: strings.TrimSpace(rc.PRTitle)}
	for _, f := range rc.CopyFiles {
		f = filepath.Clean(f)
		if f == "." || filepath.IsAbs(f) || f == ".." || strings.HasPrefix(f, "../") || main == "" {
			continue
		}
		p.NoRead = append(p.NoRead, filepath.Join(main, f))
	}
	return p
}

func clean(list []string) []string {
	var out []string
	for _, s := range list {
		if s = strings.TrimSpace(s); s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// ProfileFor is the profile of the repo at path, and whether it has one:
// its ox.yaml entry has a test recipe.
func ProfileFor(cfg *config.Config, path string) (Profile, bool) {
	name, rc, main := RepoEntry(cfg, path)
	if !rc.HasProfile() {
		return Profile{}, false
	}
	return ProfileOf(name, main, *rc), true
}

// RepoEntry finds the ox.yaml entry for the repo at path, or any worktree
// of it: the repo cloned at <home>/repos/<name> or named by a file:// url,
// else the entry whose url is the repo's origin. main is the repo's main
// checkout.
func RepoEntry(cfg *config.Config, path string) (name string, rc *config.RepoConfig, main string) {
	main = mainCheckout(path)
	if cfg == nil || main == "" {
		return "", nil, main
	}
	names := make([]string, 0, len(cfg.Repos))
	for n := range cfg.Repos {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		rc := cfg.Repos[n]
		if rc == nil {
			continue
		}
		local, isFile := strings.CutPrefix(rc.URL, "file://")
		if realPath(filepath.Join(cfg.Home, "repos", n)) == main || isFile && realPath(local) == main {
			return n, rc, main
		}
	}
	origin, _ := gitutil.RunOutput(main, "remote", "get-url", "origin")
	if key := remoteKey(origin); key != "" {
		for _, n := range names {
			if cfg.Repos[n] != nil && remoteKey(cfg.Repos[n].URL) == key {
				return n, cfg.Repos[n], main
			}
		}
	}
	return "", nil, main
}

// mainCheckout is the main working tree of the repo at path, resolved:
// a worktree's own repo, not the worktree.
func mainCheckout(path string) string {
	top, err := repoRoot(path)
	if err != nil {
		return ""
	}
	common, err := gitutil.RunOutput(top, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return realPath(top)
	}
	common = strings.TrimSpace(common)
	if filepath.Base(common) == ".git" {
		return realPath(filepath.Dir(common))
	}
	return realPath(top)
}

// remoteKey is a git remote as host/owner/repo, lower-cased, so the ssh
// and https forms of one repo match; "" when it doesn't read.
func remoteKey(remote string) string {
	remote = strings.TrimSpace(remote)
	var host, path string
	if u, err := url.Parse(remote); err == nil && u.Scheme != "" && u.Host != "" {
		host, path = u.Hostname(), u.Path
	} else if h, p, ok := strings.Cut(remote, ":"); ok && !strings.ContainsAny(h, "/ \t") {
		if _, after, ok := strings.Cut(h, "@"); ok {
			h = after
		}
		host, path = h, p
	} else {
		return ""
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	if host == "" || path == "" {
		return ""
	}
	return strings.ToLower(host + "/" + path)
}

// ConfigProfiles reads and writes repos' profiles in <Home>/ox.yaml. Each
// read loads the file afresh, so a profile he adds counts at once.
type ConfigProfiles struct{ Home string }

// For is the profile of the repo at path, and whether it has one.
func (c ConfigProfiles) For(path string) (Profile, bool) {
	cfg, err := config.LoadFrom(c.Home)
	if err != nil {
		return Profile{}, false
	}
	return ProfileFor(cfg, path)
}

// Draft is a profile for the repo at path, as YAML, and what it was drawn
// from.
func (c ConfigProfiles) Draft(path string) (draft, from string) {
	rc, from := DraftProfile(path)
	return ProfileYAML(rc), from
}

// Save writes the profile in draft into the repo's entry in ox.yaml, adding
// the entry when the repo has none, after copying ox.yaml aside; it
// returns the copy's path, the undo. It edits the file's YAML in place, so
// his comments and every key ox doesn't know stay as they were.
func (c ConfigProfiles) Save(path, draft string) (backup string, err error) {
	var p config.RepoConfig
	if err := yaml.Unmarshal([]byte(draft), &p); err != nil {
		return "", fmt.Errorf("the draft profile doesn't read: %w", err)
	}
	if !p.HasProfile() {
		return "", fmt.Errorf("the draft profile has no test recipe")
	}
	cfg, err := config.LoadFrom(c.Home)
	if err != nil {
		return "", err
	}
	name, rc, main := RepoEntry(cfg, path)
	if main == "" {
		return "", fmt.Errorf("%s isn't a git repo", path)
	}
	entry := config.RepoConfig{Test: strings.TrimSpace(p.Test), Pass: strings.TrimSpace(p.Pass),
		Hosts: clean(p.Hosts), His: clean(p.His), PRTitle: strings.TrimSpace(p.PRTitle)}
	added := rc == nil
	if added {
		name = filepath.Base(main)
		if _, taken := cfg.Repos[name]; taken {
			return "", fmt.Errorf("ox.yaml has a repo named %s that isn't %s", name, main)
		}
		origin, _ := gitutil.RunOutput(main, "remote", "get-url", "origin")
		entry.URL = strings.TrimSpace(origin)
		if entry.URL == "" {
			entry.URL = "file://" + main
		}
		if b, err := gitutil.CurrentBranch(main); err == nil {
			entry.BaseBranch = b
		}
	}
	src := config.ConfigPath(c.Home)
	old, err := os.ReadFile(src)
	if err != nil {
		return "", err
	}
	data, err := setProfile(old, name, entry, added)
	if err != nil {
		return "", err
	}
	backup = fmt.Sprintf("%s.before-profile-%s-%s", src, name, time.Now().Format("20060102-150405"))
	if err := os.WriteFile(backup, old, 0o600); err != nil {
		return "", err
	}
	st, err := os.Stat(src)
	if err != nil {
		return "", err
	}
	return backup, os.WriteFile(src, data, st.Mode().Perm())
}

// profileKeys are the keys a profile owns in a repo's entry.
var profileKeys = []string{"test", "pass", "hosts", "his", "pr_title"}

// setProfile sets name's profile keys under repos: in an ox.yaml, adding
// the entry (url and base_branch first) when added; an empty key goes.
func setProfile(data []byte, name string, entry config.RepoConfig, added bool) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("ox.yaml doesn't read: %w", err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("ox.yaml isn't a mapping")
	}
	repos := mapValue(doc.Content[0], "repos")
	if repos == nil || repos.Kind != yaml.MappingNode || repos.Tag == "!!null" {
		repos = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		setKey(doc.Content[0], "repos", repos)
	}
	node := mapValue(repos, name)
	if added || node == nil || node.Kind != yaml.MappingNode {
		node = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		setKey(repos, name, node)
		setKey(node, "url", scalar(entry.URL))
		if entry.BaseBranch != "" {
			setKey(node, "base_branch", scalar(entry.BaseBranch))
		}
	}
	values := map[string]*yaml.Node{}
	if entry.Test != "" {
		values["test"] = scalar(entry.Test)
	}
	if entry.Pass != "" {
		values["pass"] = scalar(entry.Pass)
	}
	if len(entry.Hosts) > 0 {
		values["hosts"] = sequence(entry.Hosts)
	}
	if len(entry.His) > 0 {
		values["his"] = sequence(entry.His)
	}
	if entry.PRTitle != "" {
		values["pr_title"] = scalar(entry.PRTitle)
	}
	for _, k := range profileKeys {
		if v, ok := values[k]; ok {
			setKey(node, k, v)
		} else {
			deleteKey(node, k)
		}
	}
	var out strings.Builder
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(indentOf(data))
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	_ = enc.Close()
	return []byte(out.String()), nil
}

func mapValue(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func setKey(m *yaml.Node, key string, v *yaml.Node) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1] = v
			return
		}
	}
	m.Content = append(m.Content, scalar(key), v)
}

func deleteKey(m *yaml.Node, key string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return
		}
	}
}

func scalar(s string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s} }

func sequence(items []string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for _, s := range items {
		n.Content = append(n.Content, scalar(s))
	}
	return n
}

// indentOf is the indent ox.yaml's first nested key uses: 4 when it has
// none.
func indentOf(data []byte) int {
	for _, l := range strings.Split(string(data), "\n") {
		if t := strings.TrimLeft(l, " "); t != "" && t != l && !strings.HasPrefix(t, "#") && !strings.HasPrefix(t, "-") {
			if n := len(l) - len(t); n >= 2 && n <= 8 {
				return n
			}
		}
	}
	return 4
}

// ProfileYAML is a profile's five keys as they sit in ox.yaml.
func ProfileYAML(rc config.RepoConfig) string {
	out, _ := yaml.Marshal(config.RepoConfig{Test: rc.Test, Pass: rc.Pass, Hosts: rc.Hosts, His: rc.His, PRTitle: rc.PRTitle})
	// url is never omitted: drop its empty line, the draft has none
	var lines []string
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if strings.TrimSpace(l) != `url: ""` {
			lines = append(lines, l)
		}
	}
	return strings.Join(lines, "\n")
}

// Package hosts by ecosystem.
var (
	mavenHosts  = []string{"repo.maven.apache.org"}
	npmHosts    = []string{"registry.npmjs.org"}
	pythonHosts = []string{"pypi.org", "files.pythonhosted.org"}
)

// DraftProfile drafts a profile for the repo at path with no model: the
// test command its AGENTS.md or CLAUDE.md names (a targeted one first),
// else its ecosystem's; the hosts its build files fetch from; Maven's pass
// line; a full Maven build as his; and a CB ticket in the PR title for a
// CBX1 repo. from says where the test recipe came from.
func DraftProfile(path string) (rc config.RepoConfig, from string) {
	root, err := repoRoot(path)
	if err != nil {
		return rc, "nothing: it isn't a git repo"
	}
	has := func(f string) bool { _, err := os.Stat(filepath.Join(root, f)); return err == nil }
	mvn := "mvn"
	if has("mvnw") {
		mvn = "./mvnw"
	}
	switch {
	case has("go.mod"):
		rc.Test, rc.Hosts = "go test ./...", slices.Clone(goHosts)
	case has("pom.xml"):
		rc.Test = mvn + " -pl {module} -am -Dsurefire.failIfNoSpecifiedTests=false -Dtest={tests} test"
		rc.Pass, rc.His = "BUILD SUCCESS", []string{mvn + " clean install"}
		rc.Hosts = append(slices.Clone(mavenHosts), pomHosts(root)...)
	case has("package.json"):
		rc.Test, rc.Hosts = "npm test", append(slices.Clone(npmHosts), lockHosts(root)...)
	case has("pyproject.toml") || has("requirements.txt"):
		rc.Test, rc.Hosts = "pytest", slices.Clone(pythonHosts)
	}
	rc.Hosts = clean(rc.Hosts)
	from = "the repo's build files"
	for _, doc := range []string{"AGENTS.md", "CLAUDE.md"} {
		data, err := os.ReadFile(filepath.Join(root, doc))
		if err != nil {
			continue
		}
		if cmd := docTest(string(data)); cmd != "" {
			rc.Test, from = cmd, doc
			for _, c := range docCommands(string(data)) {
				if playwright.MatchString(c) && !strings.Contains(c, "--list") {
					rc.His = clean(append(rc.His, "npx playwright test"))
				}
			}
			break
		}
	}
	origin, _ := gitutil.RunOutput(root, "remote", "get-url", "origin")
	rc.PRTitle = "{title}"
	if strings.EqualFold(githubOwner(origin), "CBX1") {
		rc.PRTitle = "CB-{ticket}: {title}"
	}
	return rc, from
}

var (
	inlineCode = regexp.MustCompile("`([^`\n]+)`")
	playwright = regexp.MustCompile(`\bplaywright test\b`)
	targeted   = regexp.MustCompile(`-Dtest=|-pl |--changed|-run |\s-k\s|<[a-z_-]+>|\{[a-z]+\}`)
	modulePH   = regexp.MustCompile(`(-pl\s+)(<[^>]+>|[A-Z][A-Z_]+)`)
	testsPH    = regexp.MustCompile(`(-Dtest=)(<[^>]+>|[A-Z][A-Z_]+)`)
	filePH     = regexp.MustCompile(`<(file|files|path|paths|test|tests|class|classes)>`)
)

// docCommands are the commands a doc shows: its inline code and the lines
// of its code blocks, a leading "$ " and a trailing comment dropped.
func docCommands(doc string) []string {
	var out []string
	fenced := false
	for _, line := range strings.Split(doc, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") {
			fenced = !fenced
			continue
		}
		if fenced {
			out = append(out, t)
			continue
		}
		for _, m := range inlineCode.FindAllStringSubmatch(line, -1) {
			out = append(out, m[1])
		}
	}
	for i, c := range out {
		c = strings.TrimPrefix(strings.TrimSpace(c), "$ ")
		if j := strings.Index(c, " #"); j > 0 {
			c = c[:j]
		}
		out[i] = strings.TrimSpace(c)
	}
	return out
}

// docTest is the test command a doc names, a targeted one first, with its
// placeholders as {module} and {tests}; "" when it names none.
func docTest(doc string) string {
	var first string
	for _, c := range docCommands(doc) {
		if !testCommand.MatchString(c) || playwright.MatchString(c) {
			continue
		}
		c = modulePH.ReplaceAllString(c, "${1}{module}")
		c = testsPH.ReplaceAllString(c, "${1}{tests}")
		c = filePH.ReplaceAllString(c, "{tests}")
		if targeted.MatchString(c) {
			return c
		}
		if first == "" {
			first = c
		}
	}
	return first
}

var repoURL = regexp.MustCompile(`<url>\s*https?://([^/<\s]+)`)

// pomHosts are the hosts the repo's poms add as repositories: Maven
// Central is in every draft already.
func pomHosts(root string) []string {
	out, err := gitutil.RunOutput(root, "ls-files", "--", "pom.xml", "*/pom.xml")
	if err != nil {
		return nil
	}
	var hosts []string
	for _, f := range strings.Split(strings.TrimSpace(out), "\n") {
		data, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			continue
		}
		s := string(data)
		for _, block := range []string{"repositories", "pluginRepositories"} {
			i, j := strings.Index(s, "<"+block+">"), strings.Index(s, "</"+block+">")
			if i < 0 || j < i {
				continue
			}
			for _, m := range repoURL.FindAllStringSubmatch(s[i:j], -1) {
				hosts = append(hosts, strings.ToLower(m[1]))
			}
		}
	}
	return hosts
}

var resolvedHost = regexp.MustCompile(`"resolved":\s*"https://([^/"]+)/`)

// lockHosts are the hosts package-lock.json resolves packages from.
func lockHosts(root string) []string {
	data, err := os.ReadFile(filepath.Join(root, "package-lock.json"))
	if err != nil {
		return nil
	}
	var hosts []string
	for _, m := range resolvedHost.FindAllStringSubmatch(string(data), -1) {
		if h := strings.ToLower(m[1]); !slices.Contains(hosts, h) {
			hosts = append(hosts, h)
		}
	}
	return hosts
}

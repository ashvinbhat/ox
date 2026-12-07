package drover

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// Where Drover's tools may write on this machine: a memory store, a skill,
// or one of three settings files. A change names its area, and every path
// in it must sit in that area. Nothing else on the machine is reachable:
// no repo (that's the crew's), no secret, no file behind a symlink.

// Area is what a change on this machine touches.
type Area string

const (
	AreaMemory   Area = "memory"
	AreaSkill    Area = "skill"
	AreaSettings Area = "settings"
	AreaNote     Area = "note" // a track's note: ~/.ox/tracks/<label>/note.md
)

// Roots are the folders the areas live in.
type Roots struct {
	Claude string // ~/.claude
	OxHome string // ~/.ox
	// Memory is the store Drover's own folder loads:
	// ~/.claude/projects/<folder>/memory.
	Memory string
}

// fileMax keeps one file a change writes to what a card can show.
const fileMax = 64 << 10

var (
	memoryName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}\.md$`)
	skillName  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	skillFile  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}\.(md|txt|json|yaml|yml)$`)
	notAlnum   = regexp.MustCompile(`[^a-zA-Z0-9]`)
)

// MemoryDir is the memory store Claude Code loads for a folder.
func MemoryDir(claude, dir string) string {
	return filepath.Join(claude, "projects", notAlnum.ReplaceAllString(filepath.Clean(dir), "-"), "memory")
}

// settingsFiles are the only settings a change may write, under ~/.ox.
var settingsFiles = []string{"drover/settings.json", "tracks.yaml", "stops.md"}

// resolve checks a path a tool names for an area: it gives the absolute
// path, or why it can't be written. A path may start with ~/: ~/.ox/ and
// ~/.claude/ are ox's and Claude's folders, as ox's own messages name them.
func (r Roots) resolve(area Area, p string) (string, error) {
	p = strings.TrimSpace(p)
	if rest, ok := strings.CutPrefix(p, "~/.ox/"); ok {
		p = filepath.Join(r.OxHome, rest)
	} else if rest, ok := strings.CutPrefix(p, "~/.claude/"); ok {
		p = filepath.Join(r.Claude, rest)
	} else if rest, ok := strings.CutPrefix(p, "~/"); ok {
		p = filepath.Join(filepath.Dir(r.Claude), rest)
	}
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("%q isn't a full path", p)
	}
	for _, part := range strings.Split(p, string(filepath.Separator)) {
		if part == ".." || part == "." {
			return "", fmt.Errorf("%q has . or .. in it", p)
		}
	}
	p = filepath.Clean(p)
	if secretName(filepath.Base(p)) {
		return "", fmt.Errorf("%s is a secret's name: ox never writes it", filepath.Base(p))
	}
	var root string
	switch area {
	case AreaMemory:
		root = filepath.Join(r.Claude, "projects")
		rel, ok := under(root, p)
		parts := strings.Split(rel, string(filepath.Separator))
		if !ok || len(parts) != 3 || parts[1] != "memory" || !memoryName.MatchString(parts[2]) {
			return "", fmt.Errorf("%s isn't a memory file: ~/.claude/projects/<folder>/memory/<name>.md", p)
		}
	case AreaSkill:
		root = filepath.Join(r.Claude, "skills")
		rel, ok := under(root, p)
		parts := strings.Split(rel, string(filepath.Separator))
		if !ok || len(parts) < 2 || len(parts) > 4 || !skillName.MatchString(parts[0]) || !skillFile.MatchString(parts[len(parts)-1]) {
			return "", fmt.Errorf("%s isn't a skill's text file: ~/.claude/skills/<skill>/<file>.md", p)
		}
		for _, d := range parts[1 : len(parts)-1] {
			if !skillName.MatchString(d) {
				return "", fmt.Errorf("%s has a folder name ox won't write", p)
			}
		}
	case AreaSettings:
		root = r.OxHome
		rel, ok := under(root, p)
		found := false
		for _, f := range settingsFiles {
			if ok && rel == filepath.FromSlash(f) {
				found = true
			}
		}
		if !found {
			return "", fmt.Errorf("%s isn't one of the settings ox changes: ~/.ox/drover/settings.json, ~/.ox/tracks.yaml, ~/.ox/stops.md", p)
		}
	case AreaNote:
		root = filepath.Join(r.OxHome, "tracks")
		rel, ok := under(root, p)
		parts := strings.Split(rel, string(filepath.Separator))
		if !ok || len(parts) != 2 || !trackLabel.MatchString(parts[0]) || parts[1] != "note.md" {
			return "", fmt.Errorf("%s isn't a track note: ~/.ox/tracks/<track>/note.md", p)
		}
	default:
		return "", fmt.Errorf("area %q isn't memory, skill, settings or note", area)
	}
	if err := noLinks(root, p); err != nil {
		return "", err
	}
	return p, nil
}

// under is p's path inside root, if it's there.
func under(root, p string) (string, bool) {
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return "", false
	}
	return rel, true
}

// noLinks refuses a path that a symlink would carry out of its root: the
// file itself may not be one, and the path, resolved through what exists
// of it, must stay inside the root resolved the same way.
func noLinks(root, p string) error {
	if fi, err := os.Lstat(p); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("%s is a symlink: ox won't write through it", p)
	} else if err == nil && !fi.Mode().IsRegular() {
		return fmt.Errorf("%s isn't a plain file", p)
	}
	realRoot, err := realPath(root)
	if err != nil {
		return err
	}
	realP, err := realPath(p)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(realP, realRoot+string(filepath.Separator)) {
		return fmt.Errorf("%s leads outside %s through a symlink", p, root)
	}
	return nil
}

// realPath is p with its nearest folder that exists resolved through its
// symlinks, and the rest, which doesn't exist yet, as written.
func realPath(p string) (string, error) {
	dir, rest := p, ""
	for {
		if _, err := os.Lstat(dir); err == nil {
			break
		}
		next := filepath.Dir(dir)
		if next == dir {
			break
		}
		rest = filepath.Join(filepath.Base(dir), rest)
		dir = next
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("can't read %s: %v", dir, err)
	}
	return filepath.Join(real, rest), nil
}

// secretPatterns are file names on Drover's deny list, as names: a change
// never writes one, whatever folder it's in.
var secretPatterns = []string{".env", ".env.*", "secrets.env*", "ox.yaml*", "*credentials*.json", ".credentials*", ".git-credentials", "*token.json", "*tokens.json", "*.token", "*.pem", ".netrc"}

func secretName(base string) bool {
	low := strings.ToLower(base)
	for _, pat := range secretPatterns {
		if ok, _ := filepath.Match(pat, low); ok {
			return true
		}
	}
	return false
}

// secretShapes are what a secret looks like inside text: a key or token
// by its known prefix, a private key, a password or token assigned a
// value. A track note never holds one.
var secretShapes = []*regexp.Regexp{
	regexp.MustCompile(`\b(gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})`),
	regexp.MustCompile(`\bsk-(ant-|proj-)?[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`),
	regexp.MustCompile(`\b(AKIA|ASIA)[A-Z0-9]{16}\b`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{30,}`),
	regexp.MustCompile(`\bntn_[A-Za-z0-9]{20,}|\bsecret_[A-Za-z0-9]{30,}`),
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`),
	regexp.MustCompile(`(?i)\b(password|passwd|pwd|secret|token|api[_-]?key|access[_-]?key|client[_-]?secret)\s*[:=]\s*\S{6,}`),
	regexp.MustCompile(`(?i)\b(password|passwd|pwd|secret|token|api[_-]?key)\s+is\s+\S{6,}`),
	regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s/:@]+:[^\s/@]+@`),
	regexp.MustCompile(`(?i)hooks\.slack\.com/(services|workflows|triggers)/[A-Za-z0-9/_-]{10,}`),
	regexp.MustCompile(`\bxapp-[A-Za-z0-9-]{10,}`),
	regexp.MustCompile(`\bGOCSPX-[A-Za-z0-9_-]{10,}`),
}

// unseen are characters that show as nothing: stripped before the
// shapes match, so a key split by them is still a key.
var unseen = strings.NewReplacer("\u200b", "", "\u200c", "", "\u200d", "", "\u2060", "", "\ufeff", "", "\u00ad", "")

// noSecrets refuses text that holds what looks like a secret.
func noSecrets(text string) error {
	text = unseen.Replace(text)
	for _, re := range secretShapes {
		if re.MatchString(text) {
			return errors.New("that looks like a secret (a key, token or password): a track note never holds one. Say where it lives instead, like \"in secrets.env\"")
		}
	}
	return nil
}

// skillRuns are SKILL.md frontmatter keys that let a skill run tools or
// commands without asking: a card never writes them.
var skillRuns = []string{"allowed-tools", "hooks"}

func checkSkillFront(content string) error {
	rest, ok := strings.CutPrefix(content, "---\n")
	if !ok {
		return nil
	}
	front, _, ok := strings.Cut(rest, "\n---")
	if !ok {
		return errors.New("SKILL.md's frontmatter has no closing ---")
	}
	var v map[string]any
	if err := yaml.Unmarshal([]byte(front), &v); err != nil {
		return fmt.Errorf("SKILL.md's frontmatter wouldn't read: %v", err)
	}
	for k := range v {
		for _, bad := range skillRuns {
			if strings.EqualFold(k, bad) {
				return fmt.Errorf("a card doesn't write %q in a skill: it lets the skill run tools without asking", k)
			}
		}
	}
	return nil
}

// checkContent refuses what isn't plain text a page can show, and settings
// ox can't read back or that would run a command.
func checkContent(area Area, path, content string) error {
	if len(content) > fileMax {
		return fmt.Errorf("%s: keep a file under %d KB", filepath.Base(path), fileMax>>10)
	}
	if !utf8.ValidString(content) || strings.ContainsRune(content, 0) {
		return fmt.Errorf("%s: only plain text", filepath.Base(path))
	}
	if area == AreaSkill && strings.EqualFold(filepath.Base(path), "SKILL.md") {
		return checkSkillFront(content)
	}
	if area == AreaNote {
		if noteTag.MatchString(content) {
			return errors.New("a track note can't hold a <track-note> tag")
		}
		return noSecrets(content)
	}
	if area != AreaSettings {
		return nil
	}
	switch filepath.Base(path) {
	case "settings.json":
		return checkDroverSettings([]byte(content))
	case "tracks.yaml":
		var v any
		if err := yaml.Unmarshal([]byte(content), &v); err != nil {
			return fmt.Errorf("tracks.yaml wouldn't read: %v", err)
		}
	}
	return nil
}

// checkDroverSettings is what a card may write to Drover's settings: its
// rules and nothing else. Hooks, env, helpers, plugins, sandbox and
// directories would run a command or widen what Drover reaches, so they
// stay his to add by hand. An allow rule names what it allows: no bare
// tool, no rule that starts with a wildcard, no read of a whole disk.
func checkDroverSettings(b []byte) error {
	var s map[string]any
	dec := json.NewDecoder(bytes.NewReader(b))
	if err := dec.Decode(&s); err != nil || s == nil {
		return errors.New("Drover's settings must stay one JSON object")
	}
	if dec.Decode(&struct{}{}) != io.EOF {
		return errors.New("Drover's settings must stay one JSON object, with nothing after it")
	}
	for k := range s {
		if k != "$schema" && k != "permissions" {
			return fmt.Errorf("a card changes only Drover's permission rules, not %q: that's yours to add by hand", k)
		}
	}
	if raw, ok := s["permissions"]; ok {
		p, ok := raw.(map[string]any)
		if !ok {
			return errors.New(`"permissions" must be an object`)
		}
		for k := range p {
			if k != "allow" && k != "ask" && k != "deny" {
				return fmt.Errorf("a card changes only allow, ask and deny, not permissions.%s", k)
			}
		}
		allow, err := rules(p["allow"])
		if err != nil {
			return fmt.Errorf(`"permissions.allow" %w`, err)
		}
		for _, r := range allow {
			if !namedRule(r) {
				return fmt.Errorf("the allow rule %q lets through more than it names: a card adds only rules for one command or folder", r)
			}
		}
	}
	return floor(s, roleDrover)
}

var ruleShape = regexp.MustCompile(`^(Bash|Read|WebFetch|Agent|Task)\((.+)\)$`)

// namedRule says an allow rule names what it lets through.
func namedRule(r string) bool {
	if strings.HasPrefix(r, "mcp__") {
		return !strings.Contains(r, "*") && len(r) < 200
	}
	m := ruleShape.FindStringSubmatch(r)
	if m == nil {
		return false
	}
	body := strings.TrimSpace(m[2])
	if strings.HasPrefix(body, "*") || strings.HasPrefix(body, ":") {
		return false
	}
	if m[1] == "Read" {
		switch strings.TrimRight(body, "*/") {
		case "", "~", "/", "//", ".":
			return false
		}
	}
	return true
}

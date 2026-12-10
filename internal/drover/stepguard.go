package drover

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// An opened step never shows a secret. A step that touches a file the
// secret denies cover (settings.go's secrets: ox's secrets.env, .env files,
// keys, tokens) shows its tool and that it's hidden, nothing else: not its
// input, its output, its diff or its raw lines. Everywhere else, text
// shaped like a secret (secretShapes) is masked before it shows.

// Guard keeps secrets off an opened step.
type Guard struct{ pol shellPolicy }

// NewGuard is the guard for a call that ran in dir: home and ox's home
// place the secret denies, as they do for Drover's reads.
func NewGuard(home, oxHome, dir string) Guard {
	return Guard{pol: readPolicy(home, oxHome, dir)}
}

// guard is the guard for a chat's calls: its folder, as its reads are
// checked.
func (m *Manager) guard(meta Meta) Guard { return Guard{pol: m.policy(meta)} }

// Keep hides a step that touches a secret and masks whatever looks like
// one in what's left.
func (g Guard) Keep(d *Detail) {
	if why := g.touches(d.tool, d.input); why != "" {
		*d = Detail{Tool: d.Tool, Done: d.Done, Hidden: why}
		return
	}
	if rel, ok := strings.CutPrefix(d.File, g.pol.Dir+string(filepath.Separator)); ok && g.pol.Dir != "" {
		d.File = rel // where it ran is the page's own context
	}
	d.Command, d.Input, d.Output, d.File = masked(d.Command), maskedJSON(d.Input), masked(d.Output), masked(d.File)
	for i := range d.Diff {
		d.Diff[i].Text = masked(d.Diff[i].Text)
	}
	for i := range d.Raw {
		d.Raw[i] = maskedJSON(d.Raw[i])
	}
}

// touches says what secret a call touches: a shell command ox's checks
// refuse as a secret read, or any word of its input that names a secret
// file. "" when it touches none.
func (g Guard) touches(tool string, in map[string]any) string {
	if isShell(tool) {
		cmd, _ := in["command"].(string)
		if why := g.shell(cmd); why != "" {
			return why
		}
	}
	var why string
	eachString(in, func(s string) {
		if why == "" {
			if p := g.secretPath(s); p != "" {
				why = fmt.Sprintf("it touches %s, which is on the secret deny list", tilde(p))
			}
		}
	})
	return why
}

// shell is the secret a command reads: what ox's checks refuse (they
// follow cd, quotes, globs and recursive reads), else any word that names
// a secret file, whatever the program.
func (g Guard) shell(cmd string) string {
	if strings.TrimSpace(cmd) == "" {
		return ""
	}
	if v := classifyBash(cmd, g.pol); v.Kind == kindRefuse || strings.Contains(v.Why, "secret deny list") {
		return v.Why
	}
	for _, w := range shellWords.FindAllString(cmd, -1) {
		if p := g.secretPath(strings.TrimLeft(w, "@")); p != "" {
			return fmt.Sprintf("it names %s, which is on the secret deny list", tilde(p))
		}
	}
	return ""
}

// shellWords are a command's words with its quotes and punctuation gone:
// what might be a path.
var shellWords = regexp.MustCompile("[^\\s'\"`;|&<>(){}=,]+")

// secretPath is s as a path, resolved where the call ran, when it's one
// the secret denies cover.
func (g Guard) secretPath(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 4096 || strings.ContainsAny(s, "\n\x00") {
		return ""
	}
	home := g.pol.Home
	switch {
	case s == "~" || strings.HasPrefix(s, "~/"):
		s = home + s[1:]
	case strings.HasPrefix(s, "$HOME"):
		s = home + strings.TrimPrefix(s, "$HOME")
	case strings.HasPrefix(s, "${HOME}"):
		s = home + strings.TrimPrefix(s, "${HOME}")
	}
	if !filepath.IsAbs(s) {
		if g.pol.Dir == "" {
			return ""
		}
		s = filepath.Join(g.pol.Dir, s)
	}
	p := filepath.Clean(s)
	if g.pol.isSecret(p) || g.pol.isSecret(followLinks(p)) {
		return p
	}
	return ""
}

// eachString calls f with every string in a call's input, however deep.
func eachString(v any, f func(string)) {
	switch x := v.(type) {
	case string:
		f(x)
	case map[string]any:
		for _, y := range x {
			eachString(y, f)
		}
	case []any:
		for _, y := range x {
			eachString(y, f)
		}
	}
}

// secretMask stands where text shaped like a secret was.
const secretMask = "•••• (hidden: looks like a secret)"

// masked is text with whatever is shaped like a secret covered, after the
// characters that show as nothing are gone.
func masked(s string) string {
	if s == "" {
		return s
	}
	s = unseen.Replace(s)
	for _, re := range secretShapes {
		s = re.ReplaceAllString(s, secretMask)
	}
	return s
}

// maskedJSON is masked for JSON text: a secret's shape is looked for with
// each escape (\n, \", \u00…) read as blanks, so a token right after an
// escaped newline is still found, and covered where it stands.
func maskedJSON(s string) string {
	s = masked(s)
	shadow := []byte(s)
	for i := 0; i < len(shadow)-1; i++ {
		if shadow[i] != '\\' {
			continue
		}
		n := 2
		if shadow[i+1] == 'u' {
			n = 6
		}
		for j := i; j < i+n && j < len(shadow); j++ {
			shadow[j] = ' '
		}
		i += n - 1
	}
	var spans [][]int
	for _, re := range secretShapes {
		spans = append(spans, re.FindAllIndex(shadow, -1)...)
	}
	if len(spans) == 0 {
		return s
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i][0] < spans[j][0] })
	var b strings.Builder
	at := 0
	for _, sp := range spans {
		if sp[1] <= at {
			continue
		}
		if sp[0] > at {
			b.WriteString(s[at:sp[0]])
		}
		b.WriteString(secretMask)
		at = sp[1]
	}
	b.WriteString(s[at:])
	return strings.ToValidUTF8(b.String(), "")
}

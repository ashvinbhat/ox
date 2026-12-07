package drover

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// Paths a read may touch. Every path argument is resolved (cd, ~, $HOME,
// symlinks) and refused when it matches one of the secret denies; outside
// the folders ox lets reads run in, it asks. A recursive read (grep -r,
// ls -R, a glob) is a read only where the folder holds no secret it would
// read: Claude's own deny rules don't reach grep -r, so ox walks the folder.

// readOpts is how a command reads its paths.
type readOpts struct {
	recursive  bool
	include    []string // grep --include: only these names are read
	excludeDir []string // grep --exclude-dir: these folders are skipped
}

// secretRes are the secret denies as regexps over a full path, matched
// case-insensitively: the Mac's disk doesn't care about case.
var secretRes = struct {
	sync.Mutex
	key string
	res []*regexp.Regexp
}{}

// secretRegexps compiles the denies for a home and ox's home: a ~/.ox rule
// covers ox's home wherever OX_HOME puts it, and each path also as its
// symlinks resolve.
func secretRegexps(home, oxHome string) []*regexp.Regexp {
	secretRes.Lock()
	defer secretRes.Unlock()
	key := home + "\x00" + oxHome
	if secretRes.key == key && secretRes.res != nil {
		return secretRes.res
	}
	both := func(p string) []string {
		out := []string{filepath.Clean(p)}
		if real := followLinks(p); real != out[0] {
			out = append(out, real)
		}
		return out
	}
	var oxes []string
	if oxHome != "" && filepath.Clean(oxHome) != filepath.Join(home, ".ox") {
		oxes = both(oxHome)
	}
	var out []*regexp.Regexp
	add := func(p string) {
		out = append(out, regexp.MustCompile("(?i)^"+ruleRegexp(p)+"$"))
	}
	for _, r := range secrets {
		p, ok := strings.CutPrefix(r, "Read(")
		if !ok {
			continue
		}
		p = strings.TrimSuffix(p, ")")
		switch {
		case strings.HasPrefix(p, "~/"):
			for _, h := range both(home) {
				add(h + p[1:])
			}
			if rest, ok := strings.CutPrefix(p, "~/.ox/"); ok {
				for _, o := range oxes {
					add(o + "/" + rest)
				}
			}
		case strings.HasPrefix(p, "//"):
			add(p[1:])
		}
	}
	secretRes.key, secretRes.res = key, out
	return out
}

// ruleRegexp turns a permission rule's path pattern into a regexp: ** any
// folders, * and ? within a name.
func ruleRegexp(p string) string {
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		switch {
		case strings.HasPrefix(p[i:], "/**/"):
			b.WriteString("/(.*/)?")
			i += 3
		case p[i:] == "/**":
			b.WriteString("(/.*)?")
			i = len(p)
		case strings.HasPrefix(p[i:], "**"):
			b.WriteString(".*")
			i++
		case p[i] == '*':
			b.WriteString("[^/]*")
		case p[i] == '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(p[i : i+1]))
		}
	}
	return b.String()
}

// isSecret says a path matches a secret deny.
func (pol shellPolicy) isSecret(p string) bool {
	for _, re := range secretRegexps(pol.Home, pol.OxHome) {
		if re.MatchString(p) {
			return true
		}
	}
	return false
}

// readPaths checks every path a command reads.
func (a *analysis) readPaths(vals []val, e *env, o readOpts) {
	for _, v := range vals {
		if a.kind >= kindRefuse {
			return
		}
		if !v.known {
			a.ask("it reads a path ox can't know before it runs")
			return
		}
		if v.s == "-" || quietSink(v.s) {
			continue
		}
		if v.s == "" {
			continue
		}
		for _, p := range a.resolve(v.s, e) {
			if v.glob {
				a.checkGlob(p, o)
			} else {
				a.checkPath(p, o)
			}
		}
	}
}

// resolve is a path against every folder the shell may be in.
func (a *analysis) resolve(p string, e *env) []string {
	if filepath.IsAbs(p) {
		return []string{filepath.Clean(p)}
	}
	if e.cwds == nil {
		a.ask("it reads %s, and ox can't tell which folder it's in", p)
		return nil
	}
	out := make([]string, 0, len(e.cwds))
	for _, c := range e.cwds {
		out = append(out, filepath.Join(c, p))
	}
	return out
}

// followLinks is a path through its symlinks, as far as it exists.
func followLinks(p string) string {
	if r, err := realPath(p); err == nil {
		return r
	}
	return p
}

// inRoots says a path is inside a folder reads may touch.
func (a *analysis) inRoots(p string) bool {
	for _, r := range a.p.Roots {
		if p == r || strings.HasPrefix(p, r+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// checkPath refuses a secret, asks outside the roots, and walks a folder
// a recursive read goes through.
func (a *analysis) checkPath(p string, o readOpts) {
	p = filepath.Clean(p)
	real := followLinks(p)
	if a.p.isSecret(p) || a.p.isSecret(real) {
		a.refuse("it reads %s, which is on the secret deny list", tilde(p))
		return
	}
	if !a.inRoots(real) {
		a.ask("it reads %s, outside the folders reads run in", tilde(p))
		return
	}
	if o.recursive {
		if fi, err := os.Stat(real); err == nil && fi.IsDir() {
			a.walk(real, o, nil, -1)
		}
	}
}

// checkGlob checks what a glob could match: every file under its fixed
// part that the pattern matches, and for a recursive read everything under
// a folder it matches.
func (a *analysis) checkGlob(p string, o readOpts) {
	cut := strings.IndexAny(p, "*?[]^#~")
	base := filepath.Dir(p[:cut+1])
	real := followLinks(base)
	if a.p.isSecret(base) || a.p.isSecret(real) {
		a.refuse("it reads %s, which is on the secret deny list", tilde(base))
		return
	}
	if !a.inRoots(real) {
		a.ask("it reads %s, outside the folders reads run in", tilde(base))
		return
	}
	rest := strings.TrimPrefix(p[len(base):], "/")
	re, err := regexp.Compile("(?i)^" + regexp.QuoteMeta(real) + "/" + globRegexp(rest, false) + "$")
	if err != nil {
		a.ask("ox can't follow the glob %s", p)
		return
	}
	depth := -1
	if !strings.Contains(rest, "**") {
		depth = strings.Count(rest, "/") + 1
	}
	a.walk(real, o, re, depth)
}

// walk looks through a folder for a secret the command would read. match,
// when set, is a glob: only what it matches is read, and a folder it
// matches is read through only by a recursive read. depth, when not -1,
// is as deep as the glob reaches.
func (a *analysis) walk(root string, o readOpts, match *regexp.Regexp, depth int) {
	n := 0
	errStop := errors.New("stop")
	_ = filepath.WalkDir(root, func(q string, d fs.DirEntry, err error) error {
		if a.stopped() {
			return errStop
		}
		if err != nil {
			return nil
		}
		n++
		if n > a.p.WalkMax {
			a.ask("%s holds too many files to check for secrets", tilde(root))
			return errStop
		}
		if q == root {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if matchAny(o.excludeDir, name) {
				return filepath.SkipDir
			}
			if match == nil {
				if a.p.isSecret(q) {
					a.refuse("it reads %s, which is on the secret deny list", tilde(q))
					return errStop
				}
				return nil
			}
			if match.MatchString(q) {
				if a.p.isSecret(q) {
					a.refuse("it reads %s, which is on the secret deny list", tilde(q))
					return errStop
				}
				if o.recursive {
					a.walk(q, o, nil, -1)
					return filepath.SkipDir
				}
			}
			if depth >= 0 && strings.Count(strings.TrimPrefix(q, root), "/") >= depth {
				return filepath.SkipDir
			}
			return nil
		}
		if match != nil && !match.MatchString(q) {
			return nil
		}
		if len(o.include) > 0 && !matchAny(o.include, name) {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			target, err := filepath.EvalSymlinks(q)
			if err != nil {
				return nil
			}
			if a.p.isSecret(target) || a.p.isSecret(q) {
				a.refuse("it reads %s, which is on the secret deny list", tilde(q))
				return errStop
			}
			if fi, err := os.Stat(target); err == nil && fi.IsDir() && o.recursive {
				a.ask("%s links to a folder ox doesn't follow", tilde(q))
				return errStop
			}
			return nil
		}
		if a.p.isSecret(q) {
			a.refuse("it reads %s, which is on the secret deny list", tilde(q))
			return errStop
		}
		return nil
	})
}

func matchAny(globs []string, name string) bool {
	for _, g := range globs {
		if ok, _ := filepath.Match(g, name); ok {
			return true
		}
	}
	return false
}

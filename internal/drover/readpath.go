package drover

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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
	recursive bool
	include   []string // grep --include: only names one could match are read
	// secretAsks asks about a secret instead of refusing it: git grep reads
	// only what git tracks, which ox can't tell.
	secretAsks bool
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
		if v.glob && hasDotDot(v.s) {
			a.ask("a glob with .. in it")
			return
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

// resolve is a path against every folder the shell may be in, both as
// the shell writes it (lnk/.. is the folder lnk is in) and as the system
// opens it (lnk/.. is the folder lnk points into).
func (a *analysis) resolve(p string, e *env) []string {
	if filepath.IsAbs(p) {
		return bothWays(filepath.Clean(p), p)
	}
	if e.cwds == nil {
		a.ask("it reads %s, and ox can't tell which folder it's in", p)
		return nil
	}
	var out []string
	for _, c := range e.cwds {
		for _, q := range bothWays(filepath.Join(c, p), c+"/"+p) {
			if !slices.Contains(out, q) {
				out = append(out, q)
			}
		}
	}
	return out
}

// bothWays is a path cleaned as text, and the same raw path as the system
// opens it.
func bothWays(clean, raw string) []string {
	if ph := physical(raw); ph != clean {
		return []string{clean, ph}
	}
	return []string{clean}
}

// physical is an absolute path as the system opens it: each symlink read
// where it is met, and .. the folder above what it points to. A part that
// doesn't exist is kept as it is.
func physical(raw string) string {
	parts := strings.Split(raw, "/")
	cur := "/"
	for i, links := 0, 0; i < len(parts); i++ {
		switch part := parts[i]; part {
		case "", ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, parts[i])
		if fi, err := os.Lstat(next); err == nil && fi.Mode()&fs.ModeSymlink != 0 && links < 40 {
			if t, err := os.Readlink(next); err == nil {
				links++
				if !filepath.IsAbs(t) {
					t = cur + "/" + t
				}
				parts = append(strings.Split(t, "/"), parts[i+1:]...)
				cur, i = "/", -1
				continue
			}
		}
		cur = next
	}
	return cur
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

// once says a path hasn't been checked this way yet: a loop's passes
// check the same paths again.
func (a *analysis) once(kind, p string, o readOpts) bool {
	if a.seen == nil {
		a.seen = map[string]bool{}
	}
	k := fmt.Sprintf("%s\x00%s\x00%v\x00%q\x00%v", kind, p, o.recursive, o.include, o.secretAsks)
	if a.seen[k] {
		return false
	}
	a.seen[k] = true
	return true
}

// secret refuses a secret read, or asks about it.
func (a *analysis) secret(p string, o readOpts) {
	if o.secretAsks {
		a.ask("it may read %s, which is on the secret deny list", tilde(p))
		return
	}
	a.refuse("it reads %s, which is on the secret deny list", tilde(p))
}

// checkPath refuses a secret, asks outside the roots, and walks a folder
// a recursive read goes through.
func (a *analysis) checkPath(p string, o readOpts) {
	p = filepath.Clean(p)
	if !a.once("path", p, o) {
		return
	}
	real := followLinks(p)
	if a.p.isSecret(p) || a.p.isSecret(real) {
		a.secret(p, o)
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
	if !a.once("glob", p, o) {
		return
	}
	cut := strings.IndexAny(p, "*?[]^#~")
	base := filepath.Dir(p[:cut+1])
	real := followLinks(base)
	if a.p.isSecret(base) || a.p.isSecret(real) {
		a.secret(base, o)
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
// is as deep as the glob reaches. A link to a folder the read could go
// through asks: ox doesn't follow it.
func (a *analysis) walk(root string, o readOpts, match *regexp.Regexp, depth int) {
	errStop := errors.New("stop")
	_ = filepath.WalkDir(root, func(q string, d fs.DirEntry, err error) error {
		if a.stopped() {
			return errStop
		}
		if err != nil {
			return nil
		}
		a.walked++
		if a.walked > a.p.WalkMax {
			a.ask("%s holds too many files to check for secrets", tilde(root))
			return errStop
		}
		if q == root {
			return nil
		}
		level := strings.Count(strings.TrimPrefix(q, root), "/")
		if d.Type()&fs.ModeSymlink != 0 {
			target, err := filepath.EvalSymlinks(q)
			if err != nil {
				return nil
			}
			if fi, err := os.Stat(target); err == nil && fi.IsDir() {
				if o.recursive || (match != nil && (depth < 0 || level < depth)) {
					a.ask("%s links to a folder ox doesn't follow", tilde(q))
					return errStop
				}
				return nil
			}
			if match != nil && !match.MatchString(q) {
				return nil
			}
			if len(o.include) > 0 && !includes(o.include, q) {
				return nil
			}
			if a.p.isSecret(target) || a.p.isSecret(q) {
				a.secret(q, o)
				return errStop
			}
			return nil
		}
		if d.IsDir() {
			if match == nil {
				if a.p.isSecret(q) {
					a.secret(q, o)
					return errStop
				}
				return nil
			}
			if match.MatchString(q) {
				if a.p.isSecret(q) {
					a.secret(q, o)
					return errStop
				}
				if o.recursive {
					a.walk(q, o, nil, -1)
					return filepath.SkipDir
				}
			}
			if depth >= 0 && level >= depth {
				return filepath.SkipDir
			}
			return nil
		}
		if match != nil && !match.MatchString(q) {
			return nil
		}
		if len(o.include) > 0 && !includes(o.include, q) {
			return nil
		}
		if a.p.isSecret(q) {
			a.secret(q, o)
			return errStop
		}
		return nil
	})
}

// includes says one of grep's --include globs could match a file: on its
// name or its whole path, * crossing a slash, any case. A glob ox can't
// read matches everything.
func includes(globs []string, path string) bool {
	for _, g := range globs {
		if strings.ContainsAny(g, "{}") {
			return true
		}
		re, err := regexp.Compile("(?is)^(.*/)?" + globRegexp(g, true) + "$")
		if err != nil || re.MatchString(path) {
			return true
		}
	}
	return false
}

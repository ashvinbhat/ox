package drover

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"mvdan.cc/sh/v3/syntax"
)

// The commands ox knows, and what each one may do. A command not here asks.

// argSpec is how a command takes its arguments: every flag it may get is
// listed, and any other flag asks. Long flags match exactly: the tools take
// any unambiguous prefix, so an abbreviation could be a flag not listed.
type argSpec struct {
	short    string          // short flags that take no value
	shortVal string          // short flags that take a value
	long     []string        // long flags that take no value
	longVal  []string        // long flags that take a value: --x v or --x=v
	longOpt  []string        // long flags whose value is optional: --x or --x=v
	pathFlag map[string]bool // flags whose value is a file it reads ("-f", "--file")
	// permutes: a flag after a file name is still a flag (grep's
	// getopt_long), unless POSIXLY_CORRECT makes it a file name.
	permutes bool
}

// cmdArgs is a command's arguments split into flags and the rest.
type cmdArgs struct {
	flags map[string][]val // "-n", "--lines": values ("" for a plain flag)
	pos   []val
	late  []val // words after a file name taken as flags: file names too under POSIXLY_CORRECT
}

func (p cmdArgs) has(names ...string) bool {
	for _, n := range names {
		if _, ok := p.flags[n]; ok {
			return true
		}
	}
	return false
}

// parse splits args by spec. A flag not in the spec asks, and so does a
// flag after the first other word: BSD tools read it as a file, GNU ones
// as a flag, and ox can't tell which runs. A tool that permutes takes it
// as a flag, and keeps it in late to be checked as a file too.
func (a *analysis) parse(cmd string, args []val, s argSpec) (cmdArgs, bool) {
	out := cmdArgs{flags: map[string][]val{}}
	add := func(k string, v val) {
		out.flags[k] = append(out.flags[k], v)
		if s.pathFlag[k] {
			a.pathArgs = append(a.pathArgs, v)
		}
	}
	next := func(i *int, name string) (val, bool) {
		if *i+1 >= len(args) {
			a.ask("%s %s needs a value", cmd, name)
			return val{}, false
		}
		*i++
		if !args[*i].known {
			a.ask("%s %s gets a value ox can't know", cmd, name)
			return val{}, false
		}
		return args[*i], true
	}
	lateAt := -1
	flush := func(end int) {
		if lateAt >= 0 {
			out.late = append(out.late, args[lateAt:end]...)
			lateAt = -1
		}
	}
	for i := 0; i < len(args); i++ {
		flush(i)
		w := args[i]
		if !w.known {
			a.ask("%s gets a word ox can't know before it runs", cmd)
			return out, false
		}
		flag := strings.HasPrefix(w.s, "-") && len(w.s) > 1
		if flag && len(out.pos) > 0 {
			if !s.permutes {
				if w.s != "--" {
					a.ask("%s gets %s after a file name", cmd, w.s)
					return out, false
				}
			} else {
				lateAt = i
			}
		}
		switch {
		case w.s == "--":
			flush(i + 1)
			out.pos = append(out.pos, args[i+1:]...)
			return out, true
		case strings.HasPrefix(w.s, "--"):
			name, value, hasValue := strings.Cut(w.s, "=")
			n := name[2:]
			switch {
			case slices.Contains(s.long, n) && !hasValue:
				add(name, val{known: true})
			case slices.Contains(s.longOpt, n):
				add(name, val{s: value, known: true})
			case slices.Contains(s.longVal, n):
				if hasValue {
					add(name, val{s: value, known: true})
					continue
				}
				v, ok := next(&i, name)
				if !ok {
					return out, false
				}
				add(name, v)
			default:
				a.ask("%s %s isn't a flag ox knows", cmd, name)
				return out, false
			}
		case flag:
			cluster := w.s[1:]
			for j := 0; j < len(cluster); j++ {
				ch := cluster[j]
				switch {
				case strings.IndexByte(s.shortVal, ch) >= 0:
					if j+1 < len(cluster) {
						add("-"+string(ch), val{s: cluster[j+1:], known: true})
					} else {
						v, ok := next(&i, "-"+string(ch))
						if !ok {
							return out, false
						}
						add("-"+string(ch), v)
					}
					j = len(cluster)
				case strings.IndexByte(s.short, ch) >= 0:
					add("-"+string(ch), val{known: true})
				default:
					a.ask("%s -%c isn't a flag ox knows", cmd, ch)
					return out, false
				}
			}
		default:
			out.pos = append(out.pos, w)
		}
	}
	flush(len(args))
	return out, true
}

// The plain reads, by how they take their arguments: the BSD tools on his
// Mac, which ox's rewrite runs past any alias or function of the same name.
var (
	catSpec  = argSpec{short: "belnstuv"}
	headSpec = argSpec{shortVal: "nc"}
	tailSpec = argSpec{short: "qr", shortVal: "nbc"}
	wcSpec   = argSpec{short: "clmw"}
	cutSpec  = argSpec{short: "nsw", shortVal: "bcdf"}
	sortSpec = argSpec{short: "bcCdfghiMmnRrsuVz", shortVal: "ktS",
		long: []string{"reverse", "numeric-sort", "unique", "ignore-case", "human-numeric-sort", "version-sort",
			"general-numeric-sort", "month-sort", "stable", "zero-terminated", "ignore-leading-blanks", "dictionary-order",
			"ignore-nonprinting", "random-sort", "merge"},
		longVal: []string{"key", "field-separator", "buffer-size"}}
	uniqSpec = argSpec{short: "cdiu", shortVal: "fs"}
	grepSpec = argSpec{short: "abcEFGHhIiLlnoqRrsUuvwxz", shortVal: "ABCefmdD",
		long: []string{"recursive", "ignore-case", "line-number", "count", "files-with-matches", "files-without-match",
			"fixed-strings", "extended-regexp", "basic-regexp", "word-regexp", "line-regexp", "invert-match", "only-matching",
			"no-filename", "with-filename", "null", "quiet", "silent", "no-messages", "text", "byte-offset"},
		longOpt:  []string{"color", "colour", "context"},
		longVal:  []string{"regexp", "file", "max-count", "after-context", "before-context", "include", "exclude", "exclude-dir", "directories", "devices"},
		pathFlag: map[string]bool{"-f": true, "--file": true},
		permutes: true}
	shaSpec      = argSpec{short: "bt", shortVal: "a"}
	statSpec     = argSpec{short: "FLlnqrsx", shortVal: "ft"}
	jqSpec       = argSpec{short: "nrjcsSeaCMR", shortVal: "f", long: []string{"raw-output", "join-output", "compact-output", "slurp", "null-input", "exit-status", "sort-keys", "ascii-output", "raw-input", "color-output", "monochrome-output", "tab", "seq", "stream", "stream-errors", "unbuffered", "raw-output0"}, longVal: []string{"indent", "from-file"}, pathFlag: map[string]bool{"-f": true, "--from-file": true}}
	lsSpec       = argSpec{short: "1@ABCFGHLOPRSTUWabcdefghiklmnopqrstuvwxy%,", longOpt: []string{"color"}}
	dateSpec     = argSpec{short: "jnRu", shortVal: "rvf"}
	readSpec     = argSpec{short: "r"}
	cdSpec       = argSpec{}
	trSpec       = argSpec{short: "Ccdsu"}
	basenameSpec = argSpec{short: "a", shortVal: "s"}
	dirnameSpec  = argSpec{}
	realpathSpec = argSpec{short: "q"}
)

// jqUnsafe are jq words that read past its input: the environment, or a
// module or data file off its search path. A word after a dot is a field
// (.env), not the builtin.
var jqUnsafe = regexp.MustCompile(`\$ENV\b|\$__prog|(^|[^.\w$])(env|import|include|input_filename|modulemeta|get_search_list|get_jq_origin|get_prog_origin)\b`)

// run checks one command by name.
func (a *analysis) run(name string, args []val, e *env) (ok, bad *env) {
	a.pathArgs = nil
	switch name {
	case "true", "false", ":", "pwd", "echo":
		return e, e
	case "test", "[":
		a.testArgs(name, args)
		return e, e
	case "basename", "dirname", "realpath":
		a.parse(name, args, map[string]argSpec{"basename": basenameSpec, "dirname": dirnameSpec, "realpath": realpathSpec}[name])
		return e, e
	case "printf":
		a.printf(args)
		return e, e
	case "tr":
		if p, ok := a.parse(name, args, trSpec); ok {
			for _, w := range p.pos {
				if w.glob {
					a.ask("tr gets an unquoted glob")
				}
			}
		}
		return e, e
	case "cd":
		return a.cd(args, e)
	case "read":
		p, ok := a.parse(name, args, readSpec)
		if !ok {
			return e, e
		}
		ne := e.clone()
		for _, w := range p.pos {
			if !a.varName(w.s) {
				return e, e
			}
			ne.vars[w.s] = val{}
		}
		if len(p.pos) == 0 {
			ne.vars["REPLY"] = val{}
		}
		return ne, e
	case "cat":
		if p, ok := a.parse(name, args, catSpec); ok {
			a.readPaths(p.pos, e, readOpts{})
		}
	case "head":
		if p, ok := a.parse(name, numFlag(args), headSpec); ok {
			a.readPaths(p.pos, e, readOpts{})
		}
	case "tail":
		if p, ok := a.parse(name, numFlag(args), tailSpec); ok {
			a.readPaths(p.pos, e, readOpts{})
		}
	case "wc":
		if p, ok := a.parse(name, args, wcSpec); ok {
			a.readPaths(p.pos, e, readOpts{})
		}
	case "cut":
		if p, ok := a.parse(name, args, cutSpec); ok {
			a.readPaths(p.pos, e, readOpts{})
		}
	case "sort":
		if p, ok := a.parse(name, args, sortSpec); ok {
			a.readPaths(p.pos, e, readOpts{})
		}
	case "uniq":
		if p, ok := a.parse(name, args, uniqSpec); ok {
			pos := p.pos
			if len(pos) == 2 && pos[1].known && (pos[1].s == "-" || pos[1].s == "/dev/stdout") {
				pos = pos[:1]
			}
			if len(pos) > 1 {
				a.ask("uniq's second file is where it writes")
				break
			}
			a.readPaths(pos, e, readOpts{})
		}
	case "shasum":
		if p, ok := a.parse(name, args, shaSpec); ok {
			a.readPaths(p.pos, e, readOpts{})
		}
	case "stat":
		if p, ok := a.parse(name, args, statSpec); ok {
			a.readPaths(p.pos, e, readOpts{})
		}
	case "ls":
		if p, ok := a.parse(name, args, lsSpec); ok {
			a.readPaths(orHere(p.pos), e, readOpts{recursive: p.has("-R")})
		}
	case "date":
		if p, ok := a.parse(name, args, dateSpec); ok {
			for _, w := range p.pos {
				if !strings.HasPrefix(w.s, "+") && !p.has("-j") {
					a.ask("date with a date sets the clock")
				}
			}
		}
	case "sed":
		a.sed(args, e)
	case "grep", "egrep", "fgrep":
		a.grep(name, args, e)
	case "jq":
		a.jq(args, e)
	case "git":
		a.git(args, e)
	case "gh":
		a.gh(args, e)
	case "ox":
		a.ox(args, e)
	case "yoke":
		a.yoke(args, e)
	default:
		a.unknownCmd(name, args, e)
	}
	return e, e
}

// testArgs checks test and [: bash's -v and -R evaluate a subscript, and
// its number comparisons take only numbers here.
func (a *analysis) testArgs(name string, args []val) {
	for i, w := range args {
		if !w.known {
			continue
		}
		switch w.s {
		case "-v", "-R":
			a.ask("%s %s can run commands", name, w.s)
			return
		case "-eq", "-ne", "-lt", "-le", "-gt", "-ge":
			for _, j := range []int{i - 1, i + 1} {
				if j < 0 || j >= len(args) || !args[j].known || !isDigits(strings.TrimPrefix(args[j].s, "-")) {
					a.ask("%s %s compares a value ox can't know is a number", name, w.s)
					return
				}
			}
		}
	}
}

// printf runs as the BSD printf: zsh's own evaluates a number argument as
// arithmetic, which can run a command, so a flag, or an argument that could
// hold one, asks either way.
func (a *analysis) printf(args []val) {
	if len(args) == 0 {
		return
	}
	if !args[0].known || strings.HasPrefix(args[0].s, "-") {
		a.ask("printf with a flag")
		return
	}
	for _, w := range args[1:] {
		if w.known && strings.ContainsAny(w.s, "$`[(") {
			a.ask("printf gets an argument that could run a command")
			return
		}
	}
}

// numFlag reads head's and tail's -15 as -n 15.
func numFlag(args []val) []val {
	out := make([]val, 0, len(args))
	for _, w := range args {
		if w.known && len(w.s) > 1 && w.s[0] == '-' && isDigits(w.s[1:]) {
			out = append(out, val{s: "-n", known: true}, val{s: w.s[1:], known: true})
			continue
		}
		out = append(out, w)
	}
	return out
}

func orHere(pos []val) []val {
	if len(pos) == 0 {
		return []val{{s: ".", known: true}}
	}
	return pos
}

// cd moves the shell: the read paths after it resolve there, through its
// symlinks or not. A relative folder runs as ./folder, so $CDPATH and zsh's
// cdable_vars can't send it elsewhere.
func (a *analysis) cd(args []val, e *env) (ok, bad *env) {
	p, good := a.parse("cd", args, cdSpec)
	if !good {
		return e, e
	}
	ne := e.clone()
	switch len(p.pos) {
	case 0:
		ne.cwds = []string{filepath.Clean(a.p.Home)}
	case 1:
		w := p.pos[0]
		switch {
		case !w.known || w.glob || w.s == "-" || strings.HasPrefix(w.s, "+"):
			ne.cwds = nil
		case w.s == "":
			a.ask("cd to an empty name")
			return e, e
		case filepath.IsAbs(w.s):
			ne.cwds = bothWays(filepath.Clean(w.s), w.s)
		case e.cwds == nil:
			ne.cwds = nil
		default:
			var dirs []string
			for _, c := range e.cwds {
				for _, d := range bothWays(filepath.Join(c, w.s), c+"/"+w.s) {
					if !slices.Contains(dirs, d) {
						dirs = append(dirs, d)
					}
				}
			}
			ne.cwds = dirs
			if len(dirs) > 8 {
				ne.cwds = nil
			}
		}
		if w.known && !w.glob && w.s != "-" && !strings.HasPrefix(w.s, "+") && !filepath.IsAbs(w.s) && !dotted(w.s) && a.cur != nil {
			at := len(args) - len(p.pos) + 1
			a.insert(a.cur.Args[at].Pos().Offset(), "./")
		}
	default:
		a.ask("cd with two words replaces part of the path in zsh")
		return e, e
	}
	if enterable(ne.cwds) {
		bad := e.clone()
		bad.unlikely = true
		return ne, bad
	}
	return ne, e
}

// enterable says every folder a cd may land in exists and can be entered.
func enterable(dirs []string) bool {
	if len(dirs) == 0 {
		return false
	}
	for _, d := range dirs {
		if fi, err := os.Stat(d); err != nil || !fi.IsDir() || syscall.Access(d, 1) != nil {
			return false
		}
	}
	return true
}

// dotted says a relative path starts at the folder the shell is in.
func dotted(p string) bool {
	return p == "." || p == ".." || strings.HasPrefix(p, "./") || strings.HasPrefix(p, "../")
}

func (a *analysis) grep(name string, args []val, e *env) {
	p, ok := a.parse(name, args, grepSpec)
	if !ok {
		return
	}
	o := readOpts{recursive: p.has("-r", "-R", "--recursive")}
	for _, d := range append(p.flags["-d"], p.flags["--directories"]...) {
		switch d.s {
		case "read", "skip":
		case "recurse":
			o.recursive = true
		default:
			a.ask("grep -d %s", d.s)
			return
		}
	}
	for _, d := range append(p.flags["-D"], p.flags["--devices"]...) {
		if d.s != "read" && d.s != "skip" {
			a.ask("grep -D %s", d.s)
			return
		}
	}
	for _, v := range p.flags["--include"] {
		o.include = append(o.include, v.s)
	}
	files := p.pos
	if !p.has("-e", "--regexp", "-f", "--file") {
		if len(files) == 0 {
			a.ask("grep needs a pattern")
			return
		}
		files = files[1:]
	}
	a.readPaths(a.pathArgs, e, readOpts{})
	a.readPaths(p.late, e, readOpts{})
	if len(files) == 0 && o.recursive {
		files = []val{{s: ".", known: true}}
	}
	a.readPaths(files, e, o)
}

// sedLines is the one sed script ox reads: print a line or a range,
// sed -n '60,80p'. Any other script may write a file or run a command.
var sedLines = regexp.MustCompile(`^([0-9]+|\$)(,([0-9]+|\$))?p$`)

// sed reads with -n and a line range only.
func (a *analysis) sed(args []val, e *env) {
	if len(args) < 2 || !args[0].known || args[0].s != "-n" || !args[1].known || !sedLines.MatchString(args[1].s) {
		a.ask("sed reads only as sed -n 'N,Mp'")
		return
	}
	for _, w := range args[2:] {
		if w.known && strings.HasPrefix(w.s, "-") && w.s != "-" {
			a.ask("sed gets %s after its script", w.s)
			return
		}
	}
	a.readPaths(args[2:], e, readOpts{})
}

func (a *analysis) jq(args []val, e *env) {
	// --arg, --argjson, --slurpfile and --rawfile take two words.
	var rest []val
	var files []val
	for i := 0; i < len(args); i++ {
		w := args[i]
		if w.known {
			switch w.s {
			case "--arg", "--argjson", "--slurpfile", "--rawfile":
				if i+2 >= len(args) || !args[i+1].known || !args[i+2].known {
					a.ask("jq %s needs a name and a value ox can know", w.s)
					return
				}
				if w.s == "--slurpfile" || w.s == "--rawfile" {
					files = append(files, args[i+2])
				}
				i += 2
				continue
			}
		}
		rest = append(rest, w)
	}
	p, ok := a.parse("jq", rest, jqSpec)
	if !ok {
		return
	}
	pos := p.pos
	if len(a.pathArgs) == 0 {
		if len(pos) == 0 {
			a.ask("jq needs a filter")
			return
		}
		if !a.jqFilter(pos[0]) {
			return
		}
		pos = pos[1:]
	}
	a.readPaths(slices.Concat(files, a.pathArgs, pos), e, readOpts{})
}

func (a *analysis) jqFilter(f val) bool {
	if !f.known {
		a.ask("a jq filter ox can't know")
		return false
	}
	if jqUnsafe.MatchString(f.s) {
		a.ask("the jq filter reads the environment or a file")
		return false
	}
	return true
}

// gitSpec is the flags one git read takes. git takes any unambiguous
// prefix of a long flag, so only these exact names pass. A long flag's
// value goes after =; a separate word would be read as a path.
type gitSpec struct {
	short     string   // single letters, alone or in a cluster
	shortVal  string   // a letter whose value is glued or the next word (-n 5)
	shortGlue string   // a letter whose value is glued, never the next word (-U3)
	long      []string // --x
	longEq    []string // --x=value
	digits    bool     // -5
	pos       string   // "revs": revisions and paths; "list": git branch's patterns
}

var (
	gitLogLong = []string{"oneline", "graph", "decorate", "no-decorate", "stat", "shortstat", "numstat", "name-only", "name-status",
		"patch", "no-patch", "no-merges", "merges", "first-parent", "reverse", "all", "branches", "tags", "remotes", "abbrev-commit",
		"no-abbrev-commit", "follow", "left-right", "cherry-pick", "cherry-mark", "ancestry-path", "topo-order", "date-order",
		"author-date-order", "raw", "summary", "full-history", "simplify-by-decoration", "source", "boundary", "no-color",
		"ignore-all-space", "ignore-space-change", "word-diff", "color-words", "minimal", "histogram", "patience", "full-diff",
		"relative-date", "compact-summary", "no-renames", "find-renames", "parents", "children", "regexp-ignore-case", "all-match",
		"invert-grep", "extended-regexp", "fixed-strings", "cached", "staged", "merge-base", "quiet", "exit-code", "check",
		"no-ext-diff", "no-textconv", "relative", "dirstat", "pretty"}
	gitLogEq = []string{"format", "pretty", "date", "since", "until", "after", "before", "author", "committer", "grep", "max-count",
		"skip", "diff-filter", "unified", "stat", "color", "decorate", "abbrev", "relative", "find-renames", "word-diff", "branches",
		"tags", "remotes", "max-parents", "min-parents", "dirstat"}
	gitLog = gitSpec{short: "pswuiMRb", shortVal: "n", shortGlue: "USG", long: gitLogLong, longEq: gitLogEq, digits: true, pos: "revs"}
)

// gitSpecs are git's reads and the flags each takes.
var gitSpecs = map[string]gitSpec{
	"log":  gitLog,
	"show": gitLog,
	"diff": gitLog,
	"status": {short: "sbzv", shortGlue: "u", long: []string{"short", "branch", "porcelain", "long", "show-stash", "ahead-behind",
		"no-ahead-behind", "ignored", "verbose", "null"}, longEq: []string{"porcelain", "untracked-files", "ignored"}, pos: "revs"},
	"rev-parse": {short: "q", long: []string{"abbrev-ref", "short", "verify", "quiet", "show-toplevel", "git-dir", "absolute-git-dir",
		"is-inside-work-tree", "is-inside-git-dir", "is-bare-repository", "symbolic-full-name", "symbolic", "git-common-dir",
		"show-prefix", "show-cdup"}, longEq: []string{"short", "abbrev-ref"}, pos: "revs"},
	"ls-files": {short: "zctvdmoiskux", shortVal: "x", long: []string{"cached", "deleted", "modified", "others", "ignored", "stage",
		"killed", "unmerged", "directory", "no-empty-directory", "full-name", "error-unmatch", "exclude-standard"},
		longEq: []string{"exclude", "abbrev", "format"}, pos: "revs"},
	"blame": {short: "wsltcnefp", shortVal: "L", long: []string{"porcelain", "line-porcelain", "show-email", "show-name",
		"show-number", "root", "incremental", "minimal"}, longEq: []string{"date", "abbrev"}, pos: "revs"},
	"cat-file": {short: "ptse", pos: "revs"},
	"grep": {short: "nilvwcqhHIEFGPzoLaWp", shortVal: "eABCm", long: []string{"line-number", "ignore-case", "invert-match",
		"word-regexp", "count", "files-with-matches", "files-without-match", "name-only", "extended-regexp", "fixed-strings",
		"basic-regexp", "perl-regexp", "full-name", "no-color", "heading", "break", "show-function", "function-context",
		"all-match", "null", "column", "only-matching", "cached", "text", "quiet", "and", "or", "not"},
		longEq: []string{"context", "after-context", "before-context", "max-count", "max-depth", "color"}, digits: true, pos: "revs"},
	"merge-base": {long: []string{"is-ancestor", "all", "fork-point", "octopus", "independent"}, pos: "revs"},
	"branch": {short: "alrv", long: []string{"list", "all", "remotes", "verbose", "show-current", "no-color", "ignore-case",
		"omit-empty", "no-column"}, longEq: []string{"sort", "format", "contains", "no-contains", "merged", "no-merged",
		"points-at", "color", "abbrev"}, pos: "list"},
}

func (a *analysis) git(args []val, e *env) {
	cwds := e.cwds
	i := 0
	for ; i < len(args); i++ {
		w := args[i]
		if !w.known {
			a.ask("git gets a word ox can't know")
			return
		}
		if !strings.HasPrefix(w.s, "-") {
			break
		}
		switch w.s {
		case "--no-pager", "-P", "--no-optional-locks", "--literal-pathspecs", "--no-replace-objects":
		case "-C":
			if i+1 >= len(args) || !args[i+1].known || args[i+1].glob {
				a.ask("git -C needs a folder ox can know")
				return
			}
			i++
			dirs := a.resolve(args[i].s, &env{cwds: cwds})
			if dirs == nil {
				return
			}
			cwds = dirs
		default:
			a.ask("git %s changes how git runs", w.s)
			return
		}
	}
	if i >= len(args) {
		a.ask("git with nothing to do")
		return
	}
	sub := args[i].s
	spec, ok := gitSpecs[sub]
	if !ok {
		a.gitOther(sub, i, args[i+1:], &env{cwds: cwds, vars: e.vars})
		return
	}
	if cwds == nil {
		a.ask("ox can't tell which repo git reads")
		return
	}
	for _, c := range cwds {
		if !a.inRoots(followLinks(c)) {
			a.ask("git reads a repo outside the folders reads run in")
			return
		}
	}
	var pos []string
	rest := args[i+1:]
	afterDash, list, pattern := false, false, sub == "grep"
	for _, w := range rest {
		if w.s == "--" {
			break
		}
		if strings.HasPrefix(w.s, "-") && !strings.HasPrefix(w.s, "--") && strings.Contains(w.s, "e") {
			pattern = false // the pattern is -e's: every other word is a path
		}
	}
	for j := 0; j < len(rest); j++ {
		w := rest[j]
		if !w.known {
			a.ask("git %s gets a word ox can't know", sub)
			return
		}
		s := w.s
		switch {
		case afterDash || !strings.HasPrefix(s, "-") || s == "-":
			if pattern {
				pattern = false
				continue
			}
			if !a.gitArg(sub, w, cwds, afterDash) {
				return
			}
			pos = append(pos, s)
		case s == "--":
			afterDash = true
		case strings.HasPrefix(s, "--"):
			name, _, eq := strings.Cut(s[2:], "=")
			if !(eq && slices.Contains(spec.longEq, name)) && !(!eq && slices.Contains(spec.long, name)) {
				a.ask("git %s --%s isn't a flag ox knows", sub, name)
				return
			}
			if name == "list" {
				list = true
			}
		case spec.digits && isDigits(s[1:]):
		default:
			cluster := s[1:]
			for k := 0; k < len(cluster); k++ {
				ch := cluster[k]
				switch {
				case strings.IndexByte(spec.shortGlue, ch) >= 0:
					k = len(cluster) // a separate value is checked as a path

				case strings.IndexByte(spec.shortVal, ch) >= 0:
					if k+1 >= len(cluster) {
						if j+1 >= len(rest) || !rest[j+1].known {
							a.ask("git %s -%c needs a value", sub, ch)
							return
						}
						j++
					}
					k = len(cluster)
				case strings.IndexByte(spec.short, ch) >= 0:
					if sub == "branch" && ch == 'l' {
						list = true
					}
				default:
					a.ask("git %s -%c isn't a flag ox knows", sub, ch)
					return
				}
			}
		}
	}
	switch {
	case spec.pos == "list" && len(pos) > 0 && !list:
		a.ask("git branch with a name makes a branch")
	case sub == "grep":
		// git grep reads every tracked file under the folder: one that's
		// on the deny list asks, as ox can't tell if git tracks it.
		a.readPaths([]val{{s: ".", known: true}}, &env{cwds: cwds}, readOpts{recursive: true, secretAsks: true})
	}
}

// gitOther is a git subcommand that isn't a read: a checkout, switch or
// fetch in one of ox's own checkouts runs, a part he may always allow
// asks with Always, and a send, merge or delete asks with none.
func (a *analysis) gitOther(sub string, at int, rest []val, e *env) {
	if a.oxCheckout(sub, at, rest, e) {
		return
	}
	switch {
	case slices.Contains(gitStop, sub):
		a.stop = true
		a.ask("git %s sends, merges or throws work away", sub)
	case slices.Contains(gitLearn, sub):
		for _, w := range rest {
			if w.known && slices.Contains(gitStopFlags, w.s) {
				a.stop = true
				a.ask("git %s %s throws work away", sub, w.s)
				return
			}
		}
		a.learnable([]string{"git", sub}, rest, e)
	default:
		a.ask("git %s isn't a read, and ox never learns it", sub)
	}
}

// oxCheckout runs git checkout, switch or fetch in a checkout ox made
// (~/.ox/worktrees/<repo>/<name>, linked to ox's clone): it moves only
// that checkout, never his work. A checkout takes one revision and runs
// as git checkout <rev> --, so a name can't be a file it throws edits
// away from; a fetch takes origin and plain names, no refspec. Hooks are
// off.
func (a *analysis) oxCheckout(sub string, at int, rest []val, e *env) bool {
	if sub != "checkout" && sub != "switch" && sub != "fetch" {
		return false
	}
	if len(e.cwds) == 0 || a.cur == nil {
		return false
	}
	var dirs []string
	for _, c := range e.cwds {
		d, ok := a.oxWorktree(c)
		if !ok {
			return false
		}
		if !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	flags := map[string][]string{
		"checkout": {"-q", "--quiet", "--detach"},
		"switch":   {"-q", "--quiet", "-d", "--detach"},
		"fetch":    {"-q", "--quiet", "--prune", "-p", "--tags", "--no-tags"},
	}[sub]
	var names []int
	for j, w := range rest {
		switch {
		case !w.known || w.glob:
			return false
		case strings.HasPrefix(w.s, "-"):
			if !slices.Contains(flags, w.s) {
				return false
			}
		case !gitRef.MatchString(w.s) || strings.Contains(w.s, ".."):
			return false
		default:
			names = append(names, j)
		}
	}
	switch sub {
	case "checkout", "switch":
		if len(names) != 1 {
			return false
		}
	case "fetch":
		if len(names) > 0 && rest[names[0]].s != "origin" {
			return false
		}
	}
	a.insert(a.cur.Args[0].End().Offset(), " -c core.hooksPath=/dev/null")
	if sub == "checkout" {
		a.insert(a.cur.Args[at+2+names[0]].End().Offset(), " --")
	}
	words := []string{"git", sub}
	for _, w := range rest {
		words = append(words, w.s)
	}
	a.local = append(a.local, fmt.Sprintf("Ran %s in ox's checkout %s", strings.Join(words, " "), tilde(dirs[0])))
	return true
}

// gitRef is a branch, tag, remote or commit name: no refspec, no option.
var gitRef = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)

// oxWorktree is the checkout ox made that a folder is in:
// ~/.ox/worktrees/<repo>/<name>, whose .git file links it to ox's clone
// in ~/.ox/repos.
func (a *analysis) oxWorktree(dir string) (string, bool) {
	if a.p.OxHome == "" {
		return "", false
	}
	for _, ox := range []string{filepath.Clean(a.p.OxHome), followLinks(a.p.OxHome)} {
		rest, ok := strings.CutPrefix(filepath.Clean(dir), filepath.Join(ox, "worktrees")+"/")
		if !ok {
			continue
		}
		parts := strings.Split(rest, "/")
		if len(parts) < 2 || parts[0] == "" || parts[1] == "" || strings.HasPrefix(parts[0], ".") || strings.HasPrefix(parts[1], ".") {
			return "", false
		}
		top := filepath.Join(ox, "worktrees", parts[0], parts[1])
		fi, err := os.Lstat(filepath.Join(top, ".git"))
		if err != nil || !fi.Mode().IsRegular() {
			return "", false
		}
		b, err := os.ReadFile(filepath.Join(top, ".git"))
		if err != nil {
			return "", false
		}
		gitdir := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(b)), "gitdir:"))
		for _, o := range []string{filepath.Clean(a.p.OxHome), followLinks(a.p.OxHome)} {
			repos := filepath.Join(o, "repos") + "/"
			if strings.HasPrefix(filepath.Clean(gitdir), repos) && !hasDotDot(gitdir) {
				return top, true
			}
		}
		return "", false
	}
	return "", false
}

// gitArg checks a revision, a rev:path, or a path git reads: none may
// leave the repo or name a secret.
func (a *analysis) gitArg(sub string, w val, cwds []string, afterDash bool) bool {
	s := w.s
	if !afterDash && strings.HasPrefix(s, ":") {
		a.ask("git %s %s reads the index or searches messages", sub, s)
		return false
	}
	path := s
	if _, after, found := strings.Cut(s, ":"); found && !afterDash {
		path = after
		if path == "" {
			return true
		}
		if filepath.IsAbs(path) || strings.HasPrefix(path, "~") || hasDotDot(path) {
			a.ask("git %s %s reads outside the repo", sub, s)
			return false
		}
		if secretName(filepath.Base(path)) {
			a.refuse("git %s reads %s, which is on the secret deny list", sub, path)
			return false
		}
		for _, c := range cwds {
			for d := c; ; d = filepath.Dir(d) {
				if a.p.isSecret(filepath.Join(d, path)) {
					a.refuse("git %s reads %s, which is on the secret deny list", sub, path)
					return false
				}
				if d == filepath.Dir(d) {
					break
				}
			}
		}
		return true
	}
	if filepath.IsAbs(path) || hasDotDot(path) {
		a.ask("git %s %s reads outside the repo", sub, s)
		return false
	}
	if secretName(filepath.Base(path)) {
		a.refuse("git %s reads %s, which is on the secret deny list", sub, path)
		return false
	}
	a.readPaths([]val{w}, &env{cwds: cwds}, readOpts{})
	return !a.stopped()
}

// hasDotDot says a path climbs out of where it starts.
func hasDotDot(p string) bool {
	return slices.Contains(strings.Split(p, "/"), "..")
}

// ghReads are the gh commands that only read.
var ghReads = map[string][]string{
	"pr":    {"view", "list", "checks", "diff", "status"},
	"issue": {"view", "list", "status"},
	"run":   {"view", "list"},
}

func (a *analysis) gh(args []val, e *env) {
	var words []string
	for _, w := range args {
		if !w.known {
			a.ask("gh gets a word ox can't know")
			return
		}
		words = append(words, w.s)
	}
	if len(words) == 0 {
		a.ask("gh with nothing to do")
		return
	}
	if !a.ghOnGitHub(words) || !a.ghPlain(words) {
		return
	}
	if words[0] == "api" {
		a.ghAPI(words[1:])
		return
	}
	if len(words) >= 2 && (words[0] == "pr" || words[0] == "issue") && words[1] == "comment" {
		a.send("gh", args, e, nil)
		return
	}
	if len(words) < 2 || !slices.Contains(ghReads[words[0]], words[1]) {
		switch {
		case len(words) < 2 || !subWord.MatchString(words[0]) || !subWord.MatchString(words[1]):
			a.ask("gh %s isn't a read ox knows", words[0])
		case words[0] != "search" && !slices.Contains(ghLocal, words[1]):
			a.stop = true
			a.ask("gh %s %s acts on GitHub as you", words[0], words[1])
		default:
			a.learnable([]string{"gh", words[0], words[1]}, args[2:], e)
		}
		return
	}
	for i := 2; i < len(words); i++ {
		w := words[i]
		name, value, has := strings.Cut(w, "=")
		switch {
		case name == "--jq" || name == "-q" || name == "--template" || name == "-t":
			if !has {
				if i+1 >= len(words) {
					a.ask("gh %s needs a value", name)
					return
				}
				i++
				value = words[i]
			}
			if (name == "--jq" || name == "-q") && !a.jqFilter(val{s: value, known: true}) {
				return
			}
		case strings.HasPrefix(w, "-q") && len(w) > 2:
			if !a.jqFilter(val{s: w[2:], known: true}) {
				return
			}
		}
	}
}

// ghOnGitHub says every word keeps gh on github.com: a URL to another
// host, -R host/owner/repo or --hostname would carry the command's words
// to a server ox doesn't know.
func (a *analysis) ghOnGitHub(words []string) bool {
	for i, w := range words {
		if strings.Contains(w, "://") && !strings.HasPrefix(w, "https://github.com/") && !strings.HasPrefix(w, "https://api.github.com/") {
			a.ask("gh reaches a host other than GitHub")
			return false
		}
		name, value, has := strings.Cut(w, "=")
		if strings.HasPrefix(name, "--hostname") {
			a.ask("gh --hostname reaches another host")
			return false
		}
		if name == "-R" || name == "--repo" || (strings.HasPrefix(w, "-R") && len(w) > 2) {
			switch {
			case has:
			case name == w && i+1 < len(words):
				value = words[i+1]
			case name == w:
				value = ""
			default:
				value = w[2:]
			}
			if !ghRepo.MatchString(value) {
				a.ask("gh -R %s names a host or no repo", value)
				return false
			}
		}
	}
	return true
}

// ghPlain says no word opens a browser or an editor, and no flags are
// packed into one word: gh reads -cR host/a/b as -c -R host/a/b. A word
// may start with one flag that takes a value: -Ra/b, -q.x, -Ffile, -bhi.
func (a *analysis) ghPlain(words []string) bool {
	for _, w := range words {
		name, _, _ := strings.Cut(w, "=")
		switch {
		case name == "--web" || name == "-w" || name == "--editor" || name == "-e":
			a.ask("gh %s opens a browser or an editor", name)
			return false
		case len(w) > 2 && w[0] == '-' && w[1] != '-' && strings.IndexByte("RqFb", w[1]) < 0:
			a.ask("gh gets %s, flags packed into one word", w)
			return false
		}
	}
	return true
}

// ghAPI allows a GET: no method but GET, no fields, no body.
func (a *analysis) ghAPI(words []string) {
	endpoint := ""
	for i := 0; i < len(words); i++ {
		w := words[i]
		name, value, has := strings.Cut(w, "=")
		next := func() (string, bool) {
			if has {
				return value, true
			}
			if i+1 >= len(words) {
				a.ask("gh api %s needs a value", name)
				return "", false
			}
			i++
			return words[i], true
		}
		switch {
		case name == "-X" || name == "--method":
			v, ok := next()
			if !ok {
				return
			}
			if !strings.EqualFold(v, "GET") {
				a.ask("gh api %s %s writes", name, v)
				return
			}
		case strings.HasPrefix(w, "-X") && len(w) > 2:
			if !strings.EqualFold(w[2:], "GET") {
				a.ask("gh api %s writes", w)
				return
			}
		case name == "-H" || name == "--header":
			v, ok := next()
			if !ok {
				return
			}
			if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(v)), "accept:") {
				a.ask("gh api sends a header ox doesn't know")
				return
			}
		case name == "--jq" || name == "-q":
			v, ok := next()
			if !ok || !a.jqFilter(val{s: v, known: true}) {
				return
			}
		case strings.HasPrefix(w, "-q") && len(w) > 2:
			if !a.jqFilter(val{s: w[2:], known: true}) {
				return
			}
		case name == "--template" || name == "-t" || name == "--cache" || name == "-p" || name == "--preview":
			if _, ok := next(); !ok {
				return
			}
		case w == "--paginate" || w == "--slurp" || w == "-i" || w == "--include" || w == "--silent" || w == "--verbose":
		case strings.HasPrefix(w, "-"):
			a.ask("gh api %s sends something", name)
			return
		default:
			if endpoint != "" {
				a.ask("gh api takes one endpoint")
				return
			}
			endpoint = w
		}
	}
	if endpoint == "" || strings.EqualFold(endpoint, "graphql") {
		a.ask("gh api graphql can write")
	}
}

// ox: its reads are the exact forms on Drover's allow list; bookkeeping
// and a review post are the rest it knows.
func (a *analysis) ox(args []val, e *env) {
	words, known := knownWords(args)
	if known && (matchesRules(append([]string{"ox"}, words...), readOnly) || helpOnly(words)) {
		return
	}
	switch {
	case len(args) == 2 && known && words[0] == "review" && words[1] == "start",
		len(args) >= 3 && len(args) <= 4 && known && words[0] == "review" && words[1] == "start" && prURL.MatchString(words[2]) && (len(words) == 3 || words[3] == "--json"):
		if len(args) == 2 {
			a.ask("ox review start needs a PR")
			return
		}
		a.book("ox review start", args[2:], e)
	case len(args) >= 2 && known && words[0] == "journal" && words[1] == "add":
		a.book("ox journal add", args[2:], e)
	case len(args) >= 2 && known && words[0] == "review" && (words[1] == "record" || words[1] == "ask"):
		a.book("ox review "+words[1], args[2:], e)
	case len(args) >= 2 && known && words[0] == "review" && words[1] == "post":
		a.send("ox", args, e, []string{"--file"})
	default:
		a.ask("only ox's reads and its bookkeeping")
	}
}

// yokeReads take any arguments: none of them writes.
var yokeReads = []string{"ready", "show", "list", "context", "log", "notes", "search", "tags", "tree"}

func (a *analysis) yoke(args []val, e *env) {
	if len(args) == 0 || !args[0].known {
		a.ask("yoke with a subcommand ox can't know")
		return
	}
	if words, known := knownWords(args); known && helpOnly(words) {
		return
	}
	sub := args[0].s
	switch {
	case slices.Contains(yokeReads, sub):
	case sub == "add" || sub == "done" || sub == "note":
		a.book("yoke "+sub, args[1:], e)
	default:
		a.ask("yoke %s changes a task", sub)
	}
}

func (a *analysis) book(verb string, args []val, e *env) {
	if verb == "ox journal add" || strings.HasPrefix(verb, "ox review") {
		if _, known := knownWords(args); !known {
			a.ask("%s gets a word ox can't know", verb)
			return
		}
	}
	if verb == "ox review record" {
		// ox reads the round from --file: each is checked as any read.
		for i, w := range args {
			if f, ok := strings.CutPrefix(w.s, "--file="); ok {
				a.readPaths([]val{{s: f, known: true}}, e, readOpts{})
			} else if w.s == "--file" && i+1 < len(args) {
				a.readPaths([]val{args[i+1]}, e, readOpts{})
			}
		}
	}
	dir := ""
	if len(e.cwds) == 1 {
		dir = e.cwds[0]
	}
	a.books = append(a.books, bookCall{Verb: verb, Args: args, Dir: dir})
}

// send notes a send: its key is where it runs, its words, and the hash of
// each file it sends (fileFlags), so a Go covers only the same send. A body
// from stdin can't be in the key, so it asks.
func (a *analysis) send(name string, args []val, e *env, fileFlags []string) {
	words, known := knownWords(args)
	if !known {
		a.ask("%s gets a word ox can't know", name)
		return
	}
	if len(e.cwds) != 1 {
		a.ask("ox can't tell which folder %s runs in", name)
		return
	}
	cwd := e.cwds[0]
	key := []string{cwd, name}
	for i := 0; i < len(words); i++ {
		w := words[i]
		flag, value, has := strings.Cut(w, "=")
		if name == "gh" && strings.HasPrefix(w, "-F") && w != "-F" && !has {
			flag, value, has = "-F", w[2:], true
		}
		if !slices.Contains(fileFlags, flag) && flag != "--body-file" && flag != "-F" {
			key = append(key, w)
			continue
		}
		if !has {
			if i+1 >= len(words) {
				a.ask("%s %s needs a file", name, flag)
				return
			}
			i++
			value = words[i]
		}
		if value == "-" || value == "/dev/stdin" || strings.HasPrefix(value, "/dev/fd/") {
			a.ask("%s %s %s sends what comes in on stdin, which ox can't hold a Go to", name, flag, value)
			return
		}
		path := value
		if !filepath.IsAbs(path) {
			path = filepath.Join(cwd, path)
		}
		a.readPaths([]val{{s: path, known: true}}, e, readOpts{})
		if a.stopped() {
			return
		}
		sum, why := sendHash(path)
		if why != "" {
			a.ask("%s %s %s %s", name, flag, value, why)
			return
		}
		key = append(key, flag, path+"#"+sum)
	}
	line := []string{name}
	for _, w := range words {
		if q, err := syntax.Quote(w, syntax.LangBash); err == nil && q != w {
			w = q
		}
		line = append(line, w)
	}
	a.sends = append(a.sends, sendCall{Words: append([]string{name}, words...), Key: strings.Join(key, "\x00"), Line: strings.Join(line, " ")})
}

// helpOnly says a cobra command only prints its help: plain words, then
// --help or -h last, so no flag can take it as its value. Neither ox nor
// yoke turns off cobra's flag parsing anywhere.
func helpOnly(words []string) bool {
	if len(words) == 0 {
		return false
	}
	if words[0] == "help" {
		words = slices.Concat(words[1:], []string{"--help"})
	}
	last := words[len(words)-1]
	if last != "--help" && last != "-h" {
		return false
	}
	for _, w := range words[:len(words)-1] {
		if !subWord.MatchString(w) {
			return false
		}
	}
	return true
}

func knownWords(args []val) ([]string, bool) {
	out := make([]string, 0, len(args))
	for _, w := range args {
		if !w.known || w.glob {
			return nil, false
		}
		out = append(out, w.s)
	}
	return out, true
}

// matchesRules says a command's words match one of Drover's Bash(…) allow
// rules, word by word: a rule's trailing * takes any further words.
func matchesRules(words []string, rules []string) bool {
	for _, r := range rules {
		body, ok := strings.CutPrefix(r, "Bash(")
		if !ok {
			continue
		}
		rw := strings.Fields(strings.TrimSuffix(body, ")"))
		wild := len(rw) > 0 && rw[len(rw)-1] == "*"
		if wild {
			rw = rw[:len(rw)-1]
		}
		if len(words) < len(rw) || (!wild && len(words) != len(rw)) {
			continue
		}
		if slices.Equal(words[:len(rw)], rw) {
			return true
		}
	}
	return false
}

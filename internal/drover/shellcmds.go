package drover

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// The commands ox knows, and what each one may do. A command not here asks.

// argSpec is how a command takes its arguments.
type argSpec struct {
	shortVal   string          // short flags that take a value
	longVal    []string        // long flags that take a value
	refuse     string          // short flags that write or run something
	refuseLong []string        // long flags that write or run something; GNU takes any unambiguous prefix
	pathFlag   map[string]bool // flags whose value is a file it reads ("f", "--from-file")
}

// cmdArgs is a command's arguments split into flags and the rest.
type cmdArgs struct {
	flags map[string][]val // "-n", "--lines": values ("" for a plain flag)
	pos   []val
}

func (p cmdArgs) has(names ...string) bool {
	for _, n := range names {
		if _, ok := p.flags[n]; ok {
			return true
		}
	}
	return false
}

// parse splits args by spec. An unknown word asks: it could be any flag.
func (a *analysis) parse(cmd string, args []val, s argSpec) (cmdArgs, bool) {
	out := cmdArgs{flags: map[string][]val{}}
	add := func(k string, v val) {
		out.flags[k] = append(out.flags[k], v)
		if s.pathFlag[k] {
			a.pathArgs = append(a.pathArgs, v)
		}
	}
	for i := 0; i < len(args); i++ {
		w := args[i]
		if !w.known {
			a.ask("%s gets a word ox can't know before it runs", cmd)
			return out, false
		}
		switch {
		case w.s == "--":
			out.pos = append(out.pos, args[i+1:]...)
			return out, true
		case strings.HasPrefix(w.s, "--") && len(w.s) > 2:
			name, value, hasValue := strings.Cut(w.s, "=")
			for _, bad := range s.refuseLong {
				if name == "--"+bad || (len(name) >= 5 && strings.HasPrefix("--"+bad, name)) {
					a.ask("%s %s writes or runs something", cmd, name)
					return out, false
				}
			}
			if slices.Contains(s.longVal, name[2:]) && !hasValue {
				if i+1 >= len(args) {
					a.ask("%s %s needs a value", cmd, name)
					return out, false
				}
				i++
				if !args[i].known {
					a.ask("%s %s gets a value ox can't know", cmd, name)
					return out, false
				}
				add(name, args[i])
				continue
			}
			add(name, val{s: value, known: true})
		case strings.HasPrefix(w.s, "-") && len(w.s) > 1 && !isDigits(w.s[1:]):
			cluster := w.s[1:]
			for j := 0; j < len(cluster); j++ {
				ch := cluster[j]
				if strings.IndexByte(s.refuse, ch) >= 0 {
					a.ask("%s -%c writes or runs something", cmd, ch)
					return out, false
				}
				if strings.IndexByte(s.shortVal, ch) >= 0 {
					if j+1 < len(cluster) {
						add("-"+string(ch), val{s: cluster[j+1:], known: true})
					} else {
						if i+1 >= len(args) {
							a.ask("%s -%c needs a value", cmd, ch)
							return out, false
						}
						i++
						if !args[i].known {
							a.ask("%s -%c gets a value ox can't know", cmd, ch)
							return out, false
						}
						add("-"+string(ch), args[i])
					}
					break
				}
				add("-"+string(ch), val{known: true})
			}
		default:
			out.pos = append(out.pos, w)
		}
	}
	return out, true
}

// The plain reads, by how they take their arguments.
var (
	catSpec  = argSpec{}
	headSpec = argSpec{shortVal: "nc", longVal: []string{"lines", "bytes"}}
	tailSpec = argSpec{shortVal: "ncb", longVal: []string{"lines", "bytes", "pid", "sleep-interval", "max-unchanged-stats"}}
	wcSpec   = argSpec{pathFlag: map[string]bool{"--files0-from": true}, longVal: []string{"files0-from"}}
	cutSpec  = argSpec{shortVal: "dfcb", longVal: []string{"delimiter", "fields", "characters", "bytes", "output-delimiter"}}
	sortSpec = argSpec{shortVal: "ktS", refuse: "oT", longVal: []string{"key", "field-separator", "buffer-size", "parallel", "batch-size", "random-source", "files0-from", "sort"},
		refuseLong: []string{"output", "temporary-directory", "compress-program"},
		pathFlag:   map[string]bool{"--random-source": true, "--files0-from": true}}
	uniqSpec  = argSpec{shortVal: "fsw", longVal: []string{"skip-fields", "skip-chars", "check-chars", "group", "all-repeated"}}
	grepSpec  = argSpec{shortVal: "efmABCdD", longVal: []string{"regexp", "file", "max-count", "after-context", "before-context", "context", "directories", "devices", "include", "exclude", "exclude-dir", "exclude-from", "label", "binary-files"}, pathFlag: map[string]bool{"-f": true, "--file": true, "--exclude-from": true}}
	shaSpec   = argSpec{shortVal: "a", refuse: "c", longVal: []string{"algorithm"}, refuseLong: []string{"check"}}
	statSpec  = argSpec{shortVal: "ftc", longVal: []string{"format", "printf"}}
	jqSpec    = argSpec{shortVal: "fL", longVal: []string{"indent", "from-file"}, pathFlag: map[string]bool{"-f": true, "--from-file": true}}
	lsSpec    = argSpec{shortVal: "DI", longVal: []string{"block-size", "color", "format", "hide", "ignore", "indicator-style", "quoting-style", "sort", "time", "time-style", "width", "tabsize"}}
	dateSpec  = argSpec{shortVal: "rvdzI", refuse: "sf", refuseLong: []string{"set", "file"}, longVal: []string{"date", "reference"}}
	readSpec  = argSpec{refuse: "aupkqAnstdeEiz"}
	cdSpec    = argSpec{}
	trSpec    = argSpec{}
	printSpec = argSpec{refuse: "v"}
)

// jqUnsafe are jq words that read past its input: the environment, or a
// module or data file off its search path.
var jqUnsafe = regexp.MustCompile(`\$ENV\b|\$__prog|\b(env|import|include|input_filename|modulemeta|get_search_list|get_jq_origin|get_prog_origin|getpath)\b`)

// run checks one command by name.
func (a *analysis) run(name string, args []val, e *env) (ok, bad *env) {
	a.pathArgs = nil
	switch name {
	case "true", "false", ":", "pwd", "echo", "basename", "dirname", "realpath", "test", "[":
		return e, e
	case "printf":
		if len(args) > 0 && (!args[0].known || args[0].s == "-v") {
			a.ask("printf -v sets a variable")
		}
		return e, e
	case "tr":
		for _, w := range args {
			if w.known && w.glob {
				a.ask("tr gets an unquoted glob")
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
			a.readPaths(append(p.pos, a.pathArgs...), e, readOpts{})
		}
	case "cut":
		if p, ok := a.parse(name, args, cutSpec); ok {
			a.readPaths(p.pos, e, readOpts{})
		}
	case "sort":
		if p, ok := a.parse(name, args, sortSpec); ok {
			a.readPaths(append(p.pos, a.pathArgs...), e, readOpts{})
		}
	case "uniq":
		if p, ok := a.parse(name, args, uniqSpec); ok {
			if len(p.pos) > 1 {
				a.ask("uniq's second file is where it writes")
				break
			}
			a.readPaths(p.pos, e, readOpts{})
		}
	case "shasum", "sha256sum", "md5", "md5sum":
		if p, ok := a.parse(name, args, shaSpec); ok {
			a.readPaths(p.pos, e, readOpts{})
		}
	case "stat":
		if p, ok := a.parse(name, args, statSpec); ok {
			a.readPaths(p.pos, e, readOpts{})
		}
	case "ls":
		if p, ok := a.parse(name, args, lsSpec); ok {
			a.readPaths(orHere(p.pos), e, readOpts{recursive: p.has("-R", "--recursive")})
		}
	case "date":
		if p, ok := a.parse(name, args, dateSpec); ok {
			for _, w := range p.pos {
				if !strings.HasPrefix(w.s, "+") && !p.has("-j") {
					a.ask("date with a date sets the clock")
				}
			}
		}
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
		a.ask("%s isn't on the list of reads", name)
	}
	return e, e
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

// cd moves the shell: the read paths after it resolve there.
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
		if !w.known || w.glob || w.s == "-" {
			ne.cwds = nil
			break
		}
		var dirs []string
		if filepath.IsAbs(w.s) {
			dirs = []string{filepath.Clean(w.s)}
		} else if e.cwds != nil {
			for _, c := range e.cwds {
				dirs = append(dirs, filepath.Join(c, w.s))
			}
		}
		ne.cwds = dirs
	default:
		a.ask("cd with two words replaces part of the path in zsh")
		return e, e
	}
	return ne, e
}

func (a *analysis) grep(name string, args []val, e *env) {
	p, ok := a.parse(name, args, grepSpec)
	if !ok {
		return
	}
	o := readOpts{recursive: p.has("-r", "-R", "--recursive", "--dereference-recursive")}
	for _, d := range append(p.flags["-d"], p.flags["--directories"]...) {
		if d.s == "recurse" {
			o.recursive = true
		}
	}
	for _, v := range p.flags["--include"] {
		o.include = append(o.include, v.s)
	}
	for _, v := range p.flags["--exclude-dir"] {
		o.excludeDir = append(o.excludeDir, v.s)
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
	if len(files) == 0 && o.recursive {
		files = []val{{s: ".", known: true}}
	}
	a.readPaths(files, e, o)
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
			case "--args", "--jsonargs":
				a.ask("jq %s", w.s)
				return
			case "-L":
				a.ask("jq -L loads modules")
				return
			}
			if strings.HasPrefix(w.s, "-L") {
				a.ask("jq -L loads modules")
				return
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

// gitReads are the git subcommands that only read.
var gitReads = []string{"show", "log", "diff", "status", "rev-parse", "ls-files", "blame", "cat-file", "grep", "merge-base", "branch"}

// gitRefuseLong are git options that write a file or run a program. git
// takes any unambiguous prefix of a long option.
var gitRefuseLong = []string{"output", "ext-diff", "no-index", "open-files-in-pager", "untracked", "exec", "upload-pack", "receive-pack"}

var gitBranchWrites = "dDmMcCfu"
var gitBranchWritesLong = []string{"delete", "move", "copy", "force", "set-upstream-to", "unset-upstream", "edit-description", "track", "no-track", "create-reflog", "recurse-submodules"}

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
	if i >= len(args) || !slices.Contains(gitReads, args[i].s) {
		a.ask("only git's reads: %s", strings.Join(gitReads, ", "))
		return
	}
	sub := args[i].s
	for _, c := range cwds {
		if !a.inRoots(followLinks(c)) {
			a.ask("git reads a repo outside the folders reads run in")
			return
		}
	}
	if cwds == nil {
		a.ask("ox can't tell which repo git reads")
		return
	}
	afterDash := false
	branchList := false
	for _, w := range args[i+1:] {
		if !w.known {
			a.ask("git %s gets a word ox can't know", sub)
			return
		}
		s := w.s
		switch {
		case afterDash:
		case s == "--":
			afterDash = true
			continue
		case strings.HasPrefix(s, "--"):
			name, _, _ := strings.Cut(s, "=")
			for _, bad := range gitRefuseLong {
				if name == "--"+bad || (len(name) >= 5 && strings.HasPrefix("--"+bad, name)) {
					a.ask("git %s writes a file or runs a program", name)
					return
				}
			}
			if sub == "branch" {
				if name == "--list" {
					branchList = true
				}
				for _, bad := range gitBranchWritesLong {
					if name == "--"+bad || (len(name) >= 5 && strings.HasPrefix("--"+bad, name)) {
						a.ask("git branch %s changes branches", name)
						return
					}
				}
			}
			if name == "--contents" || name == "--ignore-revs-file" {
				// read below as a path
			}
			continue
		case strings.HasPrefix(s, "-") && len(s) > 1:
			if sub == "grep" && strings.ContainsAny(s[1:], "Of") {
				a.ask("git grep -O runs a pager, -f reads a file")
				return
			}
			if sub == "branch" {
				if strings.ContainsAny(s[1:], gitBranchWrites) {
					a.ask("git branch %s changes branches", s)
					return
				}
				if strings.Contains(s[1:], "l") {
					branchList = true
				}
			}
			if s == "-o" || strings.HasPrefix(s, "-O") {
				a.ask("git %s writes or reads a file ox doesn't check", s)
				return
			}
			continue
		}
		// a revision, a rev:path, or a path: none may name a secret
		path := s
		if _, after, found := strings.Cut(s, ":"); found && !afterDash {
			path = after
		}
		if path == "" {
			continue
		}
		if secretName(filepath.Base(path)) {
			a.refuse("git %s reads %s, which is on the secret deny list", sub, path)
			return
		}
		for _, c := range cwds {
			if a.p.isSecret(filepath.Join(c, path)) {
				a.refuse("git %s reads %s, which is on the secret deny list", sub, path)
				return
			}
		}
	}
	if sub == "branch" && !branchList {
		a.ask("git branch reads only with --list")
	}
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
	if !a.ghOnGitHub(words) {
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
		a.ask("only gh's reads: pr view|list|checks|diff, issue view|list, run view|list, api GET")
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
	if known && matchesRules(append([]string{"ox"}, words...), readOnly) {
		return
	}
	switch {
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
// each file it sends (fileFlags), so a Go covers only the same send.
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
		isFile := slices.Contains(fileFlags, flag) || flag == "--body-file" || flag == "-F"
		if isFile {
			if !has {
				if i+1 >= len(words) {
					a.ask("%s %s needs a file", name, flag)
					return
				}
				i++
				value = words[i]
			}
			path := value
			if !filepath.IsAbs(path) {
				path = filepath.Join(cwd, path)
			}
			a.readPaths([]val{{s: path, known: true}}, e, readOpts{})
			key = append(key, flag, path+"#"+fileHash(path))
			continue
		}
		key = append(key, w)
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

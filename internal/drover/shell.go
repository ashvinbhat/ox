package drover

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"syscall"

	"mvdan.cc/sh/v3/syntax"
)

// What a Bash command is, proven from its parse tree, never from its text.
// Claude matches permission rules on a command's text, so a compound read
// (cd …; gh pr view … | jq …) reaches the permit tool. ox parses the command
// with a real shell parser, once as bash and once as zsh (his shell), walks
// every command it would run, and allows it with no card only when every one
// is a known read with safe flags. Anything it can't prove still asks: a
// parse error, an unknown command, an interpreter, a redirect to a file.
//
// What runs is what ox checked: an allowed command runs rewritten, each
// tool as "command cat" or "builtin cd", so an alias or a function in his
// shell (cat is bat, grep is Claude's own) can't run in its place, and git
// as "git -c safe.bareRepository=explicit", so a bare repo a PR commits
// into a folder can't bring its own config.

// cmdKind is what a command is, from the least to the most a card is needed.
type cmdKind int

const (
	kindRead   cmdKind = iota // reads only
	kindBook                  // ox/yoke bookkeeping, with reads around it
	kindSend                  // one send he may have said Go to, with reads around it
	kindAsk                   // ox can't prove it: a card asks, as before
	kindRefuse                // reads a secret: refused, not asked
)

// shellVerdict is what ox found in a command.
type shellVerdict struct {
	Kind  cmdKind
	Why   string     // for an ask or a refusal: what ox couldn't prove, or the secret
	Books []bookCall // the bookkeeping commands, in order
	Send  *sendCall  // the one send
	Run   string     // the command to run when ox allows it: rewritten past aliases
	// Learn are the parts an ask's Always allow would remember: set only
	// when they're all it asks about and nothing in it is a stop.
	Learn []string
	// Local are the changes it makes in ox's own checkouts, as ✓ lines.
	Local []string
}

// shellPolicy is what a command is checked against.
type shellPolicy struct {
	Home   string   // $HOME: ~ and $HOME expand to it
	OxHome string   // ox's home
	Dir    string   // the folder the command starts in
	Roots  []string // the folders reads may touch; a path elsewhere asks
	// Walk bounds a recursive read's look for secrets: past it, it asks.
	WalkMax int
	// Learned are the parts he always allows ("gh run watch").
	Learned []string
}

// bookCall is one bookkeeping command: its words after the verb.
type bookCall struct {
	Verb string // "yoke add", "yoke done", "yoke note", "ox journal add", "ox review record", "ox review ask"
	Args []val
	Dir  string // where it ran, when known
}

// sendCall is one send: its words, and the key a Go is matched on.
type sendCall struct {
	Words []string
	Key   string // the command, where it runs, its words, and the hash of every file it sends
	Line  string // the command as he'd read it
}

// val is a shell word's value, when ox can know it before the shell runs.
type val struct {
	s     string
	known bool
	glob  bool // unquoted glob characters: the shell expands it to file names
}

// classifyBash checks a command under bash's grammar and zsh's: a read only
// when both parse it and both trees hold only reads.
func classifyBash(cmd string, p shellPolicy) shellVerdict {
	if p.WalkMax == 0 {
		p.WalkMax = 20000
	}
	if strings.TrimSpace(cmd) == "" {
		return shellVerdict{Kind: kindAsk, Why: "it's empty"}
	}
	if len(cmd) > maxCommand {
		return shellVerdict{Kind: kindAsk, Why: "it's too long for ox to check"}
	}
	var out shellVerdict
	var edits map[uint][]string
	for i, lang := range []syntax.LangVariant{syntax.LangBash, syntax.LangZsh} {
		f, err := syntax.NewParser(syntax.Variant(lang)).Parse(strings.NewReader(cmd), "")
		if err != nil {
			return shellVerdict{Kind: kindAsk, Why: "ox can't parse it as " + lang.String()}
		}
		a := &analysis{p: p, record: i == 0, edits: map[uint][]string{}, seen: map[string]bool{}}
		e := newEnv(p)
		a.stmts(f.Stmts, e)
		v := a.verdict()
		if i == 0 {
			edits = a.edits
		}
		switch {
		case i == 0, v.Kind > out.Kind:
			out = v
		case v.Kind == kindAsk && len(v.Learn) == 0:
			out = v // a plain ask wins over one Always allow could answer
		}
		if out.Kind >= kindAsk && len(out.Learn) == 0 {
			return out
		}
	}
	if out.Kind >= kindAsk {
		if prodWord.MatchString(cmd) {
			out.Learn = nil
		}
		return out
	}
	out.Run = applyEdits(cmd, edits)
	return out
}

// The bounds on what ox checks: past them it asks.
const (
	maxCommand = 16 << 10 // bytes in a command
	maxSteps   = 2000     // statements ox follows, loops' passes counted
	maxVars    = 256      // variables a command sets
	maxPasses  = 16       // passes through a loop before its state settles
)

// builtinNames run as "builtin x", commandNames as "command x": the shell's
// own, or the program on PATH, never an alias or a function.
var (
	builtinNames = []string{"cd", "echo", "test", "[", "read", "pwd", "true", "false", ":"}
	commandNames = []string{"cat", "head", "tail", "wc", "cut", "sort", "uniq", "tr", "grep", "egrep", "fgrep", "jq", "shasum",
		"stat", "ls", "date", "basename", "dirname", "realpath", "printf", "sed", "git", "gh", "ox", "yoke"}
)

// insert notes text to put in the command at a byte offset.
func (a *analysis) insert(at uint, text string) {
	if a.record && !slices.Contains(a.edits[at], text) {
		a.edits[at] = append(a.edits[at], text)
	}
}

// applyEdits puts each insertion into the command, last first.
func applyEdits(cmd string, edits map[uint][]string) string {
	at := make([]uint, 0, len(edits))
	for k := range edits {
		at = append(at, k)
	}
	sort.Slice(at, func(i, j int) bool { return at[i] > at[j] })
	for _, k := range at {
		if int(k) > len(cmd) {
			continue
		}
		cmd = cmd[:k] + strings.Join(edits[k], "") + cmd[k:]
	}
	return cmd
}

// analysis walks one parse tree.
type analysis struct {
	p     shellPolicy
	kind  cmdKind
	why   string
	books []bookCall
	sends []sendCall
	depth int
	// pathArgs are the file values of the flags the last parse read.
	pathArgs []val
	// cur is the command being checked, for where to rewrite it.
	cur *syntax.CallExpr
	// record says this walk's rewrites are kept: the bash tree's offsets.
	record bool
	edits  map[uint][]string
	steps  int
	// seen are the paths already checked; walked counts the files looked at.
	seen   map[string]bool
	walked int
	// units are the parts ox doesn't know that he may always allow, with
	// the first one's reason; stop is a send, merge, delete or prod in it.
	units   []string
	softWhy string
	stop    bool
	// local are the changes it makes in ox's own checkouts.
	local []string
}

func (a *analysis) verdict() shellVerdict {
	k := a.kind
	switch {
	case k >= kindAsk:
	case len(a.sends) > 1, len(a.sends) == 1 && len(a.books) > 0:
		k, a.why = kindAsk, "it sends more than one thing"
	case len(a.units) > 0:
		v := shellVerdict{Kind: kindAsk, Why: a.softWhy}
		if !a.stop && len(a.sends) == 0 {
			v.Learn = a.units
		}
		return v
	case len(a.sends) == 1:
		k = kindSend
	case len(a.books) > 0:
		k = kindBook
	}
	v := shellVerdict{Kind: k, Why: a.why, Local: a.local}
	if k == kindBook {
		v.Books = a.books
	}
	if k == kindSend {
		v.Send = &a.sends[0]
	}
	return v
}

// ask notes what ox can't prove. The first reason is kept.
func (a *analysis) ask(format string, args ...any) {
	if a.kind < kindAsk {
		a.kind, a.why = kindAsk, fmt.Sprintf(format, args...)
	}
}

// refuse notes a secret read. It wins over an ask.
func (a *analysis) refuse(format string, args ...any) {
	if a.kind < kindRefuse {
		a.kind, a.why = kindRefuse, fmt.Sprintf(format, args...)
	}
}

func (a *analysis) stopped() bool { return a.kind >= kindAsk }

// env is the shell's state as ox follows it: the folders it may be in, and
// the variables the command set.
type env struct {
	cwds []string // nil: ox doesn't know
	vars map[string]val
	// unlikely is the state after a cd into a folder that exists and can
	// be entered failed: its folders still count, its variables don't, so
	// cd x && v=…; … $v keeps v.
	unlikely bool
}

func newEnv(p shellPolicy) *env {
	e := &env{vars: map[string]val{}}
	if p.Dir != "" {
		e.cwds = []string{filepath.Clean(p.Dir)}
	}
	return e
}

func (e *env) clone() *env {
	c := &env{cwds: slices.Clone(e.cwds), vars: make(map[string]val, len(e.vars)), unlikely: e.unlikely}
	for k, v := range e.vars {
		c.vars[k] = v
	}
	return c
}

// union is the state after one of several paths ran.
func union(es ...*env) *env {
	out := &env{vars: map[string]val{}}
	seen := map[string]bool{}
	unknown := false
	for _, e := range es {
		if e.cwds == nil {
			unknown = true
		}
		for _, c := range e.cwds {
			if !seen[c] {
				seen[c] = true
				out.cwds = append(out.cwds, c)
			}
		}
	}
	if unknown || len(out.cwds) > 8 {
		out.cwds = nil
	}
	var likely []*env
	for _, e := range es {
		if !e.unlikely {
			likely = append(likely, e)
		}
	}
	if len(likely) == 0 {
		out.unlikely = true
		likely = es
	}
	es = likely
	names := map[string]bool{}
	for _, e := range es {
		for k := range e.vars {
			names[k] = true
		}
	}
	for k := range names {
		v, ok := es[0].vars[k]
		same := ok
		for _, e := range es[1:] {
			w, ok := e.vars[k]
			if !ok || w != v {
				same = false
			}
		}
		if same {
			out.vars[k] = v
		} else {
			out.vars[k] = val{}
		}
	}
	return out
}

func (a *analysis) stmts(ss []*syntax.Stmt, e *env) (ok, bad *env) {
	ok, bad = e, e
	for i, s := range ss {
		if a.stopped() {
			return e, e
		}
		cur := e
		if i > 0 && ok != bad {
			cur = union(ok, bad)
		} else if i > 0 {
			cur = ok
		}
		ok, bad = a.stmt(s, cur)
	}
	return ok, bad
}

// stmt follows one statement: the state if it succeeds and if it fails.
func (a *analysis) stmt(s *syntax.Stmt, e *env) (ok, bad *env) {
	if a.stopped() {
		return e, e
	}
	a.steps++
	if a.steps > maxSteps {
		a.ask("it's too long for ox to check")
		return e, e
	}
	if s.Background || s.Coprocess || s.Disown {
		a.ask("it runs something in the background")
		return e, e
	}
	for _, r := range s.Redirs {
		a.redirect(r, e)
	}
	if s.Cmd == nil {
		a.ask("a redirect with no command")
		return e, e
	}
	ok, bad = a.command(s.Cmd, e)
	if s.Negated {
		ok, bad = bad, ok
	}
	return ok, bad
}

func (a *analysis) command(c syntax.Command, e *env) (ok, bad *env) {
	switch c := c.(type) {
	case *syntax.CallExpr:
		return a.call(c, e)
	case *syntax.BinaryCmd:
		switch c.Op {
		case syntax.AndStmt:
			lo, lb := a.stmt(c.X, e)
			ro, rb := a.stmt(c.Y, lo)
			return ro, union(lb, rb)
		case syntax.OrStmt:
			lo, lb := a.stmt(c.X, e)
			ro, rb := a.stmt(c.Y, lb)
			return union(lo, ro), rb
		default: // a pipeline: each side in its own subshell, zsh's last in this one
			a.stmt(c.X, e.clone())
			ro, rb := a.stmt(c.Y, e.clone())
			u := union(e, ro, rb)
			return u, u
		}
	case *syntax.Block:
		return a.stmts(c.Stmts, e)
	case *syntax.Subshell:
		a.stmts(c.Stmts, e.clone())
		return e, e
	case *syntax.IfClause:
		ends := []*env{}
		cur := e
		for clause := c; clause != nil; clause = clause.Else {
			if len(clause.Cond) == 0 { // else
				to, tb := a.stmts(clause.Then, cur)
				ends = append(ends, to, tb)
				cur = nil
				break
			}
			co, cb := a.stmts(clause.Cond, cur)
			to, tb := a.stmts(clause.Then, co)
			ends = append(ends, to, tb)
			cur = cb
		}
		if cur != nil {
			ends = append(ends, cur)
		}
		u := union(ends...)
		return u, u
	case *syntax.WhileClause:
		var exits []*env
		u := a.loop(e, func(s *env) *env {
			co, cb := a.stmts(c.Cond, s)
			exits = append(exits, cb)
			if c.Until {
				co, cb = cb, co
				exits[len(exits)-1] = cb
			}
			bo, bb := a.stmts(c.Do, co)
			return union(bo, bb)
		})
		u = union(append([]*env{u}, exits...)...)
		return u, u
	case *syntax.ForClause:
		if c.Select {
			a.ask("select waits for input")
			return e, e
		}
		it, isIter := c.Loop.(*syntax.WordIter)
		if !isIter || it.Name == nil || len(it.Names) > 0 {
			a.ask("only a plain for … in loop")
			return e, e
		}
		if !a.varName(it.Name.Value) {
			return e, e
		}
		var items []val
		for _, w := range it.Items {
			v := a.word(w, e, false)
			items = append(items, v)
		}
		if len(it.Items) == 0 && it.InPos.IsValid() == false && it.Lparen.IsValid() == false {
			items = []val{{}} // the positional parameters
		}
		known := len(items) <= 32
		for _, v := range items {
			if !v.known || v.glob {
				known = false
			}
		}
		name := it.Name.Value
		if !known {
			// ox can't list the items: each pass sets the name to something
			// unknown, until the state settles.
			u := a.loop(e, func(s *env) *env {
				be := s.clone()
				be.vars[name] = val{}
				bo, bb := a.stmts(c.Do, be)
				return union(bo, bb)
			})
			return u, u
		}
		cur := e
		for _, v := range items {
			be := cur.clone()
			be.vars[name] = val{s: v.s, known: true}
			bo, bb := a.stmts(c.Do, be)
			cur = union(bo, bb)
		}
		return cur, cur
	case *syntax.CaseClause:
		a.word(c.Word, e, false)
		ends := []*env{e}
		for _, it := range c.Items {
			for _, p := range it.Patterns {
				a.word(p, e, true)
			}
			o, b := a.stmts(it.Stmts, e)
			ends = append(ends, o, b)
		}
		u := union(ends...)
		return u, u
	case *syntax.TestClause:
		a.test(c.X, e)
		return e, e
	case *syntax.DeclClause:
		a.ask("%s sets variables other commands see", c.Variant.Value)
	case *syntax.FuncDecl:
		a.ask("it defines a function")
	case *syntax.ArithmCmd, *syntax.LetClause:
		a.ask("arithmetic can run commands")
	case *syntax.TimeClause:
		a.ask("time isn't on the list")
	case *syntax.CoprocClause:
		a.ask("a coprocess")
	default:
		a.ask("ox doesn't follow %T", c)
	}
	return e, e
}

// loop follows a loop body pass by pass, each from every state the loop
// may be in at its top, until no pass adds a state. The state is the end
// of every pass: a loop may stop after any of them.
func (a *analysis) loop(e *env, pass func(*env) *env) *env {
	cur := e
	for i := 0; i < maxPasses; i++ {
		if a.stopped() {
			return cur
		}
		next := union(cur, pass(cur))
		if sameEnv(next, cur) {
			return next
		}
		cur = next
	}
	a.ask("a loop whose state ox can't settle")
	return cur
}

// sameEnv says two states hold the same folders and variables.
func sameEnv(x, y *env) bool {
	if (x.cwds == nil) != (y.cwds == nil) || len(x.cwds) != len(y.cwds) || len(x.vars) != len(y.vars) || x.unlikely != y.unlikely {
		return false
	}
	for _, c := range x.cwds {
		if !slices.Contains(y.cwds, c) {
			return false
		}
	}
	for k, v := range x.vars {
		if w, ok := y.vars[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// test checks a [[ … ]]: arithmetic and -v can run commands in bash.
func (a *analysis) test(x syntax.TestExpr, e *env) {
	switch x := x.(type) {
	case *syntax.Word:
		a.word(x, e, true)
	case *syntax.UnaryTest:
		if strings.HasPrefix(x.Op.String(), "-v") || x.Op.String() == "-R" {
			a.ask("[[ %s ]] can run commands", x.Op)
			return
		}
		a.test(x.X, e)
	case *syntax.BinaryTest:
		switch x.Op.String() {
		case "-eq", "-ne", "-lt", "-le", "-gt", "-ge":
			a.ask("[[ %s ]] evaluates arithmetic, which can run commands", x.Op)
			return
		}
		a.test(x.X, e)
		a.test(x.Y, e)
	case *syntax.ParenTest:
		a.test(x.X, e)
	default:
		a.ask("ox doesn't follow %T", x)
	}
}

// redirect allows what only moves output: 2>&1, >/dev/null, and reads from
// a file ox checks. Anything that writes a file asks.
func (a *analysis) redirect(r *syntax.Redirect, e *env) {
	if r.N != nil && !isDigits(r.N.Value) {
		a.ask("a {var} redirect")
		return
	}
	switch r.Op {
	case syntax.DplOut, syntax.DplIn:
		v := a.word(r.Word, e, true)
		if !v.known || (v.s != "-" && !isDigits(v.s)) {
			a.ask("%s%s writes a file", r.Op, v.s)
		}
	case syntax.RdrOut, syntax.AppOut, syntax.RdrAll, syntax.AppAll, syntax.RdrClob, syntax.AppClob, syntax.RdrAllClob, syntax.AppAllClob:
		v := a.word(r.Word, e, true)
		if !v.known || v.glob || !quietSink(v.s) {
			a.ask("%s %s writes a file", r.Op, shown(v))
		}
	case syntax.RdrIn:
		v := a.word(r.Word, e, false)
		if v.known && quietSink(v.s) {
			return
		}
		a.readPaths([]val{v}, e, readOpts{})
	case syntax.WordHdoc:
		a.word(r.Word, e, true)
	case syntax.Hdoc, syntax.DashHdoc:
		a.word(r.Word, e, true)
		if r.Hdoc != nil {
			a.word(r.Hdoc, e, true)
		}
	default:
		a.ask("%s opens a file to write", r.Op)
	}
}

// quietSink is where output may go: nowhere, or back to the call.
func quietSink(s string) bool {
	switch s {
	case "/dev/null", "/dev/stdout", "/dev/stderr", "/dev/stdin":
		return true
	}
	return false
}

func shown(v val) string {
	if v.known {
		return v.s
	}
	return "…"
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// unsafeNames are variables that change what the allowed commands do, or
// how the shell runs them: assigning one (it may already be exported)
// asks.
var unsafeNames = regexp.MustCompile(`^(PATH|IFS|PAGER|MANPAGER|EDITOR|VISUAL|BROWSER|SHELL|ENV|CDPATH|FPATH|HOME|PWD|OLDPWD|PS[0-9]|PROMPT_COMMAND|TMPDIR|LANG|TERM|TZ|GLOBIGNORE|SHELLOPTS|BASHOPTS|POSIXLY_CORRECT|HISTFILE|MAIL|MAILPATH|FCEDIT|INPUTRC|HOSTALIASES|COLUMNS|LINES|USER|LOGNAME|ZDOTDIR|NULLCMD|READNULLCMD|TMPPREFIX|module_path|path|fpath|cdpath|manpath|(GIT|GH|GITHUB|LESS|LD|DYLD|BASH|XDG|OX|YOKE|JQ|SSH|NODE|NPM|PYTHON|PERL|RUBY|GO|LC|GREP|ZSH|CLAUDE|ANTHROPIC)[A-Za-z0-9_]*)$`)

var zshMod = regexp.MustCompile(`^:[A-Za-z&]`)

var plainName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// varName says a variable may be set: a plain name no allowed command
// reads.
func (a *analysis) varName(n string) bool {
	if !plainName.MatchString(n) || unsafeNames.MatchString(n) {
		a.ask("it sets %s, which other commands read", n)
		return false
	}
	return true
}

// call follows one simple command.
func (a *analysis) call(c *syntax.CallExpr, e *env) (ok, bad *env) {
	if len(c.Assigns) > 0 && len(c.Args) > 0 {
		a.ask("it sets a variable for one command")
		return e, e
	}
	if len(c.Args) == 0 {
		ne := e.clone()
		for _, as := range c.Assigns {
			if as.Append || as.Array != nil || as.Index != nil || as.Naked || as.Name == nil {
				a.ask("only plain name=value assignments")
				return e, e
			}
			if !a.varName(as.Name.Value) {
				return e, e
			}
			v := val{known: true}
			if as.Value != nil {
				v = a.assignWord(as.Value, ne)
			}
			ne.vars[as.Name.Value] = val{s: v.s, known: v.known}
			if len(ne.vars) > maxVars {
				a.ask("it sets too many variables for ox to follow")
				return e, e
			}
		}
		return ne, ne
	}
	words := make([]val, len(c.Args))
	for i, w := range c.Args {
		words[i] = a.word(w, e, false)
	}
	if a.stopped() {
		return e, e
	}
	name := words[0]
	if !name.known || name.glob {
		a.ask("ox can't tell which command runs")
		return e, e
	}
	switch {
	case slices.Contains(builtinNames, name.s):
		a.insert(c.Args[0].Pos().Offset(), "builtin ")
	case slices.Contains(commandNames, name.s):
		a.insert(c.Args[0].Pos().Offset(), "command ")
	}
	if name.s == "git" {
		a.insert(c.Args[0].End().Offset(), " -c safe.bareRepository=explicit")
	}
	a.cur = c
	return a.run(name.s, words[1:], e)
}

// assignWord is an assignment's value: not split or globbed, but a
// leading ~ expands.
func (a *analysis) assignWord(w *syntax.Word, e *env) val {
	if len(w.Parts) > 0 {
		if l, ok := w.Parts[0].(*syntax.Lit); ok && strings.HasPrefix(l.Value, "~") {
			rest := l.Value[1:]
			if rest != "" && !strings.HasPrefix(rest, "/") {
				a.ask("only ~ and ~/ expand to home")
				return val{}
			}
			v := a.word(&syntax.Word{Parts: append([]syntax.WordPart{&syntax.Lit{Value: rest}}, w.Parts[1:]...)}, e, true)
			if v.known {
				v.s = a.p.Home + v.s
			}
			return v
		}
	}
	return a.word(w, e, true)
}

// word works out a word's value, checking every expansion in it. quoted is
// true where the shell won't split or glob it (assignments, redirects to
// a descriptor, inside [[ ]]).
func (a *analysis) word(w *syntax.Word, e *env, quoted bool) val {
	out := val{known: true}
	if w == nil {
		return out
	}
	if a.zshModifier(w.Parts) {
		return val{}
	}
	for i, part := range w.Parts {
		v := a.part(part, e, i == 0, quoted)
		out.s += v.s
		out.known = out.known && v.known
		out.glob = out.glob || v.glob
	}
	if !out.known {
		out.s = ""
	}
	return out
}

func (a *analysis) part(p syntax.WordPart, e *env, first, quoted bool) val {
	switch p := p.(type) {
	case *syntax.Lit:
		return a.lit(p.Value, e, first, quoted)
	case *syntax.SglQuoted:
		if p.Dollar {
			return val{}
		}
		return val{s: p.Value, known: true}
	case *syntax.DblQuoted:
		out := val{known: true}
		if a.zshModifier(p.Parts) {
			return val{}
		}
		for _, q := range p.Parts {
			var v val
			if l, isLit := q.(*syntax.Lit); isLit {
				v = val{s: unescapeDouble(l.Value), known: true}
			} else {
				v = a.part(q, e, false, true)
			}
			out.s += v.s
			out.known = out.known && v.known
		}
		if !out.known {
			out.s = ""
		}
		return out
	case *syntax.ParamExp:
		return a.param(p, e, quoted)
	case *syntax.CmdSubst:
		a.depth++
		if a.depth > 8 {
			a.ask("command substitutions nest too deep")
		} else {
			a.stmts(p.Stmts, e.clone())
		}
		a.depth--
		return val{}
	case *syntax.ArithmExp:
		a.ask("arithmetic can run commands")
	case *syntax.ProcSubst:
		a.ask("process substitution")
	case *syntax.ExtGlob:
		a.ask("an extended glob")
	case *syntax.BraceExp:
		a.ask("brace expansion")
	default:
		a.ask("ox doesn't follow %T", p)
	}
	return val{}
}

// zshModifier says a $name runs straight into :letter or [..]: zsh reads
// $v:h, $v:s/a/b/ and $v[1] as a modifier and a subscript, which the parser
// leaves as text. A colon before anything else stays a colon.
func (a *analysis) zshModifier(parts []syntax.WordPart) bool {
	for i := 0; i+1 < len(parts); i++ {
		pe, isParam := parts[i].(*syntax.ParamExp)
		l, isLit := parts[i+1].(*syntax.Lit)
		if isParam && pe.Short && isLit && (zshMod.MatchString(l.Value) || strings.HasPrefix(l.Value, "[")) {
			a.ask("$%s%s is a zsh modifier or subscript", pe.Param.Value, l.Value)
			return true
		}
	}
	return false
}

// lit is an unquoted literal: backslash escapes, ~ at the start, glob
// characters. Parentheses and braces ask: in zsh a glob qualifier like
// *(e:cmd:) runs code, and {a,b} makes words ox doesn't follow.
func (a *analysis) lit(s string, e *env, first, quoted bool) val {
	if quoted {
		return val{s: unescapeUnquoted(s), known: true}
	}
	out := val{known: true}
	if s == "[" || s == "]" || s == "]]" {
		return val{s: s, known: true}
	}
	if first && strings.HasPrefix(s, "=") {
		a.ask("=word expands to a command's path in zsh")
		return val{}
	}
	if first && strings.HasPrefix(s, "~") {
		rest := s[1:]
		if rest != "" && !strings.HasPrefix(rest, "/") {
			a.ask("only ~ and ~/ expand to home")
			return val{}
		}
		out.s = a.p.Home
		s = rest
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case ch == '\\' && i+1 < len(s):
			i++
			b.WriteByte(s[i])
		case ch == '(' || ch == ')' || ch == '{' || ch == '}':
			a.ask("unquoted %c: globs and braces ox doesn't follow", ch)
			return val{}
		case ch == '*' || ch == '?' || ch == '[' || ch == ']' || ch == '^' || ch == '#' || ch == '~':
			out.glob = true
			b.WriteByte(ch)
		default:
			b.WriteByte(ch)
		}
	}
	out.s += b.String()
	return out
}

func unescapeUnquoted(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func unescapeDouble(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && strings.IndexByte("$`\"\\\n", s[i+1]) >= 0 {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// specialParams are the shell's own: harmless to read, values unknown.
var specialParams = map[string]bool{"?": true, "#": true, "$": true, "!": true, "-": true, "@": true, "*": true, "_": true, "0": true}

// param is $x or ${x…}: a variable the command set, one of the shell's
// own, or $HOME. Any other variable could hold a secret from the
// environment, and the forms that index, indirect, or evaluate ask.
func (a *analysis) param(p *syntax.ParamExp, e *env, quoted bool) val {
	if p.Flags != nil || p.Excl || p.Width || p.IsSet || p.NestedParam != nil || p.Index != nil ||
		len(p.Subscripts) > 0 || len(p.Modifiers) > 0 || p.Slice != nil || p.Names != 0 ||
		p.Split == syntax.OptOn || p.GlobSubst == syntax.OptOn || p.RcExpand == syntax.OptOn || p.Param == nil {
		a.ask("${…} forms that index, indirect or evaluate")
		return val{}
	}
	name := p.Param.Value
	var v val
	switch {
	case specialParams[name] || isDigits(name):
	case hasVar(e, name):
		v = e.vars[name]
	case name == "HOME":
		v = val{s: a.p.Home, known: a.p.Home != ""}
	case name == "PWD" && len(e.cwds) == 1:
		v = val{s: e.cwds[0], known: true}
	case name == "TMPDIR":
		v = val{s: filepath.Clean(os.TempDir()), known: true}
	case name == "USER" || name == "LOGNAME":
	default:
		a.ask("it reads $%s from the environment", name)
		return val{}
	}
	if p.Length {
		return val{}
	}
	if p.Repl != nil {
		a.word(p.Repl.Orig, e, true)
		a.word(p.Repl.With, e, true)
		return val{}
	}
	if p.Exp != nil {
		pat := a.word(p.Exp.Word, e, true)
		switch p.Exp.Op {
		case syntax.AssignUnset, syntax.AssignUnsetOrNull:
			a.ask("${x=…} sets a variable")
			return val{}
		case syntax.RemSmallSuffix, syntax.RemLargeSuffix, syntax.RemSmallPrefix, syntax.RemLargePrefix:
			if v.known && pat.known {
				if t, ok := trimPattern(v.s, pat.s, p.Exp.Op); ok {
					return val{s: t, known: true}
				}
			}
		}
		return val{}
	}
	if v.known && !quoted && strings.ContainsAny(v.s, " \t\n*?[") {
		return val{} // bash splits and globs it
	}
	return v
}

func hasVar(e *env, name string) bool {
	_, ok := e.vars[name]
	return ok
}

// trimPattern is ${v%pat}, ${v%%pat}, ${v#pat} and ${v##pat}, for a
// pattern of plain characters, * and ?: anything else (a class, a zsh
// operator) and ox doesn't know the value.
func trimPattern(v, pat string, op syntax.ParExpOperator) (string, bool) {
	var b strings.Builder
	for i := 0; i < len(pat); i++ {
		switch ch := pat[i]; {
		case ch >= 0x80:
			return "", false
		case ch == '*':
			b.WriteString(".*")
		case ch == '?':
			b.WriteString(".")
		case strings.IndexByte(`[]\^#~()|<>`, ch) >= 0:
			return "", false
		default:
			b.WriteString(regexp.QuoteMeta(string(ch)))
		}
	}
	for i := 0; i < len(v); i++ {
		if v[i] >= 0x80 {
			return "", false
		}
	}
	re := regexp.MustCompile("(?s)^" + b.String() + "$")
	n := len(v)
	switch op {
	case syntax.RemSmallSuffix:
		for i := n; i >= 0; i-- {
			if re.MatchString(v[i:]) {
				return v[:i], true
			}
		}
	case syntax.RemLargeSuffix:
		for i := 0; i <= n; i++ {
			if re.MatchString(v[i:]) {
				return v[:i], true
			}
		}
	case syntax.RemSmallPrefix:
		for i := 0; i <= n; i++ {
			if re.MatchString(v[:i]) {
				return v[i:], true
			}
		}
	case syntax.RemLargePrefix:
		for i := n; i >= 0; i-- {
			if re.MatchString(v[:i]) {
				return v[i:], true
			}
		}
	}
	return v, true
}

// globRegexp turns a shell glob into a regexp: * and ** match anything
// (dotfiles too: his shell may set GLOB_DOTS), ? one character, [..] a
// class. slashes says whether * crosses a slash.
func globRegexp(g string, slashes bool) string {
	var b strings.Builder
	for i := 0; i < len(g); i++ {
		switch ch := g[i]; ch {
		case '*':
			if strings.HasPrefix(g[i:], "**/") {
				b.WriteString("(.*/)?")
				i += 2
				continue
			}
			if slashes || (i+1 < len(g) && g[i+1] == '*') {
				b.WriteString(".*")
				for i+1 < len(g) && g[i+1] == '*' {
					i++
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			if slashes {
				b.WriteString(".")
			} else {
				b.WriteString("[^/]")
			}
		case '[':
			j := strings.IndexByte(g[i+1:], ']')
			if j < 0 {
				b.WriteString(`\[`)
				continue
			}
			class := g[i+1 : i+1+j]
			class = strings.Replace(class, "!", "^", 1)
			b.WriteString("[" + strings.ReplaceAll(class, `\`, `\\`) + "]")
			i += j + 1
		case '^', '#', '~':
			b.WriteString(".*") // zsh extended glob: treat as anything
		default:
			b.WriteString(regexp.QuoteMeta(string(ch)))
		}
	}
	return b.String()
}

// maxSendFile is the largest file a send's key hashes.
const maxSendFile = 4 << 20

// sendHash is a file's sha256, for a send's key: a changed file is a
// different send. A file that isn't a plain file of at most 4 MB (a fifo,
// a device) has why set, and nothing is read.
func sendHash(path string) (sum, why string) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", "is missing"
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxSendFile {
		return "", "isn't a plain file of at most 4 MB"
	}
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(f, maxSendFile+1)); err != nil {
		return "", "can't be read"
	}
	return hex.EncodeToString(h.Sum(nil)), ""
}

// readPolicy is the policy for a chat: reads may touch its folder (unless
// that's home itself), ox's home, ~/.claude and the temp folders.
func readPolicy(home, oxHome, dir string) shellPolicy {
	p := shellPolicy{Home: filepath.Clean(home), OxHome: oxHome, Dir: dir}
	add := func(r string) {
		if r == "" {
			return
		}
		r = followLinks(filepath.Clean(r))
		h := followLinks(p.Home)
		if r == "/" || r == h || strings.HasPrefix(h, r+string(filepath.Separator)) {
			return
		}
		if !slices.Contains(p.Roots, r) {
			p.Roots = append(p.Roots, r)
		}
	}
	add(dir)
	add(oxHome)
	add(filepath.Join(home, ".claude", "projects"))
	add(filepath.Join(home, ".claude", "skills"))
	add(os.TempDir())
	add("/tmp")
	add("/private/tmp")
	return p
}

// classifyRead checks the Read tool's file the way a command's is checked.
func classifyRead(path string, p shellPolicy) shellVerdict {
	if p.WalkMax == 0 {
		p.WalkMax = 20000
	}
	if !filepath.IsAbs(path) {
		return shellVerdict{Kind: kindAsk, Why: "a relative path"}
	}
	a := &analysis{p: p}
	for _, q := range bothWays(filepath.Clean(path), path) {
		a.checkPath(q, readOpts{})
	}
	return a.verdict()
}

// bashBody is the text a gh pr|issue comment command sends: its --body,
// as the shell passes it. "" when it isn't one.
func bashBody(cmd string) string {
	f, err := syntax.NewParser().Parse(strings.NewReader(cmd), "")
	if err != nil {
		return ""
	}
	body := ""
	a := &analysis{}
	syntax.Walk(f, func(n syntax.Node) bool {
		c, ok := n.(*syntax.CallExpr)
		if !ok || len(c.Args) < 3 {
			return true
		}
		var words []string
		for _, w := range c.Args {
			v := a.word(w, newEnv(shellPolicy{}), false)
			words = append(words, v.s)
		}
		if words[0] != "gh" || (words[1] != "pr" && words[1] != "issue") || words[2] != "comment" {
			return true
		}
		for i, w := range words {
			if b, ok := strings.CutPrefix(w, "--body="); ok {
				body = b
			}
			if (w == "--body" || w == "-b") && i+1 < len(words) {
				body = words[i+1]
			}
		}
		return false
	})
	return body
}

package readygate

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// Move is a gh call in a Bash command that would mark a PR ready for review:
// gh pr ready, gh pr edit --add-label ready-for-review, or gh pr create
// without --draft or with that label.
type Move struct {
	Verb string // ready, edit or create
	PR   string // the PR it names: number, URL or branch; "" for Dir's branch
	Repo string // from -R/--repo, GH_REPO or a PR URL; "" when it names none
	Dir  string // where it runs: the last cd before it, else the cwd; "" after a cd ox can't follow
	// Unread says what ox couldn't read that it needs (a PR given as $N).
	Unread string
	// Readied: an edit after a gh pr ready of the same PR in the same
	// command, so the PR is out of draft when the label lands.
	Readied bool
	// For create: the branches, the body it opens with (as written when it
	// isn't plain text), and whether it opens as a draft (with the label).
	Base, Head, Body string
	Draft            bool
}

// ErrUnread is a command that may mark a PR ready but doesn't parse.
var ErrUnread = errors.New("ox couldn't parse this command, and it may mark a PR ready for review. Run the gh step as a plain command of its own")

// mentions is a command that may mark a PR ready, by its text alone.
var mentions = regexp.MustCompile(`(?s)\bgh\b.*\bpr\b.*\b(ready|create)\b|ready-for-review`)

// maxDepth bounds bash -c inside bash -c.
const maxDepth = 4

// Moves finds the ready moves in command, run in cwd for a user whose home
// is home. A command with no "gh" in it isn't parsed.
func Moves(command, cwd, home string) ([]Move, error) {
	if !strings.Contains(command, "gh") || !strings.Contains(command, "pr") {
		return nil, nil
	}
	s := &scan{home: home, dir: cwd}
	if !s.parse(command) {
		if mentions.MatchString(command) {
			return nil, ErrUnread
		}
		return nil, nil
	}
	for i, m := range s.moves {
		if m.Verb == "edit" {
			s.moves[i].Readied = slices.ContainsFunc(s.moves[:i], func(r Move) bool {
				return r.Verb == "ready" && r.PR == m.PR && r.Repo == m.Repo && r.Dir == m.Dir
			})
		}
	}
	return s.moves, nil
}

type scan struct {
	home  string
	dir   string
	env   map[string]string
	moves []Move
	depth int
}

// parse walks src as bash, else zsh; false when neither parses it.
func (s *scan) parse(src string) bool {
	for _, lang := range []syntax.LangVariant{syntax.LangBash, syntax.LangZsh} {
		f, err := syntax.NewParser(syntax.Variant(lang)).Parse(strings.NewReader(src), "")
		if err != nil {
			continue
		}
		syntax.Walk(f, func(n syntax.Node) bool {
			if c, ok := n.(*syntax.CallExpr); ok && len(c.Args) > 0 {
				s.call(src, c)
			}
			return true
		})
		return true
	}
	return false
}

// word is one argument: its value when it's plain text, and as written.
type word struct {
	v, raw string
	known  bool
}

func (s *scan) call(src string, c *syntax.CallExpr) {
	env := map[string]string{}
	for _, a := range c.Assigns {
		if a.Name != nil && a.Value != nil {
			if w := s.word(src, a.Value); w.known {
				env[a.Name.Value] = w.v
			}
		}
	}
	words := make([]word, len(c.Args))
	for i, a := range c.Args {
		words[i] = s.word(src, a)
	}
	// Words that run the next word as the command.
	for len(words) > 0 && words[0].known {
		switch filepath.Base(words[0].v) {
		case "command", "exec", "nohup", "time", "builtin":
			words = words[1:]
			continue
		case "env":
			words = words[1:]
			for len(words) > 0 && words[0].known && strings.Contains(words[0].v, "=") && !strings.HasPrefix(words[0].v, "-") {
				k, v, _ := strings.Cut(words[0].v, "=")
				env[k] = v
				words = words[1:]
			}
			continue
		}
		break
	}
	if len(words) == 0 || !words[0].known {
		return
	}
	switch filepath.Base(words[0].v) {
	case "cd", "pushd":
		s.cd(words[1:])
	case "bash", "sh", "zsh":
		if i := slices.IndexFunc(words, func(w word) bool { return w.v == "-c" }); i > 0 && i+1 < len(words) && words[i+1].known && s.depth < maxDepth {
			s.depth++
			if !s.parse(words[i+1].v) && mentions.MatchString(words[i+1].v) {
				s.moves = append(s.moves, Move{Verb: "ready", Dir: s.dir, Unread: "ox couldn't parse the command it runs"})
			}
			s.depth--
		}
	case "gh":
		if m, ok := s.gh(words[1:], env); ok {
			s.moves = append(s.moves, m)
		}
	}
}

func (s *scan) cd(args []word) {
	switch {
	case len(args) == 0:
		s.dir = s.home
	case !args[0].known || args[0].v == "-":
		s.dir = ""
	case filepath.IsAbs(args[0].v):
		s.dir = filepath.Clean(args[0].v)
	case s.dir != "":
		s.dir = filepath.Join(s.dir, args[0].v)
	}
}

// valueFlags are the flags of each gh pr verb that take a value.
var valueFlags = map[string][]string{
	"":      {"-R", "--repo"},
	"ready": {"-R", "--repo"},
	"edit": {"-R", "--repo", "-B", "--base", "-b", "--body", "-F", "--body-file", "-t", "--title", "-m", "--milestone",
		"--add-assignee", "--add-label", "--add-project", "--add-reviewer",
		"--remove-assignee", "--remove-label", "--remove-project", "--remove-reviewer"},
	"create": {"-R", "--repo", "-a", "--assignee", "-B", "--base", "-b", "--body", "-F", "--body-file", "-H", "--head",
		"-l", "--label", "-m", "--milestone", "-p", "--project", "-r", "--reviewer", "-T", "--template", "-t", "--title", "--recover"},
}

// flag is one flag and its value.
type flag struct {
	name string
	val  word
}

// split takes args apart into flags and positionals, for a verb's value
// flags: --name=value, -Xvalue, or the value as the next word.
func split(verb string, args []word) (flags []flag, pos []word) {
	takes := valueFlags[verb]
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case !a.known || !strings.HasPrefix(a.v, "-") || a.v == "-":
			pos = append(pos, a)
		case a.v == "--":
			pos = append(pos, args[i+1:]...)
			return flags, pos
		case strings.HasPrefix(a.v, "--") && strings.Contains(a.v, "="):
			name, v, _ := strings.Cut(a.v, "=")
			flags = append(flags, flag{name, word{v: v, raw: v, known: true}})
		case slices.Contains(takes, a.v):
			f := flag{name: a.v}
			if i+1 < len(args) {
				i++
				f.val = args[i]
			}
			flags = append(flags, f)
		case !strings.HasPrefix(a.v, "--") && len(a.v) > 2 && slices.Contains(takes, a.v[:2]):
			flags = append(flags, flag{a.v[:2], word{v: a.v[2:], raw: a.v[2:], known: true}})
		default:
			flags = append(flags, flag{name: a.v})
		}
	}
	return flags, pos
}

// gh reads a gh call's args (after "gh") as a ready move.
func (s *scan) gh(args []word, env map[string]string) (Move, bool) {
	// gh pr [-R repo] <verb> …: flags may come before the verb.
	_, pos := split("", args)
	if len(pos) < 2 || !pos[0].known || pos[0].v != "pr" || !pos[1].known {
		return Move{}, false
	}
	verb := pos[1].v
	if _, ok := valueFlags[verb]; !ok || verb == "" {
		return Move{}, false
	}
	at := slices.IndexFunc(args, func(w word) bool { return w.known && w.v == verb })
	before, _ := split("", args[:at])
	flags, rest := split(verb, args[at+1:])
	flags = append(before, flags...)
	m := Move{Verb: verb, Dir: s.dir, Repo: env["GH_REPO"]}
	has := func(names ...string) bool {
		return slices.ContainsFunc(flags, func(f flag) bool { return slices.Contains(names, f.name) })
	}
	labels := func(names ...string) bool {
		for _, f := range flags {
			if slices.Contains(names, f.name) && slices.Contains(strings.Split(f.val.v, ","), "ready-for-review") {
				return true
			}
		}
		return false
	}
	for _, f := range flags {
		switch f.name {
		case "-R", "--repo":
			if !f.val.known {
				return Move{}, false // a repo ox can't read is an unknown repo
			}
			m.Repo = strings.TrimPrefix(f.val.v, "github.com/")
		case "-B", "--base":
			m.Base = f.val.v
		case "-H", "--head":
			m.Head = f.val.v // owner:branch names the branch after the colon
			if i := strings.LastIndex(m.Head, ":"); i >= 0 {
				m.Head = m.Head[i+1:]
			}
		case "-b", "--body":
			m.Body = f.val.v
			if !f.val.known {
				m.Body = f.val.raw
			}
		case "-F", "--body-file":
			if f.val.known {
				m.Body = s.read(f.val.v)
			}
		}
	}
	switch verb {
	case "ready":
		if has("--undo") {
			return Move{}, false
		}
	case "edit":
		if !labels("--add-label") {
			return Move{}, false
		}
	case "create":
		draft := slices.ContainsFunc(flags, func(f flag) bool {
			return f.name == "-d" || f.name == "--draft" && (f.val.v == "" || f.val.v == "true")
		})
		if has("--dry-run", "-w", "--web") || draft && !labels("-l", "--label") {
			return Move{}, false
		}
		m.Draft = draft
		return m, true
	}
	if len(rest) > 0 {
		if !rest[0].known {
			m.Unread = "ox can't tell which PR " + rest[0].raw + " is; write the number or URL out"
		}
		m.PR = rest[0].v
		if r, _ := FromURL(m.PR); r != "" {
			m.Repo = r
		}
	}
	return m, true
}

// read is a --body-file's text, "" for stdin or a file ox can't read.
func (s *scan) read(path string) string {
	if path == "-" {
		return ""
	}
	if !filepath.IsAbs(path) {
		if s.dir == "" {
			return ""
		}
		path = filepath.Join(s.dir, path)
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, 1<<20))
	return string(b)
}

// word is a word's value when it's plain text: literals, quotes, a leading
// ~ and $HOME. Anything else (a command substitution, another variable)
// leaves it unknown, with raw as written.
func (s *scan) word(src string, w *syntax.Word) word {
	out := word{known: true}
	if start, end := int(w.Pos().Offset()), int(w.End().Offset()); start <= end && end <= len(src) {
		out.raw = src[start:end]
	}
	var b strings.Builder
	for i, p := range w.Parts {
		switch p := p.(type) {
		case *syntax.Lit:
			v := p.Value
			if i == 0 && (v == "~" || strings.HasPrefix(v, "~/")) {
				v = s.home + v[1:]
			}
			b.WriteString(unescape(v, ""))
		case *syntax.SglQuoted:
			if p.Dollar {
				out.known = false
			}
			b.WriteString(p.Value)
		case *syntax.DblQuoted:
			for _, q := range p.Parts {
				switch q := q.(type) {
				case *syntax.Lit:
					b.WriteString(unescape(q.Value, "\"\\$`\n"))
				case *syntax.ParamExp:
					if !s.homeVar(src, q) {
						out.known = false
					}
					b.WriteString(s.home)
				default:
					out.known = false
				}
			}
		case *syntax.ParamExp:
			if !s.homeVar(src, p) {
				out.known = false
			}
			b.WriteString(s.home)
		default:
			out.known = false
		}
	}
	if out.known {
		out.v = b.String()
	}
	return out
}

// homeVar is $HOME or ${HOME}, as written.
func (s *scan) homeVar(src string, p *syntax.ParamExp) bool {
	start, end := int(p.Pos().Offset()), int(p.End().Offset())
	return start <= end && end <= len(src) && (src[start:end] == "$HOME" || src[start:end] == "${HOME}")
}

// unescape takes the shell's backslashes out: before any character when
// only is "", else before those in only.
func unescape(s, only string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && (only == "" || strings.IndexByte(only, s[i+1]) >= 0) {
			i++
			if s[i] == '\n' {
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// Judge says whether move may run: nil when it may. The repo is the one
// the command names, else where it runs; an unknown repo passes, and so
// does one out of scope, but for the ready-for-review label on a CBX1 draft.
func Judge(ctx context.Context, env Env, m Move) error {
	repo := m.Repo
	if repo == "" {
		repo = RepoOf(ctx, m.Dir)
	}
	if ScopeOf(repo) == Out && !CBX1(repo) {
		return nil
	}
	switch {
	case m.Verb == "create" && m.Draft:
		return &Denied{PR: "A new " + repo + " draft", Why: newDraftWhy}
	case m.Unread != "" && ScopeOf(repo) != Out:
		return &Denied{PR: label(repo, ""), Why: m.Unread}
	case m.Unread != "":
		return nil
	case m.Verb == "create":
		return MayOpenReady(ctx, env, m.Dir, repo, m.Base, m.Head, m.Body)
	}
	return Check(ctx, env, PR{Dir: m.Dir, Repo: repo, Sel: m.PR, Labels: m.Verb == "edit" && !m.Readied})
}

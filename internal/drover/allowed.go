package drover

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/ashvinbhat/ox/internal/filelock"
)

// Always allow: on a card with no stop in it, he can say yes for good. ox
// remembers each part of the call it didn't know, a program and its
// subcommand (gh run watch) or an MCP tool by its full name, in
// ~/.ox/drover/allowed.json, and from then on that part counts as a read
// in every chat. The words after it don't widen it: gh run watch is not
// gh run rerun, and every word is still checked, so no learned part writes
// into ox's or Claude's settings, a dotfile, a folder on PATH, or reads a
// secret. It never learns a program that runs other code (an interpreter,
// a shell, a build tool) or changes the system, and it never shows on a
// card with a stop: a send as him, a merge, a delete, or prod. Each part
// is an act with Undo, which forgets it.

// Always is his "Always allow" on a card.
const Always = "always"

// allowedFile is the list he always allows.
type allowedFile struct {
	Commands []string `json:"commands,omitempty"` // "gh run watch"
	Tools    []string `json:"tools,omitempty"`    // "mcp__claude_ai_Slack__slack_read_thread"
}

func allowedPath(oxHome string) string { return filepath.Join(oxHome, "drover", "allowed.json") }

// loadAllowed reads the list; a missing or broken file is an empty list.
func loadAllowed(oxHome string) allowedFile {
	var f allowedFile
	b, err := os.ReadFile(allowedPath(oxHome))
	if err != nil {
		return f
	}
	_ = json.Unmarshal(b, &f)
	return f
}

// changeAllowed changes the list under its lock.
func changeAllowed(oxHome string, fn func(f *allowedFile)) error {
	path := allowedPath(oxHome)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return filelock.With(path+".lock", func() error {
		var f allowedFile
		b, err := os.ReadFile(path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return err
		default:
			if err := json.Unmarshal(b, &f); err != nil {
				return fmt.Errorf("read %s: %w", path, err)
			}
		}
		fn(&f)
		out, err := json.MarshalIndent(f, "", "  ")
		if err != nil {
			return err
		}
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, append(out, '\n'), 0o600); err != nil {
			return err
		}
		return os.Rename(tmp, path)
	})
}

// learn remembers what a card's Always allow covers, each part an act with
// Undo, and logs its ✓ line in the chat.
func (m *Manager) learn(chat string, parts []string) {
	home := m.Home()
	now := m.cfg.Now()
	for _, part := range parts {
		added := false
		err := changeAllowed(home, func(f *allowedFile) {
			list := &f.Commands
			if isTool(part) {
				list = &f.Tools
			}
			if !slices.Contains(*list, part) {
				*list = append(*list, part)
				added = true
			}
		})
		if err != nil || !added {
			continue
		}
		a, err := addAct(home, Act{Chat: chat, Kind: ActAllow, State: ActDone, Done: now.UTC(), Allowed: part,
			Line: "Always allowed " + part + " in every chat"}, now)
		if err != nil {
			continue
		}
		m.log(chat, Event{Kind: KindAct, ID: a.ID, Text: a.Line})
	}
	m.changed(chat)
}

// forget is Undo of an Always allow.
func forget(oxHome, part string) error {
	return changeAllowed(oxHome, func(f *allowedFile) {
		f.Commands = slices.DeleteFunc(f.Commands, func(s string) bool { return s == part })
		f.Tools = slices.DeleteFunc(f.Tools, func(s string) bool { return s == part })
	})
}

func isTool(part string) bool { return strings.HasPrefix(part, "mcp__") }

// subWord is a word that reads as a subcommand: gh's run, docker's compose.
var subWord = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// subDepth is how many subcommand words a program takes: gh run watch.
var subDepth = map[string]int{"gh": 2, "ox": 2, "aws": 2, "gcloud": 2, "az": 2}

// neverLearn are programs Always allow never learns: each runs other code
// (a shell, an interpreter, a build tool, a program it's given), changes
// the system, or deletes. A card with one never offers Always allow.
var neverLearn = map[string]string{}

func init() {
	for why, names := range map[string]string{
		"runs code": "sh bash zsh dash ksh fish csh tcsh python python2 python3 pypy pypy3 node nodejs deno bun ruby irb perl php lua luajit " +
			"tclsh wish Rscript R julia swift swiftc osascript jxa awk gawk mawk nawk sed gsed ed ex vi vim nvim emacs nano " +
			"eval exec source . env xargs parallel find fd watch nohup time timeout nice renice sudo su doas command builtin " +
			"script expect make gmake cmake ninja mvn mvnw gradle gradlew ant sbt go cargo rustc gcc cc clang javac java kotlin " +
			"npm npx yarn pnpm pip pip3 pipx uv uvx poetry pytest tox nox rake bundle gem just task docker podman kubectl helm " +
			"terraform tofu ssh scp sftp rsync open xdg-open ln install defaults launchctl crontab at batch security " +
			"chmod chown chgrp chflags xattr tccutil spctl csrutil networksetup scutil systemsetup pmset diskutil " +
			"kill pkill killall shutdown reboot halt claude codex gemini opencode git-lfs",
		"deletes": "rm rmdir unlink trash shred srm truncate dd",
		"sends":   "curl wget http https xh nc ncat netcat telnet socat ftp mail mailx sendmail slack",
		"shell": "alias unalias set unset export declare typeset local readonly shopt setopt unsetopt trap hash enable " +
			"functions autoload zmodload bindkey fc history emulate noglob coproc let getopts shift ulimit umask wait " +
			"jobs fg bg disown pushd popd dirs exit return break continue type which whence where rehash compdef zle",
	} {
		for _, n := range strings.Fields(names) {
			neverLearn[n] = why
		}
	}
}

// runsCode are subcommand words that install, run or edit code: brew
// install, mise run. A flag can put one after a part he learned (brew -v
// install), so every plain word is checked, not just the part's, and the
// first is checked against neverLearn too (brew -v sh).
var runsCode = regexp.MustCompile(`^(install|uninstall|reinstall|upgrade|update|tap|untap|link|unlink|services|bundle|postinstall|autoremove|cleanup|run|exec|shell|eval|edit|plugin|plugins|extension|extensions)$`)

// stopVerbs are words that make a call a stop: it sends as him, merges or
// deletes.
var stopVerbs = regexp.MustCompile(`(?i)(^|[^a-z])(send|post|reply|respond|comment|publish|share|invite|merge|delete|remove|trash|destroy|drop|purge|wipe|erase|archive|close|revoke|cancel|approve|dismiss|transfer)([^a-z]|$)`)

// isStop says a name sends, merges or deletes, camelCase split first.
func isStop(name string) bool { return stopVerbs.MatchString(snake(name)) }

// snake splits camelCase: sendMessage is send_message.
func snake(s string) string {
	var b strings.Builder
	for i, r := range s {
		if i > 0 && unicode.IsUpper(r) {
			b.WriteByte('_')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// progName is a program ox may learn: a plain name, no path.
var progName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)

// prodWord is prod anywhere in a call: it always asks, with no Always.
var prodWord = regexp.MustCompile(`(?i)(^|[^a-z0-9])(prod|production|prd)([^a-z0-9]|$)`)

// ghLocal are gh's verbs that act on nothing on GitHub: past ox's reads,
// the ones he may always allow. Any other gh verb acts on GitHub as him.
var ghLocal = []string{"view", "list", "status", "checks", "diff", "watch", "download", "checkout"}

// gitLearn are git's subcommands he may always allow; gitStop are a send,
// a merge or a delete. Any other asks with no Always.
var (
	gitLearn = []string{"fetch", "switch", "add", "commit", "stash", "rebase", "cherry-pick", "revert",
		"tag", "worktree", "ls-tree", "ls-remote", "rev-list", "for-each-ref", "show-ref", "describe", "shortlog", "reflog",
		"name-rev", "count-objects", "range-diff", "format-patch", "apply", "am", "bisect", "mv"}
	gitStop = []string{"push", "send-email", "request-pull", "merge", "rm", "clean", "gc", "prune", "reset", "filter-branch",
		"filter-repo", "update-ref", "replace"}
	// gitStopFlags make a learned git part a stop: it throws work away.
	gitStopFlags = []string{"--hard", "--force", "-f", "-D", "--delete", "-d", "--discard-changes", "--prune", "--overwrite-ignore", "drop", "clear", "remove", "prune"}
)

// unknownCmd is a command ox doesn't know: a part he may always allow,
// unless it runs other code. Its unit is the program and the subcommand
// words that follow it.
func (a *analysis) unknownCmd(name string, args []val, e *env) {
	if why, ok := neverLearn[name]; ok {
		if why == "deletes" || why == "sends" {
			a.stop = true
		}
		a.ask("%s isn't a read, and ox never learns it: it %s", name, why)
		return
	}
	if strings.HasPrefix(name, "mcp__") || !progName.MatchString(name) {
		a.ask("%s runs a program by its path", name)
		return
	}
	first := true
	for _, w := range args {
		if !w.known || w.glob || !subWord.MatchString(w.s) || a.names(w.s, e) {
			continue
		}
		if isStop(w.s) {
			a.stop = true
			a.ask("%s %s sends, merges or deletes", name, w.s)
			return
		}
		_, never := neverLearn[w.s]
		if (first && never) || runsCode.MatchString(w.s) {
			a.ask("%s %s installs or runs code, and ox never learns it", name, w.s)
			return
		}
		first = false
	}
	unit := []string{name}
	rest := args
	for len(unit) < 1+max(subDepth[name], 1) && len(rest) > 0 && rest[0].known && !rest[0].glob && subWord.MatchString(rest[0].s) && !a.names(rest[0].s, e) {
		unit = append(unit, rest[0].s)
		rest = rest[1:]
	}
	a.learnable(unit, rest, e)
}

// names says a word is a file or folder where the shell may be: tree src
// lists a folder, so its part is tree, not tree src.
func (a *analysis) names(w string, e *env) bool {
	for _, c := range e.cwds {
		if _, err := os.Lstat(filepath.Join(c, w)); err == nil {
			return true
		}
	}
	return false
}

// learnable checks a part he may always allow: every word known, none a
// path into settings, PATH or a secret. Learned, it runs; else it asks,
// with Always allow on the card.
func (a *analysis) learnable(unit []string, rest []val, e *env) {
	key := strings.Join(unit, " ")
	if isStop(key) {
		a.stop = true
		a.ask("%s sends, merges or deletes", key)
		return
	}
	if e.cwds == nil {
		a.ask("ox can't tell which folder %s runs in", key)
		return
	}
	for _, w := range rest {
		if !w.known || w.glob {
			a.ask("%s gets a word ox can't know before it runs", key)
			return
		}
		for _, p := range pathsIn(w.s) {
			for _, r := range a.resolve(p, e) {
				if a.p.isSecret(r) || a.p.isSecret(followLinks(r)) {
					a.refuse("it reads %s, which is on the secret deny list", tilde(r))
					return
				}
				if a.guarded(r) || a.guarded(followLinks(r)) {
					a.ask("%s gets %s, in a folder only he changes", key, tilde(r))
					return
				}
			}
		}
	}
	if slices.Contains(a.p.Learned, key) {
		if a.cur != nil && len(a.cur.Args) > 0 && unit[0] != "git" && unit[0] != "gh" && unit[0] != "ox" && unit[0] != "yoke" {
			a.insert(a.cur.Args[0].Pos().Offset(), "command ")
		}
		return
	}
	if !slices.Contains(a.units, key) {
		a.units = append(a.units, key)
	}
	if a.softWhy == "" {
		a.softWhy = key + " isn't a read ox knows"
	}
}

// pathsIn are the paths a word may name: itself, or a flag's value.
func pathsIn(w string) []string {
	if w == "" || w == "-" {
		return nil
	}
	if !strings.HasPrefix(w, "-") {
		if _, v, ok := strings.Cut(w, "="); ok {
			return []string{w, v}
		}
		return []string{w}
	}
	var out []string
	if _, v, ok := strings.Cut(w, "="); ok && v != "" {
		out = append(out, v)
	}
	if i := strings.IndexAny(w, "/~"); i > 0 {
		out = append(out, w[i:])
	}
	return out
}

// guarded says a path is where a learned part must never write: ox's home
// (but for its checkouts), a dotfile or dot folder in home, ~/Library,
// a folder on PATH, or anything outside home but temp.
func (a *analysis) guarded(p string) bool {
	p = filepath.Clean(p)
	if quietSink(p) {
		return false
	}
	under := func(dir string) bool {
		dir = filepath.Clean(dir)
		return p == dir || strings.HasPrefix(p, dir+"/")
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir != "" && filepath.IsAbs(dir) && under(dir) {
			return true
		}
	}
	if a.p.OxHome != "" {
		for _, ox := range []string{a.p.OxHome, followLinks(a.p.OxHome)} {
			if under(filepath.Join(ox, "worktrees")) {
				return false
			}
			if under(ox) {
				return true
			}
		}
	}
	for _, h := range []string{a.p.Home, followLinks(a.p.Home)} {
		if !under(h) || p == h {
			continue
		}
		first, _, _ := strings.Cut(strings.TrimPrefix(p, h+"/"), "/")
		return strings.HasPrefix(first, ".") || first == "Library" || first == "go" || first == "bin"
	}
	for _, t := range []string{os.TempDir(), "/tmp", "/private/tmp", followLinks(os.TempDir())} {
		if under(t) {
			return false
		}
	}
	return true
}

// connectorRead says an MCP tool only reads: its own name, after the
// server, starts with a read verb (read, get, list, search, fetch, view,
// query), or with the app's name and then one (slack_read_channel on
// Slack's server); no word in it sends, merges or deletes; it isn't one of
// ox's own tools; and no input carries a URL, which could take what the
// chat read to another host.
func connectorRead(tool string, input map[string]any) bool {
	server, name, ok := mcpName(tool)
	if !ok || server == "ox" || isStop(name) || prodWord.MatchString(name) {
		return false
	}
	words := strings.FieldsFunc(strings.ToLower(snake(name)), func(r rune) bool { return r == '_' || r == '-' })
	if len(words) == 0 {
		return false
	}
	reads := []string{"read", "get", "list", "search", "fetch", "view", "query"}
	verb := words[0]
	if !slices.Contains(reads, verb) {
		if len(words) < 2 || !strings.Contains(strings.ToLower(server), words[0]) {
			return false
		}
		verb = words[1]
	}
	if !slices.Contains(reads, verb) {
		return false
	}
	b, _ := json.Marshal(input)
	return !strings.Contains(string(b), "://") && !prodWord.Match(b)
}

// mcpName splits mcp__server__tool.
func mcpName(tool string) (server, name string, ok bool) {
	rest, ok := strings.CutPrefix(tool, "mcp__")
	if !ok {
		return "", "", false
	}
	server, name, ok = strings.Cut(rest, "__")
	return server, name, ok && server != "" && name != ""
}

// toolVerdict judges an MCP tool: a learned one or a connector read runs;
// any other asks, with Always allow unless it's a stop.
func (m *Manager) toolVerdict(tool string, input map[string]any) shellVerdict {
	if slices.Contains(loadAllowed(m.Home()).Tools, tool) || connectorRead(tool, input) {
		return shellVerdict{Kind: kindRead}
	}
	_, name, _ := mcpName(tool)
	b, _ := json.Marshal(input)
	if isStop(name) || prodWord.MatchString(tool) || prodWord.Match(b) {
		return shellVerdict{Kind: kindAsk, Why: tool + " sends, merges, deletes or touches prod"}
	}
	return shellVerdict{Kind: kindAsk, Why: tool + " isn't a read ox knows", Learn: []string{tool}}
}

// allowedFor is the list as a policy carries it.
func (m *Manager) allowedFor() []string { return loadAllowed(m.Home()).Commands }

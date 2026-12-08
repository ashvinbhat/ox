package drover

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ashvinbhat/ox/internal/ghreview"
	"github.com/ashvinbhat/ox/internal/journal"
)

// Bookkeeping: yoke add, done and note, ox journal add, and ox review
// record and ask just run, with no card. When the command's result comes
// back, ox works out exactly what it changed, from yoke's own event log,
// the journal's day file and the review ledger as they were before it ran,
// and shows each change as a ✓ line with Undo, in the same acts log as
// Drover's typed tools. Undo goes through the same code: a task is marked
// dropped (yoke can't delete one), a status is put back, a journal entry
// or a ledger file goes back to what it was if nobody changed it since.

// Yoke is what the bookkeeping lines need from yoke: its recent events, a
// task's number, and how Undo puts a status back.
type Yoke interface {
	Events(n int) ([]YokeEvent, error)
	Find(ref string) (hash string, seq int, err error)
	SetStatus(seq int, status string) error
}

// YokeEvent is one line of `yoke log --json`.
type YokeEvent struct {
	Task string    `json:"taskId"`
	Type string    `json:"eventType"`
	Old  string    `json:"oldValue"`
	New  string    `json:"newValue"`
	At   time.Time `json:"createdAt"`
}

// expected is a bookkeeping command allowed to run, and what it may
// change as it was before.
type expected struct {
	chat    string
	books   []bookCall
	start   time.Time
	journal string
	before  *string
	ledgers []FileOp
	reviews []FileOp // ox review start: the context it saves, before
}

// expect notes a bookkeeping command before it runs.
func (m *Manager) expect(chat, toolUseID string, books []bookCall) {
	home := m.Home()
	now := m.cfg.Now()
	x := &expected{chat: chat, books: books, start: now}
	for _, b := range books {
		switch b.Verb {
		case "ox journal add":
			if x.journal == "" {
				x.journal = journal.Path(home, now)
				x.before, _ = readOp(x.journal)
			}
		case "ox review record", "ox review ask":
			if path, ok := ledgerPath(home, b.Args); ok && !slices.ContainsFunc(x.ledgers, func(o FileOp) bool { return o.Path == path }) {
				before, _ := readOp(path)
				x.ledgers = append(x.ledgers, FileOp{Path: path, Before: before})
			}
		case "ox review start":
			if path, ok := prepPath(home, b.Args); ok && !slices.ContainsFunc(x.reviews, func(o FileOp) bool { return o.Path == path }) {
				before, _ := readOp(path)
				x.reviews = append(x.reviews, FileOp{Path: path, Before: before})
			}
		}
	}
	if toolUseID == "" {
		toolUseID = "anon-" + randHex(6)
	}
	m.mu.Lock()
	m.expects[toolUseID] = x
	m.mu.Unlock()
}

// prLink is a PR's URL, as ox review takes it.
var prURL = regexp.MustCompile(`^https://github\.com/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)/pull/([0-9]{1,9})/?$`)

// ledgerPath is the review ledger a command's PR URL names.
func ledgerPath(oxHome string, args []val) (string, bool) {
	for _, a := range args {
		if g := prURL.FindStringSubmatch(a.s); g != nil && a.known {
			n, _ := strconv.Atoi(g[3])
			return ghreview.StatePath(oxHome, g[1]+"/"+g[2], n), true
		}
	}
	return "", false
}

// prepPath is the context ox review start saves for the PR a command's
// URL names.
func prepPath(oxHome string, args []val) (string, bool) {
	for _, a := range args {
		if g := prURL.FindStringSubmatch(a.s); g != nil && a.known {
			n, _ := strconv.Atoi(g[3])
			return filepath.Join(ghreview.WorkDir(oxHome, g[1]+"/"+g[2], n), "context.json"), true
		}
	}
	return "", false
}

// reviewActs is each review ox review start prepared: a checkout and its
// diff. No Undo: ox removes the checkout once the PR merges.
func reviewActs(x *expected) []Act {
	var out []Act
	for _, op := range x.reviews {
		after, _ := readOp(op.Path)
		if after == nil || same(after, op.Before) {
			continue
		}
		var p ghreview.Prep
		_ = json.Unmarshal([]byte(*after), &p)
		what := filepath.Base(filepath.Dir(op.Path))
		if p.PR != nil && p.PR.OwnerRepo != "" {
			what = fmt.Sprintf("%s#%d", p.PR.OwnerRepo, p.PR.Number)
		}
		line := "Started a review of " + what
		if p.Worktree != "" {
			line += ": its checkout is " + tilde(p.Worktree)
		}
		out = append(out, Act{Kind: ActReview, Line: line + ". No Undo: ox removes the checkout once the PR merges"})
	}
	return out
}

// landed records what the bookkeeping commands whose results came back
// changed. ids are the results' tool_use ids; with chatDone, every
// command still expected in that chat (its turn ended).
func (m *Manager) landed(chat string, ids []string, chatDone bool) {
	m.mu.Lock()
	var xs []*expected
	for id, x := range m.expects {
		if x.chat != chat {
			continue
		}
		if chatDone || slices.Contains(ids, id) {
			xs = append(xs, x)
			delete(m.expects, id)
		}
	}
	m.mu.Unlock()
	for _, x := range xs {
		m.record(x)
	}
}

// record turns what a bookkeeping command changed into ✓ lines.
func (m *Manager) record(x *expected) {
	home := m.Home()
	now := m.cfg.Now()
	var acts []Act
	acts = append(acts, m.yokeActs(x, now)...)
	acts = append(acts, journalActs(x)...)
	acts = append(acts, ledgerActs(x)...)
	acts = append(acts, reviewActs(x)...)
	for _, a := range acts {
		a.Chat, a.State, a.Done = x.chat, ActDone, now.UTC()
		a, err := addAct(home, a, now)
		if err != nil {
			continue
		}
		ev := Event{Kind: KindAct, ID: a.ID, Text: a.Line}
		if !a.Undoable() {
			ev.ID = ""
		}
		m.log(x.chat, ev)
	}
	if len(acts) > 0 {
		m.changed(x.chat)
	}
}

// yokeArgs splits yoke add's words: the title and the keys.
func yokeArgs(args []val) (first val, keys []string) {
	takes := []string{"-b", "--body", "--from", "-k", "--key", "--parent", "-p", "--priority", "-t", "--tag", "-o", "--outcome"}
	first = val{}
	gotFirst := false
	for i := 0; i < len(args); i++ {
		w := args[i]
		if w.known && w.s == "--" {
			if !gotFirst && i+1 < len(args) {
				first, gotFirst = args[i+1], true
			}
			break
		}
		if w.known && strings.HasPrefix(w.s, "-") && len(w.s) > 1 {
			name, value, has := strings.Cut(w.s, "=")
			if slices.Contains(takes, name) {
				if !has && i+1 < len(args) {
					i++
					value, has = args[i].s, args[i].known
				}
				if (name == "-k" || name == "--key") && has {
					keys = append(keys, value)
				}
			}
			continue
		}
		if !gotFirst {
			first, gotFirst = w, true
		}
	}
	return first, keys
}

// yokeActs matches yoke's events since the command started to the yoke
// commands in it: an add claims the task it created (by its title), a done
// the status change to done, a note the note. A word ox couldn't know
// (yoke done $id) claims first what this command created.
func (m *Manager) yokeActs(x *expected, now time.Time) []Act {
	var calls []bookCall
	for _, b := range x.books {
		if strings.HasPrefix(b.Verb, "yoke ") {
			calls = append(calls, b)
		}
	}
	if len(calls) == 0 || m.cfg.Yoke == nil {
		return nil
	}
	evs, err := m.cfg.Yoke.Events(200)
	if err != nil {
		return nil
	}
	from, to := x.start.Add(-2*time.Second), now.Add(2*time.Second)
	var window []YokeEvent
	for _, ev := range evs {
		if !ev.At.Before(from) && !ev.At.After(to) {
			window = append(window, ev)
		}
	}
	claimed := make([]bool, len(window))
	seqs := map[string]int{}
	seqOf := func(hash string) int {
		if n, ok := seqs[hash]; ok {
			return n
		}
		_, n, err := m.cfg.Yoke.Find(hash)
		if err != nil {
			n = 0
		}
		seqs[hash] = n
		return n
	}
	var created []string
	claim := func(want func(YokeEvent) bool, prefer []string) int {
		for _, pass := range []bool{true, false} {
			for i, ev := range window {
				if claimed[i] || !want(ev) {
					continue
				}
				if pass && len(prefer) > 0 && !slices.Contains(prefer, ev.Task) {
					continue
				}
				claimed[i] = true
				return i
			}
			if len(prefer) == 0 {
				break
			}
		}
		return -1
	}
	var out []Act
	for _, c := range calls {
		first, keys := yokeArgs(c.Args)
		switch c.Verb {
		case "yoke add":
			i := claim(func(ev YokeEvent) bool {
				return ev.Type == "created" && (!first.known || ev.New == first.s)
			}, nil)
			if i >= 0 {
				ev := window[i]
				created = append(created, ev.Task)
				n := seqOf(ev.Task)
				out = append(out, Act{Kind: ActTask, Task: n, Line: fmt.Sprintf("Added task #%d: %s. Undo marks it dropped: yoke can't delete a task", n, clipRunes(ev.New, 120))})
				continue
			}
			for _, k := range keys {
				hash, n, err := m.cfg.Yoke.Find(k)
				if err != nil {
					continue
				}
				if j := claim(func(ev YokeEvent) bool {
					return ev.Task == hash && (ev.Type == "reopened" || ev.Type == "status_changed")
				}, nil); j >= 0 {
					ev := window[j]
					out = append(out, Act{Kind: ActStatus, Task: n, Was: ev.Old, Line: fmt.Sprintf("Reopened task #%d, found by its key %s", n, k)})
				}
				for claim(func(ev YokeEvent) bool { return ev.Task == hash }, nil) >= 0 {
				}
				out = append(out, Act{Kind: ActNote, Task: n, Line: fmt.Sprintf("Updated task #%d, found by its key %s. No Undo: it was there before", n, k)})
				break
			}
		case "yoke done":
			want := func(ev YokeEvent) bool { return ev.Type == "status_changed" && ev.New == "done" }
			prefer := created
			if first.known {
				hash, _, err := m.cfg.Yoke.Find(first.s)
				if err != nil {
					continue
				}
				want = func(ev YokeEvent) bool { return ev.Task == hash && ev.Type == "status_changed" && ev.New == "done" }
				prefer = nil
			}
			if i := claim(want, prefer); i >= 0 {
				ev := window[i]
				n := seqOf(ev.Task)
				out = append(out, Act{Kind: ActStatus, Task: n, Was: ev.Old, Line: fmt.Sprintf("Marked task #%d done (it was %s)", n, ev.Old)})
			}
		case "yoke note":
			want := func(ev YokeEvent) bool { return ev.Type == "note_added" }
			prefer := created
			if first.known {
				hash, _, err := m.cfg.Yoke.Find(first.s)
				if err != nil {
					continue
				}
				want = func(ev YokeEvent) bool { return ev.Task == hash && ev.Type == "note_added" }
				prefer = nil
			}
			if i := claim(want, prefer); i >= 0 {
				ev := window[i]
				n := seqOf(ev.Task)
				out = append(out, Act{Kind: ActNote, Task: n, Line: fmt.Sprintf("Added a note to task #%d. No Undo: yoke keeps every note", n)})
			}
		}
	}
	return out
}

// journalActs finds the entries ox journal add appended: each block after
// what the day file held before that carries the decision's words.
func journalActs(x *expected) []Act {
	if x.journal == "" {
		return nil
	}
	after, _ := readOp(x.journal)
	if after == nil {
		return nil
	}
	before := ""
	if x.before != nil {
		before = *x.before
	}
	if !strings.HasPrefix(*after, before) {
		return nil
	}
	added := (*after)[len(before):]
	var blocks []string
	for _, chunk := range strings.Split(added, "\n### ")[1:] {
		blocks = append(blocks, "### "+strings.TrimSuffix(chunk, "\n")+"\n")
	}
	var out []Act
	used := map[int]bool{}
	for _, b := range x.books {
		if b.Verb != "ox journal add" {
			continue
		}
		decided := argValue(b.Args, "--decided")
		for i, block := range blocks {
			if used[i] || decided == "" || !strings.Contains(block, "\n- Decided: "+oneLine(decided)+"\n") {
				continue
			}
			used[i] = true
			out = append(out, Act{Kind: ActDecision, Journal: x.journal, Block: block, Fresh: x.before == nil,
				Line: "Logged a decision in today's journal: " + clipRunes(oneLine(decided), 80)})
			break
		}
	}
	return out
}

// argValue is a --flag's value among known words.
func argValue(args []val, flag string) string {
	for i, a := range args {
		if !a.known {
			continue
		}
		if v, ok := strings.CutPrefix(a.s, flag+"="); ok {
			return v
		}
		if a.s == flag && i+1 < len(args) && args[i+1].known {
			return args[i+1].s
		}
	}
	return ""
}

// ledgerActs is each review ledger the command changed.
func ledgerActs(x *expected) []Act {
	var out []Act
	for _, op := range x.ledgers {
		after, _ := readOp(op.Path)
		if same(after, op.Before) {
			continue
		}
		what := strings.TrimSuffix(filepath.Base(op.Path), ".json")
		out = append(out, Act{Kind: ActLedger, Files: []FileOp{{Path: op.Path, Before: op.Before, After: after}},
			Line: "Saved " + what + " in ox's review ledger"})
	}
	return out
}

// undoLedger puts a ledger file back, if it still holds what the command
// wrote.
func undoLedger(oxHome string, ops []FileOp) error {
	dir := filepath.Join(oxHome, "reviews") + string(filepath.Separator)
	for _, o := range ops {
		if !strings.HasPrefix(o.Path, dir) || strings.Contains(o.Path[len(dir):], string(filepath.Separator)) {
			return errors.New("that file isn't in ox's review ledger")
		}
		now, err := readOp(o.Path)
		if err != nil {
			return err
		}
		if !same(now, o.After) {
			return fmt.Errorf("%s changed since: ox leaves it alone", tilde(o.Path))
		}
	}
	for _, o := range ops {
		if o.Before == nil {
			if err := os.Remove(o.Path); err != nil {
				return err
			}
			continue
		}
		if err := writeOp(o.Path, o.Before); err != nil {
			return err
		}
	}
	return nil
}

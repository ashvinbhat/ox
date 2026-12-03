// Package web is ox serve: home in a browser, the your-move queue. The one
// thing waiting on Ashvin sits on top on its own; every other ask is one line
// in its own words; running threads follow; finished work folds away. Counts,
// ages and PR numbers live in a row's peek, never in the row. Everything comes
// from data ox already keeps (the asks queue over the PR cache, the desktop
// app's thread files), so nothing on the page is model text claiming a state.
package web

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ashvinbhat/ox/internal/asks"
	"github.com/ashvinbhat/ox/internal/desktop"
	"github.com/ashvinbhat/ox/internal/drover"
	"github.com/ashvinbhat/ox/internal/stops"
)

// Inputs is what home is built from. ox serve fills it from ~/.ox and the
// desktop app on every load; tests pass fixtures.
type Inputs struct {
	Queue    asks.Queue
	Threads  []Thread
	PRs      []asks.PR                // cached PR state
	Named    map[string]asks.PRStatus // PRs asks name, by short ref
	Reviews  []Review                 // the PRs behind review asks
	Stops    []stops.Stop
	Problems []string // ox's background jobs that keep failing
	Chats    []drover.Summary
	Drover   bool // chats run here: an ask with no conversation opens a new one
}

// Thread is a desktop thread as home sees it.
type Thread struct {
	ID         string
	Title      string
	State      desktop.State
	Recap      string
	LastActive time.Time
	Started    time.Time // when it began, so the rail's order holds still
	PRs        []PRLink
}

// PRLink is a PR's short ref and its GitHub URL.
type PRLink struct{ Ref, URL string }

// Review is a PR someone asked Ashvin to review. Why is the ledger's
// reason ("asked by Neeraj (DM)", "new commits since your review").
type Review struct {
	Ref, Title, Author, Why string
}

// Home is the page's content.
type Home struct {
	Top       *Item     `json:"top,omitempty"`
	Also      []Item    `json:"also,omitempty"`
	Running   []Running `json:"running,omitempty"`
	Done      []Done    `json:"done,omitempty"`
	DoneNames string    `json:"-"`
	Problems  []string  `json:"problems,omitempty"`
}

// Item is one ask. Text is the ask in words; Where names the thread or the
// person it comes from. Peek holds the facts the row leaves out; Actions are
// what he can do about it, the main one first.
type Item struct {
	ID      string   `json:"id"`
	Kind    string   `json:"kind"`
	Tone    string   `json:"tone"`
	Text    string   `json:"text"`
	Quote   string   `json:"quote,omitempty"`
	Where   string   `json:"where,omitempty"`
	Link    string   `json:"link,omitempty"` // GitHub
	Stale   bool     `json:"stale,omitempty"`
	Peek    []Line   `json:"peek,omitempty"`
	Actions []Action `json:"actions"`
	// Thread is the desktop thread a question comes from, for Talk to
	// Drover.
	Thread string `json:"-"`
	// Waited is the age in words. It's left out of the page's version, so
	// a minute passing doesn't push a refresh.
	Waited string `json:"-"`
	// Since is when it started waiting, for ranking ⌘K's results.
	Since time.Time `json:"-"`
}

// Line is one fact in a peek, a link when URL is set.
type Line struct {
	Text string `json:"text"`
	URL  string `json:"url,omitempty"`
}

// Action is one thing he can do from home: follow a link (a GitHub page in
// a new tab, or a chat in ox), post Do to the server, or start a Drover chat
// about the ask Talk names.
type Action struct {
	Label  string `json:"label"`
	URL    string `json:"url,omitempty"`
	NewTab bool   `json:"newTab,omitempty"`
	Do     string `json:"do,omitempty"`   // asks.DoSnooze or asks.DoDrop
	Why    bool   `json:"why,omitempty"`  // asks for an optional reason first
	Talk   string `json:"talk,omitempty"` // the ask a new chat is about
}

// Running is a thread or chat at work.
type Running struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Status  string   `json:"status"`
	Quiet   bool     `json:"quiet,omitempty"` // its turn went silent
	Actions []Action `json:"actions"`
}

// Done is a thread that finished today, a chat closed today, or an ask a
// merged or closed PR settled. ID is the ask's id for a settled ask, so
// Clear can drop it.
type Done struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Status  string   `json:"status,omitempty"`
	Actions []Action `json:"actions"`
}

// Chip colours, as CSS classes.
const (
	toneLavender = "lavender"
	tonePeach    = "peach"
	toneSky      = "sky"
	toneMint     = "mint"
	toneRose     = "rose"
	toneGrey     = "grey"
)

var tones = map[string]string{
	"Send": tonePeach, "Call": toneLavender, "Fact": toneLavender, "Ask": toneLavender,
	"Delete": toneRose, "Merge": toneMint, "Review": toneSky, "Memory": toneGrey, "Recap": toneGrey,
}

// statusMax keeps a running thread's status to a line or two.
const statusMax = 120

// BuildHome lays out the queue: the top ask alone, the rest one line each,
// running threads, and what finished today.
//
// Chats sit in the same sections by whose move it is: a permission card
// first of all (Drover's turn waits on it), a chat waiting on his reply
// after the asks, a chat at work with the running threads, and a closed one
// in Done today. A desktop thread he continued in ox shows only as its
// chat: its ask, its running row and its Done row all give way.
func BuildHome(in Inputs, now time.Time) Home {
	ix := index(in)
	var h Home
	var cards, replies []Item
	var working []Running
	var closed []Done
	for _, c := range in.Chats {
		switch {
		case c.Queued != "":
			working = append(working, Running{ID: chatPrefix + c.ID, Title: c.Title, Status: "Your reply goes when it finishes", Actions: openChat(c.Meta)})
		case c.State == drover.StatePermit:
			cards = append(cards, chatItem(c, now))
		case c.State == drover.StateYours:
			replies = append(replies, chatItem(c, now))
		case c.State == drover.StateWorking:
			working = append(working, Running{ID: chatPrefix + c.ID, Title: c.Title, Status: clip(c.Status, statusMax), Actions: openChat(c.Meta)})
		case c.State == drover.StateClosed:
			closed = append(closed, Done{ID: chatPrefix + c.ID, Title: c.Title, Status: "chat closed", Actions: openChat(c.Meta)})
		}
	}
	items := cards
	for _, a := range in.Queue.Waiting {
		if ix.forked[a.Thread] {
			continue
		}
		items = append(items, ix.item(a, now))
	}
	items = append(items, replies...)
	for i, it := range items {
		if i == 0 {
			h.Top = &it
			continue
		}
		h.Also = append(h.Also, it)
	}
	threads := ix.unforked(in.Threads)
	h.Running = append(working, running(threads)...)
	h.Done = append(append(ix.resolved(in.Queue.Resolved), closed...), doneToday(threads, now)...)
	var names []string
	for _, d := range h.Done {
		names = append(names, d.Title)
	}
	h.DoneNames = strings.Join(names, ", ")
	h.Problems = in.Problems
	return h
}

type lookup struct {
	stops   []stops.Stop
	prs     map[string]asks.PR
	named   map[string]asks.PRStatus
	reviews map[string]Review
	threads map[string]Thread
	forked  map[string]bool // threads continued as chats
	drover  bool
}

func index(in Inputs) lookup {
	ix := lookup{stops: in.Stops, prs: map[string]asks.PR{}, named: in.Named, reviews: map[string]Review{}, threads: map[string]Thread{},
		forked: map[string]bool{}, drover: in.Drover}
	for _, c := range in.Chats {
		if c.Thread != "" {
			ix.forked[c.Thread] = true
		}
	}
	for _, p := range in.PRs {
		ix.prs[p.Ref()] = p
	}
	for _, r := range in.Reviews {
		ix.reviews[r.Ref] = r
	}
	for _, t := range in.Threads {
		ix.threads[t.ID] = t
	}
	return ix
}

// unforked leaves out the threads he continued as chats: the chat stands in
// for each.
func (ix lookup) unforked(threads []Thread) []Thread {
	var out []Thread
	for _, t := range threads {
		if !ix.forked[t.ID] {
			out = append(out, t)
		}
	}
	return out
}

// chatItem is a chat waiting on him: a permission card, or his reply.
func chatItem(c drover.Summary, now time.Time) Item {
	it := Item{ID: chatPrefix + c.ID, Waited: waited(now.Sub(c.Updated)), Since: c.Updated, Actions: openChat(c.Meta)}
	switch {
	case c.State == drover.StatePermit:
		it.Kind, it.Tone, it.Text, it.Where = "Allow", tonePeach, sentence(c.Card), c.Title
	case c.Failed:
		it.Kind, it.Tone, it.Text, it.Where = "Chat", toneLavender, c.Title, "Drover hit a problem"
	case c.Status == "Not started" || c.Status == "New chat":
		it.Kind, it.Tone, it.Text, it.Where = "Chat", toneLavender, c.Title, "not started"
	default:
		it.Kind, it.Tone, it.Text, it.Where = "Chat", toneLavender, c.Title, "Drover answered"
	}
	if c.State != drover.StatePermit && c.Status != "" {
		it.Peek = append(it.Peek, Line{Text: c.Status})
	}
	return it
}

// chatPrefix marks a chat's id on home, apart from the asks'.
const chatPrefix = "chat:"

// chatPath is a Drover chat's page on this server.
var chatPath = regexp.MustCompile(`^/chats/[a-z0-9-]{1,64}$`)

// openChat opens a chat's page, or the thread's page for a chat that
// continues one: every chat row's one action.
func openChat(m drover.Meta) []Action {
	if u := threadURL(m.Thread); u != "" {
		return []Action{{Label: labelOpen, URL: u}}
	}
	return []Action{{Label: labelOpen, URL: "/chats/" + m.ID}}
}

func (ix lookup) item(a asks.Ask, now time.Time) Item {
	it := Item{ID: a.ID, Where: a.Where, Stale: a.Stale, Waited: waited(now.Sub(a.Since)), Since: a.Since, Thread: a.Thread}
	if isWeb(a.Link) {
		it.Link = a.Link
	}
	switch a.Kind {
	case asks.KindQuestion:
		it.Kind, it.Text = "Ask", a.What
		if kind := stops.KindOf(a.What, ix.stops); kind != "" {
			_, rest, _ := strings.Cut(a.What, ":")
			it.Kind, it.Text = kind, rest
		}
		it.Text = sentence(it.Text)
		if it.Kind == "Send" {
			it.Text, it.Quote = splitQuote(it.Text)
		}
		if a.Settled != "" {
			it.Peek = append(it.Peek, Line{Text: a.Settled})
		}
		for _, p := range ix.threads[a.Thread].PRs {
			it.Peek = append(it.Peek, ix.prLine(p.Ref, p.URL))
		}
	case asks.KindReview:
		ref := strings.TrimPrefix(a.ID, "review:")
		r := ix.reviews[ref]
		it.Kind, it.Text, it.Where = "Review", r.Title, repoOf(ref)
		if it.Text == "" {
			it.Text = "A " + repoOf(ref) + " PR"
		}
		if r.Why != "" {
			it.Peek = append(it.Peek, Line{Text: sentence(r.Why)})
		}
		if r.Author != "" {
			it.Peek = append(it.Peek, Line{Text: "By " + strings.TrimPrefix(r.Author, "app/")})
		}
		it.Peek = append(it.Peek, ix.prLine(ref, it.Link))
	case asks.KindMerge:
		ref := strings.TrimPrefix(a.ID, "merge:")
		it.Kind, it.Text = "Merge", ix.prs[ref].Title
		if it.Text == "" {
			it.Text = strings.TrimPrefix(a.What, "Merge "+ref+": ")
		}
		it.Peek = append(it.Peek, ix.prLine(ref, it.Link))
	case asks.KindMemory:
		it.Kind, it.Text = "Memory", "The memory check left suggestions"
		it.Peek = append(it.Peek, Line{Text: count(a.What)})
	case asks.KindRecap:
		it.Kind, it.Text = "Recap", "The weekly recap is due"
		it.Peek = append(it.Peek, Line{Text: count(a.What)})
	default:
		it.Kind, it.Text = sentence(string(a.Kind)), sentence(a.What)
	}
	it.Tone = tones[it.Kind]
	if it.Tone == "" {
		it.Tone = toneGrey
	}
	it.Actions = ix.actions(a, it)
	return it
}

// prLine is a PR's ref and state in words, linked to GitHub.
func (ix lookup) prLine(ref, url string) Line {
	text := ref
	p, ok := ix.prs[ref]
	if ok {
		if s := prState(p); s != "" {
			text += ": " + s
		}
		if url == "" {
			url = p.URL
		}
	}
	if !isWeb(url) {
		url = ""
	}
	return Line{Text: text, URL: url}
}

func prState(p asks.PR) string {
	var parts []string
	if p.Draft {
		parts = append(parts, "draft")
	}
	switch p.Checks {
	case asks.ChecksPassing:
		parts = append(parts, "CI passing")
	case asks.ChecksFailing:
		parts = append(parts, "CI failing")
	case asks.ChecksPending:
		parts = append(parts, "CI running")
	}
	switch p.Review {
	case "APPROVED":
		parts = append(parts, "approved")
	case "CHANGES_REQUESTED":
		parts = append(parts, "changes requested")
	case "REVIEW_REQUIRED":
		parts = append(parts, "waiting on review")
	}
	if p.Mergeable == "CONFLICTING" {
		parts = append(parts, "merge conflict")
	}
	return strings.Join(parts, ", ")
}

// Action labels. Open is every item's main action: the conversation it
// comes from, or a new Drover chat about it.
const (
	labelOpen    = "Open"
	labelGitHub  = "Open on GitHub"
	labelSnooze  = "Snooze for a day"
	labelNotNeed = "Not needed"
	labelClear   = "Clear"
)

// actions is what he can do about an ask, the main one first: Open, then
// its PR, or put it away for a day or for good.
func (ix lookup) actions(a asks.Ask, it Item) []Action {
	acts := ix.open(a.Thread, it.ID)
	snooze := Action{Label: labelSnooze, Do: asks.DoSnooze}
	drop := Action{Label: labelNotNeed, Do: asks.DoDrop, Why: true}
	switch a.Kind {
	case asks.KindQuestion:
		acts = append(acts, drop, snooze)
	case asks.KindReview:
		acts = append(acts, gitHub(it.Link)...)
		acts = append(acts, snooze, drop)
	case asks.KindMerge, asks.KindFix:
		acts = append(acts, gitHub(it.Link)...)
		if len(acts) == 0 {
			acts = append(acts, snooze)
		}
	default:
		acts = append(acts, snooze)
	}
	return acts
}

// open is an ask's Open: the conversation it comes from, or, for one with
// none (a review, the memory check, a PR to merge), a new Drover chat about
// it while chats run here.
func (ix lookup) open(thread, id string) []Action {
	if u := threadURL(thread); u != "" {
		return []Action{{Label: labelOpen, URL: u}}
	}
	if ix.drover {
		return []Action{{Label: labelOpen, Talk: id}}
	}
	return nil
}

func gitHub(url string) []Action {
	if !isWeb(url) {
		return nil
	}
	return []Action{{Label: labelGitHub, URL: url, NewTab: true}}
}

// threadActions opens a thread, and each of its PRs on GitHub.
func threadActions(t Thread) []Action {
	var acts []Action
	if u := threadURL(t.ID); u != "" {
		acts = append(acts, Action{Label: labelOpen, URL: u})
	}
	for _, p := range t.PRs {
		if isWeb(p.URL) {
			acts = append(acts, Action{Label: p.Ref, URL: p.URL, NewTab: true})
		}
	}
	return acts
}

// resolved lists asks a merged or closed PR settled, as Done rows: the
// thread, the PRs that settled it, and Clear to drop it.
func (ix lookup) resolved(settled []asks.Ask) []Done {
	var out []Done
	for _, a := range settled {
		if ix.forked[a.Thread] {
			continue
		}
		title := a.Where
		if title == "" {
			title = sentence(a.What)
		}
		var acts []Action
		if u := threadURL(a.Thread); u != "" {
			acts = append(acts, Action{Label: labelOpen, URL: u})
		}
		refs := asks.NamedPRs(a.What)
		if a.Kind == asks.KindReview {
			refs = asks.NamedPRs(a.Link)
		}
		for _, r := range refs {
			if u := ix.prURL(r.Short(), a.Thread); u != "" {
				acts = append(acts, Action{Label: r.Short(), URL: u, NewTab: true})
			}
		}
		acts = append(acts, Action{Label: labelClear, Do: asks.DoDrop})
		out = append(out, Done{ID: a.ID, Title: title, Status: "resolved: " + a.Resolved, Actions: acts})
	}
	return out
}

// prURL finds a PR's GitHub page: the named PR's own, an open PR's, or the
// thread's link to it.
func (ix lookup) prURL(ref, thread string) string {
	if s, ok := ix.named[ref]; ok && isWeb(s.URL) {
		return s.URL
	}
	if p, ok := ix.prs[ref]; ok && isWeb(p.URL) {
		return p.URL
	}
	for _, p := range ix.threads[thread].PRs {
		if p.Ref == ref && isWeb(p.URL) {
			return p.URL
		}
	}
	return ""
}

// running lists threads at work, most recent first, then any whose turn went
// silent.
func running(threads []Thread) []Running {
	var working, quiet []Running
	for _, t := range threads {
		switch t.State {
		case desktop.StateWorking:
			status := clip(t.Recap, statusMax)
			if status == "" {
				status = "working on it"
			}
			working = append(working, Running{ID: t.ID, Title: t.Title, Status: status, Actions: threadActions(t)})
		case desktop.StateStuck:
			quiet = append(quiet, Running{ID: t.ID, Title: t.Title, Status: "went quiet mid-turn", Quiet: true, Actions: threadActions(t)})
		}
	}
	return append(working, quiet...)
}

// doneToday lists threads that finished today, most recent first. A thread
// with its PR in review counts: its part is done.
func doneToday(threads []Thread, now time.Time) []Done {
	y, m, d := now.Date()
	start := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	var today []Thread
	for _, t := range threads {
		if (t.State == desktop.StateDone || t.State == desktop.StateInReview) && !t.LastActive.Before(start) {
			today = append(today, t)
		}
	}
	sort.SliceStable(today, func(i, j int) bool { return today[i].LastActive.After(today[j].LastActive) })
	var out []Done
	for _, t := range today {
		status := clip(t.Recap, statusMax)
		if t.State == desktop.StateInReview {
			status = "in review"
		}
		out = append(out, Done{ID: "done:" + t.ID, Title: t.Title, Status: status, Actions: threadActions(t)})
	}
	return out
}

// quoted is a passage in double quotes, long enough to be the text to send.
var quoted = regexp.MustCompile(`“([^”]{20,})”|"([^"]{20,})"`)

// splitQuote pulls the text a Send ask would post out of the question, so
// the card can show it apart: `Post "Release 48 is live…" in #releases?`
// becomes "Post the text below in #releases?" and the passage.
func splitQuote(q string) (text, quote string) {
	m := quoted.FindStringSubmatchIndex(q)
	if m == nil {
		return q, ""
	}
	if m[2] >= 0 {
		quote = q[m[2]:m[3]]
	} else {
		quote = q[m[4]:m[5]]
	}
	return strings.TrimSpace(q[:m[0]] + "the text below" + q[m[1]:]), strings.TrimSpace(quote)
}

// count is the figure an ask's text carries, without the slash command:
// "Memory: 37 suggestions (/memory-check)" gives "37 suggestions".
func count(what string) string {
	_, rest, ok := strings.Cut(what, ": ")
	if !ok {
		rest = what
	}
	rest, _, _ = strings.Cut(rest, " (")
	return strings.TrimSpace(rest)
}

func waited(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "Asked just now"
	case d < time.Hour:
		return "Waiting " + units(int(d.Minutes()), "minute")
	case d < 48*time.Hour:
		return "Waiting " + units(int(d.Hours()), "hour")
	}
	return "Waiting " + units(int(d.Hours()/24), "day")
}

func units(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

// sentence trims s and capitalises its first letter.
func sentence(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	return string(unicode.ToUpper(r)) + s[n:]
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n-1])) + "…"
}

// repoOf is "backend" for "backend#7155".
func repoOf(ref string) string {
	repo, _, _ := strings.Cut(ref, "#")
	return repo
}

// isWeb keeps links to https pages; a thread id or anything else isn't one.
func isWeb(u string) bool { return strings.HasPrefix(u, "https://") }

// threadID is a desktop thread's id.
var threadID = regexp.MustCompile(`^local_[A-Za-z0-9-]{1,64}$`)

// threadPath is where a desktop thread opens: its page in ox.
const threadPath = "/thread/"

// threadURL is a desktop thread's page in ox, or "" for anything that isn't
// a thread id. Every link to a thread goes through it: nothing in ox sends
// him to the desktop app.
func threadURL(id string) string {
	if !threadID.MatchString(id) {
		return ""
	}
	return threadPath + id
}

// isLink says whether a URL is one home links to: an https page, a chat's
// or a thread's page on this server, or home with an item open.
func isLink(u string) bool {
	if isWeb(u) || chatPath.MatchString(u) || homeAtPath.MatchString(u) {
		return true
	}
	id, ok := strings.CutPrefix(u, threadPath)
	return ok && threadID.MatchString(id)
}

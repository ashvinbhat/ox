package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ashvinbhat/ox/internal/asks"
	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/desktop"
	"github.com/ashvinbhat/ox/internal/ghreview"
	"github.com/ashvinbhat/ox/internal/jobs"
	"github.com/ashvinbhat/ox/internal/memcheck"
	"github.com/ashvinbhat/ox/internal/needs"
	"github.com/ashvinbhat/ox/internal/park"
	"github.com/ashvinbhat/ox/internal/tracks"
)

var (
	asksJSON    bool
	asksOffline bool
	asksIfDue   bool
	asksReason  string
)

// PR state costs a gh call per PR. The ox-brief hook and the board refresh it
// in the background, so the brief reads a cache and never waits on GitHub.
// Ten minutes keeps a merged PR from lingering as an ask.
const prsEvery = 10 * time.Minute

var asksCmd = &cobra.Command{
	Use:   "asks",
	Short: "Everything waiting on you, ranked, and the PR fixes threads can make",
	Long: `One queue of what only you can do, in this order: questions from threads,
review asks, your PRs ready to merge, memory suggestions, a due recap. Oldest
first within each. A thread question older than 3 days is marked "still
needed?".

Below it: PR problems a thread can fix on its own (merge conflicts, CI its
change broke, small requested changes). Threads ask you before any big,
design or breaking change.

PR state comes from GitHub, cached in ~/.ox/asks/ and refreshed when older
than an hour (the ox-brief hook does it in the background). The brief shows
the top three.`,
	Args:         cobra.NoArgs,
	SilenceUsage: true,
	RunE:         runAsks,
}

var asksDropCmd = &cobra.Command{
	Use:          "drop <id>...",
	Short:        "Dismiss asks until they change (ids from --json)",
	Args:         cobra.MinimumNArgs(1),
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg := requireConfig()
		args, err := cardAsks(cfg.Home, args, func(id string, now time.Time) error {
			why := "you dropped it"
			if asksReason != "" {
				why += ": " + asksReason
			}
			_, err := cards.Dismiss(cfg.Home, id, why, now)
			return err
		})
		if err != nil {
			return err
		}
		if err := asks.Act(cfg.Home, asks.DoDrop, args, asksReason, time.Now()); err != nil {
			return err
		}
		fmt.Printf("Dismissed %d. Each comes back if it changes.\n", len(args))
		return nil
	},
}

var asksSnoozeCmd = &cobra.Command{
	Use:          "snooze <id>...",
	Short:        "Snooze asks for a day, or until they change (ids from --json)",
	Args:         cobra.MinimumNArgs(1),
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg := requireConfig()
		args, err := cardAsks(cfg.Home, args, func(id string, now time.Time) error {
			_, err := cards.Snooze(cfg.Home, id, now.Add(cards.SnoozeFor), now)
			return err
		})
		if err != nil {
			return err
		}
		if err := asks.Act(cfg.Home, asks.DoSnooze, args, "", time.Now()); err != nil {
			return err
		}
		fmt.Printf("Snoozed %d for a day.\n", len(args))
		return nil
	},
}

var asksRefreshCmd = &cobra.Command{
	Use:          "refresh",
	Short:        "Fetch your PRs' review, merge and CI state into the cache",
	Args:         cobra.NoArgs,
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg := requireConfig()
		refresh := func() error {
			_, _, err := refreshPRs(cfg.Home)
			return err
		}
		if asksIfDue {
			// Every open board asks at once; the job's lock lets one fetch through.
			_, err := jobs.Run(cfg.Home, jobPRs, prsEvery, prsLimit, refresh)
			return err
		}
		err := refresh()
		jobs.Note(cfg.Home, jobPRs, err)
		return err
	},
}

// cardAsks applies do to the ids that name a card a thread or Drover
// raised (c12), and returns the rest: asks, which their cards follow.
func cardAsks(oxHome string, ids []string, do func(id string, now time.Time) error) ([]string, error) {
	var rest []string
	now := time.Now()
	for _, id := range ids {
		if !cards.ValidID(id) {
			rest = append(rest, id)
			continue
		}
		if err := do(id, now); err != nil {
			return nil, fmt.Errorf("%s: %w", id, err)
		}
	}
	return rest, nil
}

func runAsks(cmd *cobra.Command, args []string) error {
	cfg := requireConfig()
	now := time.Now()
	ts, _ := tracks.Load(cfg.Home)
	sessions, err := desktop.List(desktop.DefaultDir(), false)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: read desktop threads: %v\n", err)
	}
	parked, _ := park.Load(cfg.Home)
	q, _ := collectAsks(cfg.Home, threadsFrom(sessions, ts, parked, now), reviewsToDo(cfg.Home), ts, now, !asksOffline)
	if asksJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(q)
	}
	renderAsks(os.Stdout, q, now)
	return nil
}

// collectAsks builds the queue. With fetch, PR state older than prsEvery is
// fetched from GitHub first; without it the cache is used as it is. What
// waits on him is the one needs list (needs.Of), returned too for its
// quiet rows.
func collectAsks(oxHome string, threads []nowThread, reviews []ghreview.QueueItem, ts []tracks.Track, now time.Time, fetch bool) (asks.Queue, needs.List) {
	in := asks.Inputs{}
	for _, t := range threads {
		at := asks.Thread{ID: t.SessionID, Title: t.Title, Since: t.LastActive, PRs: t.PRs, Track: t.Track}
		if t.State == desktop.StateNeedsYou {
			at.Ask = askOrRecap(t)
		}
		in.Threads = append(in.Threads, at)
	}
	// Review asks have no thread; they belong to the track that claims reviews.
	reviewTrack := ""
	if tr := tracks.Of(ts, "review"); tr != nil {
		reviewTrack = tr.Label()
	}
	for _, r := range reviews {
		in.Reviews = append(in.Reviews, asks.Review{Ref: r.Ref, URL: r.URL, From: asker(r), Why: r.Why, Track: reviewTrack,
			ReReview: r.Status == ghreview.QueueReReview, Since: r.Since})
	}
	in.PRs, in.PRsAt, _ = asks.LoadPRs(oxHome)
	in.Merged = asks.LoadMerged(oxHome)
	in.Named = asks.LoadNamed(oxHome)
	if fetch && now.Sub(in.PRsAt) >= prsEvery {
		prs, at, err := refreshPRs(oxHome)
		jobs.Note(oxHome, jobPRs, err)
		if err == nil {
			in.PRs, in.PRsAt, in.Merged, in.Named = prs, at, asks.LoadMerged(oxHome), asks.LoadNamed(oxHome)
		}
	}
	if r, err := memcheck.Pending(oxHome); err == nil {
		in.MemorySuggestions, in.MemoryAt = len(r.Suggestions), r.At
	}
	if st, err := journalStatus(oxHome, now); err == nil {
		in.RecapDue, in.DecisionsWeek = st.RecapDue, st.DecisionsWeek
	}
	dropped, _ := asks.LoadDropped(oxHome)
	in.Snoozed, _ = asks.LoadSnoozed(oxHome)
	q := asks.Build(in, dropped, now)
	// Every ask he can answer is a card; what waits on him is the cards.
	syncCards(oxHome, q, in, threads, dropped, now)
	_, snoozed, all := waitingCards(oxHome, threads, ts, now)
	tracksOf := map[string]string{}
	for _, t := range threads {
		tracksOf[t.SessionID] = t.Track
	}
	l := needs.Of(all, permitChats(oxHome), waitingThreads(threads, q.Aside, forkedThreads(oxHome)), now)
	return onCards(q, l, snoozed, tracksOf), l
}

// asker is who asked for the review, from the ledger's "asked by <name> (…)",
// or the PR author when nobody's name is on the ask.
func asker(r ghreview.QueueItem) string {
	who, ok := strings.CutPrefix(r.Why, "asked again by ")
	if !ok {
		who, ok = strings.CutPrefix(r.Why, "asked by ")
	}
	if !ok {
		return r.Author
	}
	who, _, _ = strings.Cut(who, " (")
	return who
}

func refreshPRs(oxHome string) ([]asks.PR, time.Time, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	now := time.Now()
	prs, err := asks.FetchPRs(ctx, now)
	if err != nil {
		return nil, time.Time{}, err
	}
	merged, err := asks.FetchMerged(ctx, now)
	if err != nil {
		return nil, time.Time{}, err
	}
	// PRs a question or review names that aren't Ashvin's own (a teammate's,
	// a bot's) are fetched one by one, so a merge settles the ask either way.
	texts, repos := namedSources(oxHome, prs, now)
	named := keepNamed(asks.LoadNamed(oxHome), texts)
	in := asks.Inputs{PRs: prs, Merged: merged.At, Named: named}
	for ref, st := range asks.FetchNamed(ctx, asks.ToFetch(texts, repos, in)) {
		named[ref] = st
	}
	return prs, now, asks.SavePRs(oxHome, prs, merged, named, now)
}

// namedSources is the text of every open question and review ask, where the
// PRs they name are found, and the repos a bare "repo#n" can mean: the ones
// in ox.yaml, the open PRs and the threads' own PRs.
func namedSources(oxHome string, prs []asks.PR, now time.Time) (texts []string, repos map[string]string) {
	repos = map[string]string{}
	add := func(full string) {
		if _, name, ok := strings.Cut(full, "/"); ok && name != "" {
			if _, seen := repos[name]; !seen {
				repos[name] = full
			}
		}
	}
	if cfg != nil {
		for _, rc := range cfg.Repos {
			if rc != nil {
				add(asks.RepoOf(rc.URL))
			}
		}
	}
	for _, p := range prs {
		add(p.Repo)
	}
	sessions, _ := desktop.List(desktop.DefaultDir(), false)
	for _, s := range sessions {
		for _, p := range s.PRs {
			add(p.Repo)
		}
	}
	for _, t := range threadsFrom(sessions, nil, nil, now) {
		if t.State == desktop.StateNeedsYou {
			texts = append(texts, askOrRecap(t))
		}
	}
	for _, r := range reviewsToDo(oxHome) {
		texts = append(texts, r.URL+" "+r.Ref)
	}
	// A raised card on a PR is withdrawn once the PR merges or closes.
	all, _ := cards.Load(oxHome)
	for _, c := range all {
		if ref, ok := strings.CutPrefix(c.Goal, "pr:"); ok && c.State == cards.Open && c.Raised() {
			texts = append(texts, c.Link+" "+ref)
		}
	}
	return texts, repos
}

// keepNamed keeps the cached state of PRs still named somewhere, so the
// cache doesn't grow with every PR a thread ever mentioned.
func keepNamed(named map[string]asks.PRStatus, texts []string) map[string]asks.PRStatus {
	still := map[string]bool{}
	for _, t := range texts {
		for _, r := range asks.NamedPRs(t) {
			still[r.Short()] = true
		}
	}
	out := map[string]asks.PRStatus{}
	for ref, st := range named {
		if still[ref] {
			out[ref] = st
		}
	}
	return out
}

func renderAsks(w io.Writer, q asks.Queue, now time.Time) {
	prsAge := "never fetched"
	switch age := now.Sub(q.PRsAt); {
	case q.PRsAt.IsZero():
	case age < time.Minute:
		prsAge = "just fetched"
	default:
		prsAge = "from " + shortAge(age) + " ago"
	}
	if len(q.Waiting) == 0 {
		fmt.Fprintf(w, "Waiting on you: nothing. (PR state %s)\n", prsAge)
	} else {
		fmt.Fprintf(w, "Waiting on you (%d) · PR state %s\n", len(q.Waiting), prsAge)
		for _, a := range q.Waiting {
			line := a.What
			if a.Kind == asks.KindQuestion {
				line = clip(a.Where, 40) + ": " + a.What
			}
			switch {
			case a.Settled != "":
				line += " (" + a.Settled + "; still needed?)"
			case a.Stale:
				line += " (still needed?)"
			}
			fmt.Fprintf(w, "  %-8s %4s  %-4s %s\n", a.Kind, shortAge(now.Sub(a.Since)), minutes(a.Minutes), clip(line, 100))
			if a.Kind == asks.KindMerge && a.Where != "" {
				fmt.Fprintf(w, "  %-19s → %s\n", "", clip(a.Where, 60))
			}
		}
	}
	if len(q.Fixes) > 0 {
		fmt.Fprintf(w, "\nThreads can fix (%d): conflicts, CI their change broke, small review fixes.\nBig, design or breaking changes go to you first.\n", len(q.Fixes))
		for _, a := range q.Fixes {
			where := "no thread"
			if a.Where != "" {
				where = clip(a.Where, 50)
			}
			fmt.Fprintf(w, "  %-48s → %s\n", clip(a.What, 48), where)
		}
	}
	if len(q.Resolved) > 0 {
		fmt.Fprintf(w, "\nResolved (%d): every PR the ask names merged or closed.\n", len(q.Resolved))
		for _, a := range q.Resolved {
			where := a.Where
			if where == "" {
				where = string(a.Kind)
			}
			fmt.Fprintf(w, "  %-48s resolved: %s\n", clip(where, 48), a.Resolved)
		}
	}
	if q.Dropped > 0 {
		fmt.Fprintf(w, "\n%d dropped.", q.Dropped)
	} else {
		fmt.Fprintln(w)
	}
	fmt.Fprintln(w, "Each is a card: answer it on Today or with `ox card answer`. `ox asks snooze <id>` hides one for a day, `ox asks drop <id>` until it changes (ids in --json).")
}

// briefAsks is the brief's part: the top three asks, the count of the rest,
// and the PR fixes left to threads.
func briefAsks(q asks.Queue, now time.Time) string {
	var b []byte
	if len(q.Waiting) == 0 {
		b = append(b, "Waiting on you: nothing.\n"...)
	} else {
		b = fmt.Appendf(b, "Waiting on you (%d):\n", len(q.Waiting))
		for i, a := range q.Waiting {
			if i == 3 {
				b = fmt.Appendf(b, "+%d more: `ox asks`\n", len(q.Waiting)-3)
				break
			}
			b = fmt.Appendf(b, "- %s\n", briefAsk(a, now))
		}
	}
	if len(q.Fixes) > 0 {
		var what []string
		for i, a := range q.Fixes {
			if i == 3 {
				what = append(what, fmt.Sprintf("+%d", len(q.Fixes)-3))
				break
			}
			what = append(what, a.What)
		}
		b = fmt.Appendf(b, "Threads can fix (%d): %s\n", len(q.Fixes), strings.Join(what, "; "))
	}
	return string(b)
}

func briefAsk(a asks.Ask, now time.Time) string {
	age := shortAge(now.Sub(a.Since))
	switch a.Kind {
	case asks.KindQuestion:
		s := fmt.Sprintf("%s: %s (%s", clip(a.Where, 48), clip(a.What, 80), age)
		switch {
		case a.Settled != "":
			s += ", " + a.Settled + "; still needed?"
		case a.Stale:
			s += ", still needed?"
		}
		return s + ")"
	case asks.KindMemory, asks.KindRecap:
		return a.What
	default:
		return fmt.Sprintf("%s (%s, %s)", clip(a.What, 80), minutes(a.Minutes), age)
	}
}

func minutes(m int) string {
	if m == 0 {
		return ""
	}
	return fmt.Sprintf("~%dm", m)
}

func init() {
	asksCmd.Flags().BoolVar(&asksJSON, "json", false, "Machine-readable output, with ask ids")
	asksCmd.Flags().BoolVar(&asksOffline, "offline", false, "Use cached PR state; don't call GitHub")
	asksDropCmd.Flags().StringVar(&asksReason, "reason", "", "Why it's not needed, kept in ~/.ox/logs/asks.jsonl")
	asksRefreshCmd.Flags().BoolVar(&asksIfDue, "if-due", false, "Skip unless PR state is 10 minutes old (the board and hook use this)")
	asksCmd.AddCommand(asksDropCmd, asksSnoozeCmd, asksRefreshCmd)
	rootCmd.AddCommand(asksCmd)
}

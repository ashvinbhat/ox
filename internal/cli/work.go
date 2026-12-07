package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ashvinbhat/ox/internal/asks"
	"github.com/ashvinbhat/ox/internal/crew"
	"github.com/ashvinbhat/ox/internal/desktop"
	"github.com/ashvinbhat/ox/internal/drover"
	"github.com/ashvinbhat/ox/internal/jobs"
	"github.com/ashvinbhat/ox/internal/tracks"
	"github.com/ashvinbhat/ox/internal/work"
	"github.com/ashvinbhat/ox/internal/yokecli"
)

const (
	jobTickets = "tickets"
	jobWork    = "work"
)

// Tickets change in Notion a few times a day; work follows the PR state the
// hook refreshes every 10 minutes.
const (
	ticketsEvery = time.Hour
	workEvery    = 10 * time.Minute
	ticketsLimit = 2 * time.Minute
	workLimit    = 2 * time.Minute
)

var (
	workIfDue  bool
	workDryRun bool
)

var workCmd = &cobra.Command{
	Use:   "work",
	Short: "The yoke tasks ox keeps for your tickets and threads",
}

var workRefreshCmd = &cobra.Command{
	Use:   "refresh",
	Short: "Sync tickets from Notion and keep a task for every thread with a PR",
	Long: `Runs yoke sync, which brings in your current-sprint Notion tickets, then
keeps a yoke task for every desktop thread with a PR. The task is found by
the thread's key and its PRs' keys, created under the ticket a PR names,
started while a PR is open, and done once its PRs merged.

The hook runs it with --if-due: tickets hourly, work every 10 minutes. Every
yoke command it runs is logged to ~/.ox/logs/work.log. --dry-run runs
yoke sync --dry-run, prints the work commands and changes nothing.

A Drover chat or a crew run has no Notion token: ox keeps every secrets.env
name out of them. There the ticket sync is skipped, never counted as a
failure, and the work is still kept.`,
	Args:         cobra.NoArgs,
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg := requireConfig()
		r := refresher{
			home:    cfg.Home,
			noToken: noNotionToken(cfg.Home, os.LookupEnv),
			sync:    yokecli.Sync,
			keep:    func() error { return keepWork(cfg.Home) },
			out:     cmd.OutOrStdout(),
			errOut:  cmd.ErrOrStderr(),
		}
		switch {
		case workDryRun:
			return r.dryRun()
		case workIfDue:
			return r.ifDue(time.Now())
		}
		return r.now()
	},
}

// notionTokenEnv is the variable yoke's config reads its Notion token from.
const notionTokenEnv = "NOTION_TOKEN"

// noTicketsSaid is what a refresh says, and logs once a day, when this
// session can't sync tickets.
const noTicketsSaid = "yoke sync skipped: this session has no Notion token (Drover chat or crew run)"

// noNotionToken reports a session ox started without the Notion token on
// purpose: a Drover chat, a crew run, or any process whose environment lost
// the token secrets.env names. yoke would send its config's placeholder and
// fail with "API token is invalid", a token that's fine everywhere else.
// Only the names in secrets.env are read.
func noNotionToken(oxHome string, lookup func(string) (string, bool)) bool {
	for _, marker := range []string{drover.ChatEnv, crew.RunEnv} {
		if v, ok := lookup(marker); ok && v != "" {
			return true
		}
	}
	secrets, err := crew.ReadSecrets(filepath.Join(oxHome, "secrets.env"))
	if err != nil {
		return false
	}
	if _, named := secrets[notionTokenEnv]; !named {
		return false
	}
	token, ok := lookup(notionTokenEnv)
	return !ok || token == ""
}

// refresher is one `ox work refresh`: the ticket sync, then the work kept.
type refresher struct {
	home    string
	noToken bool // this session can't sync tickets: noNotionToken
	sync    func() (string, error)
	keep    func() error
	out     io.Writer
	errOut  io.Writer
}

func (r refresher) tickets() error {
	out, err := r.sync()
	logWork(r.home, "yoke sync", out, err)
	return err
}

// ifDue is the hook's run: each half only when due. With no Notion token
// the ticket sync is skipped, recording no attempt and no failure, so the
// brief's "ox problem:" line stays for real failures; the work is kept.
func (r refresher) ifDue(now time.Time) error {
	var ticketsErr error
	if r.noToken {
		skippedTickets(r.home, now)
	} else {
		_, ticketsErr = jobs.Run(r.home, jobTickets, ticketsEvery, ticketsLimit, r.tickets)
	}
	_, workErr := jobs.Run(r.home, jobWork, workEvery, workLimit, r.keep)
	return errors.Join(ticketsErr, workErr)
}

// now is a refresh typed by hand: both halves at once, each outcome noted.
func (r refresher) now() error {
	var ticketsErr error
	if r.noToken {
		fmt.Fprintln(r.errOut, noTicketsHere)
	} else {
		ticketsErr = r.tickets()
		jobs.Note(r.home, jobTickets, ticketsErr)
	}
	workErr := r.keep()
	jobs.Note(r.home, jobWork, workErr)
	return errors.Join(ticketsErr, workErr)
}

// noTicketsHere is why a refresh by hand in such a session syncs no
// tickets, instead of yoke's "API token is invalid".
const noTicketsHere = "Tickets not synced: this session has no Notion token. ox keeps secrets.env out of Drover chats and crew runs; a desktop thread or ox serve syncs tickets hourly."

// dryRun reads Notion with yoke sync --dry-run and prints the work commands.
// It changes nothing.
func (r refresher) dryRun() error {
	var ticketsErr error
	if r.noToken {
		fmt.Fprintln(r.errOut, noTicketsHere)
	} else {
		out, err := yokecli.SyncDryRun()
		if out != "" {
			fmt.Fprintln(r.out, out)
		}
		ticketsErr = err
	}
	steps, err := planWork(r.home)
	for _, s := range steps {
		fmt.Fprintln(r.out, "yoke "+shellQuote(s))
	}
	return errors.Join(ticketsErr, err)
}

// skippedTickets logs the skip to work.log the first time each day: the hook
// runs every few minutes in a Drover chat, and one line says it.
func skippedTickets(oxHome string, now time.Time) {
	mark := filepath.Join(jobs.Dir(oxHome), jobTickets+".skipped")
	day := now.Format("2006-01-02")
	if b, err := os.ReadFile(mark); err == nil && strings.TrimSpace(string(b)) == day {
		return
	}
	if os.MkdirAll(jobs.Dir(oxHome), 0o755) != nil || os.WriteFile(mark, []byte(day+"\n"), 0o644) != nil {
		return
	}
	logWork(oxHome, noTicketsSaid, "", nil)
}

// keepWork runs the plan. A failed command doesn't stop the rest; the first
// failure is what the job reports.
func keepWork(oxHome string) error {
	steps, err := planWork(oxHome)
	if err != nil {
		return err
	}
	var errs []error
	for _, s := range steps {
		out, err := yokecli.Exec(s...)
		logWork(oxHome, "yoke "+shellQuote(s), out, err)
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// planWork reads threads, tasks and the PR cache and plans the yoke commands.
func planWork(oxHome string) ([][]string, error) {
	tasks, err := yokecli.List(true, "")
	if err != nil {
		return nil, err
	}
	sessions, err := desktop.List(desktop.DefaultDir(), true)
	if err != nil {
		return nil, fmt.Errorf("read desktop threads: %w", err)
	}
	ts, _ := tracks.Load(oxHome)
	open, _, _ := asks.LoadPRs(oxHome)
	return work.Plan(workThreads(sessions, ts, open, asks.LoadMerged(oxHome), asks.LoadTitles(oxHome)), workTasks(tasks)), nil
}

// workThreads turns threads with PRs into what work.Plan reads. A PR is
// Ashvin's when a thread opened it or GitHub lists it as his, and it belongs
// to one thread: the one that opened it, else the oldest one holding it. A
// thread pointed at another's PR doesn't take its work. The desktop app can
// lag on a PR's state and stops updating archived threads, so a PR is open
// only while GitHub lists it open, and merged once GitHub says so.
func workThreads(sessions []desktop.Session, ts []tracks.Track, open []asks.PR, merged map[string]time.Time, titles map[string]string) []work.Thread {
	isOpen := map[string]bool{}
	for _, p := range open {
		isOpen[p.Ref()] = true
	}
	owner := prOwners(sessions, func(p desktop.PR) bool {
		ref := prRef(p.Repo, p.Number)
		_, wasMerged := merged[ref]
		return !p.Dismissed && (p.Own || isOpen[ref] || wasMerged)
	})
	var threads []work.Thread
	for _, s := range sessions {
		th := work.Thread{ID: s.ID, Title: s.Title}
		if tr := sessionTrack(s, ts); tr != nil {
			th.Track = tr.Label()
		}
		for _, p := range s.PRs {
			wp := work.PR{Repo: p.Repo, Number: p.Number, Branch: p.Branch, URL: p.URL}
			ref := wp.Ref()
			if owner[ref] != s.ID {
				continue
			}
			wp.Title = titles[ref]
			_, wasMerged := merged[ref]
			switch {
			case wasMerged:
				wp.State, wp.Recent = work.Merged, true
			case p.State == "MERGED":
				wp.State = work.Merged
			case p.State == "CLOSED":
				wp.State = work.Closed
			case p.State == "OPEN" && isOpen[ref]:
				wp.State, wp.Recent = work.Open, true
			}
			th.PRs = append(th.PRs, wp)
		}
		if len(th.PRs) > 0 {
			threads = append(threads, th)
		}
	}
	return threads
}

// prOwners maps each PR mine accepts to the thread it belongs to.
func prOwners(sessions []desktop.Session, mine func(desktop.PR) bool) map[string]string {
	byAge := append([]desktop.Session(nil), sessions...)
	sort.SliceStable(byAge, func(i, j int) bool { return byAge[i].CreatedMs < byAge[j].CreatedMs })
	owner := map[string]string{}
	opened := map[string]bool{}
	for _, s := range byAge {
		for _, p := range s.PRs {
			ref := prRef(p.Repo, p.Number)
			if !mine(p) || opened[ref] {
				continue
			}
			if _, held := owner[ref]; !held || p.Own {
				owner[ref] = s.ID
				opened[ref] = p.Own
			}
		}
	}
	return owner
}

func workTasks(tasks []yokecli.Task) []work.Task {
	out := make([]work.Task, 0, len(tasks))
	for _, t := range tasks {
		out = append(out, work.Task{ID: t.ID, Seq: t.Seq, Title: t.Title, Status: t.Status, Keys: t.Keys})
	}
	return out
}

func logWork(oxHome, what, out string, err error) {
	dir := filepath.Join(oxHome, "logs")
	if os.MkdirAll(dir, 0o755) != nil {
		return
	}
	f, ferr := os.OpenFile(filepath.Join(dir, "work.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if ferr != nil {
		return
	}
	defer f.Close()
	line := time.Now().Format("2006-01-02 15:04") + " " + what
	if err != nil {
		line += " → error: " + firstLineOf(err.Error())
	} else if out != "" {
		line += " → " + firstLineOf(out)
	}
	fmt.Fprintln(f, line)
}

func firstLineOf(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}

func shellQuote(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		if a == "" || strings.ContainsAny(a, " \t'\"#:;$&|()<>*?") {
			out[i] = strconv.Quote(a)
		} else {
			out[i] = a
		}
	}
	return strings.Join(out, " ")
}

func init() {
	workRefreshCmd.Flags().BoolVar(&workIfDue, "if-due", false, "Run each part only when due: tickets hourly, work every 10 minutes (the hook uses this)")
	workRefreshCmd.Flags().BoolVar(&workDryRun, "dry-run", false, "Run yoke sync --dry-run and print the work commands; change nothing")
	workCmd.AddCommand(workRefreshCmd)
	rootCmd.AddCommand(workCmd)
}

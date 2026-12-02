package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/ashvinbhat/ox/internal/asks"
	"github.com/ashvinbhat/ox/internal/desktop"
	"github.com/ashvinbhat/ox/internal/jobs"
	"github.com/ashvinbhat/ox/internal/livepath"
	"github.com/ashvinbhat/ox/internal/park"
	"github.com/ashvinbhat/ox/internal/stops"
	"github.com/ashvinbhat/ox/internal/tracks"
	"github.com/ashvinbhat/ox/internal/web"
)

// AddrEnv overrides where ox serve listens.
const AddrEnv = "OX_ADDR"

var serveAllowRemote bool

var serveCmd = &cobra.Command{
	Use:   "serve",
	Short: "Home in a browser: what waits on you, what's running, what finished",
	Long: `A local web page with the your-move queue: the top ask on its own, every
other ask one line each (Space or a click peeks at its age, PR state and
actions), the threads at work, and what finished today. Every item has an
action: open its thread in the desktop app or its PR on GitHub, snooze it for
a day, or drop it as not needed (with Undo). An ask whose PRs merged or
closed moves to Done today as resolved.

It listens on ` + web.DefaultAddr + `; ` + AddrEnv + ` changes the address. An address other
machines can reach is refused unless --allow-remote: the page has no login.

PR state comes from the cache ` + "`ox asks`" + ` keeps. ox serve starts the same
refresh job when it's due, checks for changes every 20 seconds, and open
pages update on their own.`,
	Args:         cobra.NoArgs,
	SilenceUsage: true,
	RunE:         runServe,
}

func runServe(cmd *cobra.Command, args []string) error {
	cfg := requireConfig()
	addr := os.Getenv(AddrEnv)
	if addr == "" {
		addr = web.DefaultAddr
	}
	ln, err := web.Listen(addr, serveAllowRemote)
	if err != nil {
		return err
	}
	if home, err := livepath.Home(); err == nil {
		_ = os.Setenv("PATH", toolPath(os.Getenv("PATH"), home))
	}
	srv := web.New(func(now time.Time) web.Inputs { return homeInputs(cfg.Home, desktop.DefaultDir(), now) })
	srv.AllowRemote = serveAllowRemote
	srv.Refresh = func(now time.Time) { refreshPRsIfDue(cfg.Home, now) }
	srv.Act = func(do, id, reason string, now time.Time) error {
		return asks.Act(cfg.Home, do, []string{id}, reason, now)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	fmt.Fprintf(cmd.OutOrStdout(), "ox home: http://%s (Ctrl-C stops it)\n", ln.Addr())
	return srv.Serve(ctx, ln)
}

// homeInputs reads what home shows: the asks queue over the cached PR state
// (never GitHub), the desktop threads, and the review ledger. It writes
// nothing; the page's actions go through Act.
func homeInputs(oxHome, desktopDir string, now time.Time) web.Inputs {
	ts, _ := tracks.Load(oxHome)
	sessions, _ := desktop.List(desktopDir, false)
	parked, _ := park.Load(oxHome)
	threads := threadsFrom(sessions, ts, parked, now)
	dropped, _ := asks.LoadDropped(oxHome)
	markDropped(threads, dropped)
	reviews := reviewsToDo(oxHome)

	in := web.Inputs{Queue: collectAsks(oxHome, threads, reviews, ts, now, false), Problems: jobProblems(oxHome, now)}
	in.PRs, _, _ = asks.LoadPRs(oxHome)
	in.Named = asks.LoadNamed(oxHome)
	in.Stops, _ = stops.Load(oxHome)
	urls := map[string]string{}
	for _, s := range sessions {
		for _, p := range s.PRs {
			urls[prRef(p.Repo, p.Number)] = p.URL
		}
	}
	for _, t := range threads {
		if t.Dropped {
			continue
		}
		wt := web.Thread{ID: t.SessionID, Title: t.Title, State: t.State, Recap: t.Recap, LastActive: t.LastActive}
		for _, ref := range t.PRs {
			wt.PRs = append(wt.PRs, web.PRLink{Ref: ref, URL: urls[ref]})
		}
		in.Threads = append(in.Threads, wt)
	}
	for _, r := range reviews {
		in.Reviews = append(in.Reviews, web.Review{Ref: r.Ref, Title: r.Title, Author: r.Author, Why: r.Why})
	}
	return in
}

// refreshPRsIfDue starts `ox asks refresh --if-due`, the hook's own job, in
// its own process group: a run past its limit kills its group, never the
// server.
func refreshPRsIfDue(oxHome string, now time.Time) {
	if !jobs.Load(oxHome, jobPRs).Due(now, prsEvery) {
		return
	}
	self, err := os.Executable()
	if err != nil {
		return
	}
	c := exec.Command(self, "asks", "refresh", "--if-due")
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if c.Start() == nil {
		go func() { _ = c.Wait() }()
	}
}

func init() {
	serveCmd.Flags().BoolVar(&serveAllowRemote, "allow-remote", false, "Listen on an address other machines can reach (the page has no login)")
	rootCmd.AddCommand(serveCmd)
}

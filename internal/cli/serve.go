package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/ashvinbhat/ox/internal/asks"
	"github.com/ashvinbhat/ox/internal/crew"
	"github.com/ashvinbhat/ox/internal/desktop"
	"github.com/ashvinbhat/ox/internal/drover"
	"github.com/ashvinbhat/ox/internal/jobs"
	"github.com/ashvinbhat/ox/internal/livepath"
	"github.com/ashvinbhat/ox/internal/park"
	"github.com/ashvinbhat/ox/internal/stops"
	"github.com/ashvinbhat/ox/internal/tracks"
	"github.com/ashvinbhat/ox/internal/web"
)

// AddrEnv overrides where ox serve listens.
const AddrEnv = "OX_ADDR"

// DroverDirEnv names the folder Drover chats work in; the folder ox serve
// starts in by default.
const DroverDirEnv = "OX_DROVER_DIR"

var serveAllowRemote bool

var serveCmd = &cobra.Command{
	Use:   "serve",
	Short: "Home in a browser: what waits on you, what's running, what finished",
	Long: `A local web page with the your-move queue: the top ask on its own, every
other ask one line each (Space or a click peeks at its age, PR state and
actions), the threads at work, and what finished today. Every item has an
action: Open (the conversation it comes from, or a new Drover chat about
it), its PR on GitHub, snooze it for a day, or drop it as not needed (with
Undo). An ask whose PRs merged or closed moves to Done today as resolved.

A desktop thread opens at /thread/<id> as a chat: each turn's message and
last words, the work folded into one line, the decision waiting on you
pinned on top. Replying forks the thread's Claude session into a Drover
chat (claude --resume <session> --fork-session), so the thread's own
transcript is never written; a thread mid-turn waits until it stops.

It listens on ` + web.DefaultAddr + `; ` + AddrEnv + ` changes the address. An address other
machines can reach is refused unless --allow-remote: the page has no login.

PR state comes from the cache ` + "`ox asks`" + ` keeps. ox serve starts the same
refresh job when it's due, checks for changes every 20 seconds, and open
pages update on their own.

New chat, the box under the queue and Talk to Drover on each ask start a
Drover chat: one claude -p session per chat, on your own Claude login and
settings, in the folder ox serve starts in (` + DroverDirEnv + ` changes it).
Anything your settings don't allow shows in the chat as a card to allow
once or deny. A chat's process closes after 15 quiet minutes and resumes
the same session with the next message, across restarts too. Chats live in
~/.ox/chats.`,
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
	chats, dir, err := droverChats(cfg.Home, ln.Addr().String(), srv.Changed)
	if err != nil {
		return err
	}
	srv.Chats = chats
	srv.Desktop = &web.ThreadSource{Dir: desktop.DefaultDir(), Projects: drover.ProjectsDir()}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go sweepChats(ctx, chats)
	defer chats.Shutdown(5 * time.Second)
	fmt.Fprintf(cmd.OutOrStdout(), "ox home: http://%s (Ctrl-C stops it)\nDrover works in %s\n", ln.Addr(), dir)
	return srv.Serve(ctx, ln)
}

// droverChats is the chat manager ox serve runs: claude on PATH with the
// environment cleaned of every Anthropic and Claude variable and every
// secrets.env name, in OX_DROVER_DIR or the folder ox serve starts in. Chats
// that were mid-turn when the last server stopped end, saying so.
func droverChats(oxHome, addr string, changed func()) (*drover.Manager, string, error) {
	cfg, err := droverConfig(oxHome, addr, changed)
	if err != nil {
		return nil, "", err
	}
	m := drover.NewManager(cfg)
	m.Recover()
	return m, cfg.Dir, nil
}

func droverConfig(oxHome, addr string, changed func()) (drover.Config, error) {
	dir := os.Getenv(DroverDirEnv)
	if dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return drover.Config{}, err
		}
		dir = wd
	}
	secrets, err := crew.ReadSecrets(filepath.Join(oxHome, "secrets.env"))
	if err != nil {
		return drover.Config{}, err
	}
	return drover.Config{
		Store:     drover.NewStore(oxHome),
		Dir:       dir,
		Env:       crew.CleanEnv(os.Environ(), secrets),
		PermitURL: "http://" + addr + "/drover/mcp",
		Settings:  drover.SettingsPath(oxHome),
		OnChange:  changed,
	}, nil
}

// sweepChats closes chat processes that have been quiet for the idle time.
func sweepChats(ctx context.Context, m *drover.Manager) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			m.Sweep(now)
		}
	}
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
	started := map[string]time.Time{}
	for _, s := range sessions {
		if s.CreatedMs > 0 {
			started[s.ID] = time.UnixMilli(int64(s.CreatedMs))
		}
		for _, p := range s.PRs {
			urls[prRef(p.Repo, p.Number)] = p.URL
		}
	}
	for _, t := range threads {
		if t.Dropped {
			continue
		}
		wt := web.Thread{ID: t.SessionID, Title: t.Title, State: t.State, Recap: t.Recap, LastActive: t.LastActive, Started: started[t.SessionID]}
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

package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/ashvinbhat/ox/internal/asks"
	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/config"
	"github.com/ashvinbhat/ox/internal/crew"
	"github.com/ashvinbhat/ox/internal/desktop"
	"github.com/ashvinbhat/ox/internal/drover"
	"github.com/ashvinbhat/ox/internal/engine"
	"github.com/ashvinbhat/ox/internal/goals"
	"github.com/ashvinbhat/ox/internal/jobs"
	"github.com/ashvinbhat/ox/internal/levels"
	"github.com/ashvinbhat/ox/internal/livepath"
	"github.com/ashvinbhat/ox/internal/notify"
	"github.com/ashvinbhat/ox/internal/park"
	"github.com/ashvinbhat/ox/internal/tracks"
	"github.com/ashvinbhat/ox/internal/usage"
	"github.com/ashvinbhat/ox/internal/web"
	"github.com/ashvinbhat/ox/internal/yokecli"
)

// AddrEnv overrides where ox serve listens.
const AddrEnv = "OX_ADDR"

// DroverDirEnv names the folder Drover chats work in; the folder ox serve
// starts in by default.
const DroverDirEnv = "OX_DROVER_DIR"

// QuietEnv changes how long a goal's run may go quiet before the engine
// restarts it (20 minutes); live checks shorten it.
const QuietEnv = "OX_ENGINE_QUIET"

// ClockEnv names a file holding a duration (9h30m, -2h) ox serve adds to
// its clock, read at every look: a live check moves the day along with it
// (evening, Friday, a countdown's 15 minutes) without waiting.
const ClockEnv = "OX_CLOCK_FILE"

// NotifyEnv set to "log" keeps pings in ~/.ox/logs/pings.jsonl only, with
// no macOS notification: for a live check on a copy of ~/.ox.
const NotifyEnv = "OX_NOTIFY"

var serveAllowRemote bool

var serveCmd = &cobra.Command{
	Use:   "serve",
	Short: "Today in a browser: the cards waiting on you, what's running, Drover",
	Long: `A local web page, Today: the card on top in full (Drover's pick, what Go
does, the undo, a Send's exact text, the buttons), every other card a row
that opens to the same card, then the runs: threads at work, waiting or
quiet, crew runs and PRs no thread holds, with what finished today folded.
A card's first answer wins, wherever it's given: here, in the Drover dock,
on a thread's page or with ` + "`ox card answer`" + `; the answer goes back to the
thread or Drover chat that asked. A Merge card opens the PR on GitHub: ox
never merges. Each row's ⋯ holds "Didn't need to ask me", Snooze and Ask
Drover.

The side list filters Today by track, with each track's count and a dot
while work runs in it; + New track appends one to tracks.yaml, keeping the
file as it was. Archive lists answered and withdrawn cards and closed
goals (Reopen); Connections, ox's background jobs. ⌘K jumps to a card, a
chat, a run or a track.

Levels sets, per track, how much ox asks: Asks you (every card waits), Goes
ahead unless you stop it (a 15-minute countdown inside your hours, then
Drover's pick; Stop keeps it), or Tells you after (Drover's pick at once,
listed in the evening note with Undo). Sends as you, merges, deletes,
anything on prod and spending money always ask, at every level. "Didn't
need to ask me" on a card stops that kind on its track, listed on Levels
with "Undo that". When you keep picking what Drover would have, ox asks to
lower a track's level. Your hours (8:30 to 22:30 IST unless you change
them on Levels) hold the pings, the reminders (a card waiting 3 hours with
news), the morning's top 3, the evening note and Friday's parked goals;
cards still wait on Today outside them. Pings are macOS notifications and
lines in ~/.ox/logs/pings.jsonl (` + NotifyEnv + `=log: the log only). A send Drover
made on your Go is looked for on GitHub; one that didn't land comes back.
` + ClockEnv + ` names a file whose duration moves ox serve's clock, for a live check.

Goals (` + "`ox goal`" + `) run here: each starts as a Start card holding its brief,
and his Go starts its first run. The engine moves runs along in their own
worktrees, restarts a quiet one twice before it asks, raises a card for
every wait (a desktop thread waiting on him included), runs a fresh check
before a run closes, and ends at a PR and a Merge card that opens GitHub:
ox never merges. A goal's page is /goals/<id>, a run's /runs/<id>. Stop
everything, on Today or those pages, pauses every run at its next step and
starts nothing; only his click turns it back on.

A desktop thread opens at /thread/<id> as a chat, its card pinned on top.
Replying forks the thread's Claude session into a Drover chat (claude
--resume <session> --fork-session), so the thread's own transcript is never
written; a thread mid-turn waits until it stops.

It listens on ` + web.DefaultAddr + `; ` + AddrEnv + ` changes the address. An address other
machines can reach is refused unless --allow-remote: the page has no login.

PR state comes from the cache ` + "`ox asks`" + ` keeps. ox serve starts the same
refresh job when it's due, checks for changes every 20 seconds, and open
pages update on their own.

The dock beside Today is the one Drover chat, for every track: one claude
-p session on your own Claude login and settings, in the folder ox serve
starts in (` + DroverDirEnv + ` changes it). Anything Drover's settings don't allow
shows in the chat as a card to allow once or deny. A chat's process closes
after 15 quiet minutes and resumes the same session with the next message,
across restarts too. Chats live in ~/.ox/chats, cards in ~/.ox/cards.`,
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
	var waits atomic.Pointer[[]engine.ThreadWait]
	var cardTracks atomic.Pointer[map[string]string]
	srv := web.New(func(now time.Time) web.Inputs {
		in := todayInputs(cfg.Home, desktop.DefaultDir(), now)
		w := threadWaits(in, forkedThreads(cfg.Home))
		waits.Store(&w)
		ct := map[string]string{}
		for _, c := range in.Cards {
			ct[c.ID] = c.Track
		}
		cardTracks.Store(&ct)
		return in
	})
	clock := serveClock(os.Getenv(ClockEnv))
	srv.Now = clock
	srv.AllowRemote = serveAllowRemote
	srv.OxHome = cfg.Home
	srv.Refresh = func(now time.Time) { refreshPRsIfDue(cfg.Home, now) }
	chats, dir, err := droverChats(cfg.Home, ln.Addr().String(), cfg.Drover.MemoryAsk(), srv.Changed, clock)
	if err != nil {
		return err
	}
	srv.Chats = chats
	srv.Desktop = &web.ThreadSource{Dir: desktop.DefaultDir(), Projects: drover.ProjectsDir()}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	eng, err := goalEngine(ctx, cfg, chats, func() []engine.ThreadWait {
		if w := waits.Load(); w != nil {
			return *w
		}
		return nil
	}, srv.Changed, dayParts{
		now: clock,
		trackOf: func(c cards.Card) (string, bool) {
			if m := cardTracks.Load(); m != nil {
				if t, ok := (*m)[c.ID]; ok {
					return t, true
				}
			}
			return c.Track, c.Track != ""
		},
		notify: notifier(cfg.Home, os.Getenv(NotifyEnv)),
		moved:  srv.Moved,
		sends:  drover.SendCheck{Home: cfg.Home, Dir: dir, GH: drover.RunGH},
	})
	if err != nil {
		return err
	}
	srv.Engine = eng
	chats.SetEngine(eng)
	go eng.Run()
	go sweepChats(ctx, chats)
	defer chats.Shutdown(5 * time.Second)
	fmt.Fprintf(cmd.OutOrStdout(), "ox home: http://%s (Ctrl-C stops it)\nDrover works in %s\n", ln.Addr(), dir)
	if f := os.Getenv(ClockEnv); f != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "The clock is moved by the duration in %s (now %s)\n", f, clock().Format(time.RFC3339))
	}
	return srv.Serve(ctx, ln)
}

// dayParts are what the engine's levels and day need from ox serve: its
// clock, each card's track as Today files it, where pings go, the send
// check, and when a desktop thread last moved in the app.
type dayParts struct {
	now     func() time.Time
	trackOf func(c cards.Card) (string, bool)
	notify  notify.Notifier
	sends   engine.SendChecker
	moved   func(thread string) time.Time
}

// serveClock is ox serve's clock: the real one, moved by the duration in
// the file ClockEnv names when it's set.
func serveClock(path string) func() time.Time {
	if path == "" {
		return time.Now
	}
	return func() time.Time {
		b, err := os.ReadFile(path)
		if err != nil {
			return time.Now()
		}
		d, err := time.ParseDuration(strings.TrimSpace(string(b)))
		if err != nil {
			return time.Now()
		}
		return time.Now().Add(d)
	}
}

// notifier is where pings go: the log in ~/.ox/logs/pings.jsonl always,
// and a macOS notification unless mode is "log". Nothing leaves the
// machine until slice 4.
func notifier(oxHome, mode string) notify.Notifier {
	log := notify.NewLog(filepath.Join(oxHome, "logs", "pings.jsonl"))
	if mode == "log" {
		return log
	}
	return notify.Many{log, notify.Mac{}}
}

// goalEngine is the engine ox serve runs goals with: crew runs on Claude or
// Codex (Codex only on his ChatGPT sign-in), PRs through gh (it can't
// merge), goals' tasks in yoke, You fly in a Drover chat, the desktop
// threads waiting on him, and levels and the day.
func goalEngine(ctx context.Context, cfg *config.Config, chats *drover.Manager, threads func() []engine.ThreadWait, changed func(), day dayParts) (*engine.Engine, error) {
	secrets, err := crew.ReadSecrets(filepath.Join(cfg.Home, "secrets.env"))
	if err != nil {
		return nil, err
	}
	var quiet time.Duration
	if q := os.Getenv(QuietEnv); q != "" {
		if quiet, err = time.ParseDuration(q); err != nil || quiet < 10*time.Second {
			return nil, fmt.Errorf("%s=%q: give a duration of 10s or more, like 90s", QuietEnv, q)
		}
	}
	return engine.New(ctx, engine.Config{
		Quiet:    quiet,
		Home:     cfg.Home,
		Agent:    func(name string) (crew.Agent, error) { return crew.FromConfig(name, cfg.Crew, secrets) },
		Policy:   crew.PolicyFrom(cfg.Crew),
		Publish:  engine.GH{},
		Tasks:    engine.Yoke{},
		Fly:      flyer{chats},
		Threads:  threads,
		Moved:    day.moved,
		OnChange: changed,
		Now:      day.now,
		TrackOf:  day.trackOf,
		Notify:   day.notify,
		Sends:    day.sends,
	}), nil
}

// flyer opens his chat with a run as a Drover chat in its worktree.
type flyer struct{ m *drover.Manager }

func (f flyer) Fly(r engine.FlyRun) (string, error) {
	meta, err := f.m.Fly(drover.FlyRef{Run: r.ID, Title: r.Title, Dir: r.Dir, Session: r.Session, Brief: r.Brief})
	return meta.ID, err
}

func (f flyer) Land(chat string) (string, error) { return f.m.Land(chat) }

// threadWaits are the desktop threads waiting on him, for the engine's
// "every wait has a card": not one whose question he set aside (dropped,
// snoozed, or settled by a merged PR), and not one he continued in ox,
// whose Drover chat stands for it.
func threadWaits(in web.Inputs, forked map[string]bool) []engine.ThreadWait {
	var out []engine.ThreadWait
	for _, t := range in.Threads {
		if t.State == desktop.StateNeedsYou && !forked[t.ID] && !t.Aside {
			out = append(out, engine.ThreadWait{ID: t.ID, Title: t.Title, Track: t.Track, Ask: t.Ask, Since: t.LastActive})
		}
	}
	return out
}

// droverChats is the chat manager ox serve runs: claude on PATH with the
// environment cleaned of every Anthropic and Claude variable and every
// secrets.env name, in OX_DROVER_DIR or the folder ox serve starts in. Chats
// that were mid-turn when the last server stopped end, saying so.
func droverChats(oxHome, addr string, memoryAsk bool, changed func(), now func() time.Time) (*drover.Manager, string, error) {
	cfg, err := droverConfig(oxHome, addr, changed)
	if err != nil {
		return nil, "", err
	}
	cfg.MemoryAsk, cfg.Now = memoryAsk, now
	cfg.Projects = drover.ProjectsDir() // where a fork's point is read
	cfg.Tracks = func() []drover.TrackInfo { return trackInfos(oxHome) }
	cfg.DayStart = func(t time.Time) time.Time {
		st, _ := levels.Load(oxHome)
		return st.HoursOr().StartOn(t)
	}
	m := drover.NewManager(cfg)
	m.Recover()
	return m, cfg.Dir, nil
}

// trackInfos are the tracks in tracks.yaml, as track chats know them.
func trackInfos(oxHome string) []drover.TrackInfo {
	ts, _ := tracks.Load(oxHome)
	out := make([]drover.TrackInfo, 0, len(ts))
	for _, t := range ts {
		out = append(out, drover.TrackInfo{Label: t.Label(), Name: t.Name, Goal: t.Goal})
	}
	return out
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
		Tasks:     droverTasks{},
		Yoke:      droverYoke{},
		Ox:        oxBinary(),
		Usage:     usage.New(oxHome),
	}, nil
}

// oxBinary is this ox, for Drover's looks: the same build ox serve runs.
func oxBinary() string {
	if exe, err := os.Executable(); err == nil {
		return exe
	}
	return "ox"
}

// droverTasks adds and drops yoke tasks for Drover's tools. The title goes
// after --, so it's never read as a flag.
type droverTasks struct{}

func (droverTasks) Add(title string, tags []string, priority int, body string) (int, error) {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	key := "drover:" + hex.EncodeToString(b)
	args := []string{"add", "-k", key, "-p", strconv.Itoa(priority)}
	for _, t := range tags {
		args = append(args, "-t", t)
	}
	if body != "" {
		args = append(args, "--body="+body)
	}
	if _, err := yokecli.Exec(append(args, "--", title)...); err != nil {
		return 0, err
	}
	t, err := yokecli.Get(key)
	if err != nil {
		return 0, err
	}
	return t.Seq, nil
}

func (droverTasks) Drop(n int) error {
	_, err := yokecli.Exec("drop", strconv.Itoa(n))
	return err
}

// droverYoke is what a bookkeeping ✓ line reads from yoke: its event log,
// a task's number, and Undo putting a status back.
type droverYoke struct{}

func (droverYoke) Events(n int) ([]drover.YokeEvent, error) {
	out, err := yokecli.Exec("log", "--json", "-n", strconv.Itoa(n))
	if err != nil {
		return nil, err
	}
	var evs []drover.YokeEvent
	if err := json.Unmarshal([]byte(out), &evs); err != nil {
		return nil, fmt.Errorf("yoke log: %w", err)
	}
	return evs, nil
}

func (droverYoke) Find(ref string) (string, int, error) {
	t, err := yokecli.Get(ref)
	if err != nil {
		return "", 0, err
	}
	return t.ID, t.Seq, nil
}

func (droverYoke) SetStatus(seq int, status string) error {
	_, err := yokecli.Exec("edit", strconv.Itoa(seq), "--status", status)
	return err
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

// todayInputs reads what Today shows: the cards (brought in line with the
// asks queue over the cached PR state, never GitHub, which writes the card
// store when something changed), the tracks, the desktop threads, crew
// runs, and ox's own jobs.
func todayInputs(oxHome, desktopDir string, now time.Time) web.Inputs {
	ts, _ := tracks.Load(oxHome)
	sessions, _ := desktop.List(desktopDir, false)
	parked, _ := park.Load(oxHome)
	threads := threadsFrom(sessions, ts, parked, now)
	dropped, _ := asks.LoadDropped(oxHome)
	markDropped(threads, dropped)
	markLanded(threads, asks.LoadMerged(oxHome))
	q, _ := collectAsks(oxHome, threads, reviewsToDo(oxHome), ts, now, false)
	aside := map[string]bool{}
	for _, id := range q.Aside {
		if th, ok := strings.CutPrefix(id, "question:"); ok {
			aside[th] = true
		}
	}
	_, _, all := waitingCards(oxHome, threads, ts, now)

	in := web.Inputs{Cards: all, Problems: jobProblems(oxHome, now), Connections: connections(oxHome, now)}
	for _, t := range ts {
		in.Tracks = append(in.Tracks, web.Track{Label: t.Label(), Name: t.Name, Goal: t.Goal, Level: t.LevelOf()})
	}
	in.PRs, _, _ = asks.LoadPRs(oxHome)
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
	forked := forkedThreads(oxHome)
	for _, t := range threads {
		if t.Dropped {
			continue
		}
		wt := web.Thread{ID: t.SessionID, Title: t.Title, Track: t.Track, State: t.State, Recap: t.Recap, Next: t.Next, LastActive: t.LastActive, Started: started[t.SessionID],
			Aside: aside[t.SessionID], Forked: forked[t.SessionID]}
		if t.State == desktop.StateNeedsYou {
			wt.Ask = t.Ask
			if wt.Ask == "" {
				wt.Ask = t.Recap
			}
		}
		for _, ref := range t.PRs {
			wt.PRs = append(wt.PRs, web.PRLink{Ref: ref, URL: urls[ref]})
		}
		in.Threads = append(in.Threads, wt)
	}
	in.Crew = crewRuns(oxHome, ts)
	if f, err := goals.Load(oxHome); err == nil {
		in.Goals, in.Off = f.Goals, f.Off
	}
	in.Levels, _ = levels.Load(oxHome)
	in.Acts, _ = drover.LoadActs(oxHome)
	in.Usage, _ = usage.New(oxHome).Load()
	return in
}

// crewRuns are the crew runs, each with the track its goal falls under.
func crewRuns(oxHome string, ts []tracks.Track) []web.CrewRun {
	entries, _ := crew.NewStore(oxHome).List()
	var out []web.CrewRun
	for _, e := range entries {
		r := web.CrewRun{ID: e.Info.ID, Goal: e.Brief.Goal, Agent: e.Info.Agent, Repo: e.Info.Repo, Branch: e.Info.Branch, State: e.State(), Started: e.Info.Started, DoneWhen: e.Brief.DoneWhen}
		if e.Report != nil {
			r.Summary, r.Ended = e.Report.Summary, e.Report.Finished
		}
		if t := tracks.Of(ts, e.Brief.Goal, e.Info.Repo); t != nil {
			r.Track = t.Label()
		}
		out = append(out, r)
	}
	return out
}

// connections are what ox reaches on its own, and whether each works: the
// background jobs' last runs.
func connections(oxHome string, now time.Time) []web.Connection {
	var out []web.Connection
	for _, j := range []struct{ name, what, does, fix string }{
		{jobPRs, "GitHub", "PR state for your PRs and the ones asks name, every 10 minutes", "Check `gh auth status` in a terminal."},
		{jobTickets, "Notion tickets", "yoke sync, hourly", "Check yoke's Notion token: `yoke sync` says what's wrong."},
		{jobWork, "Work in yoke", "a yoke task per thread with a PR, every 10 minutes", "Run `ox work refresh` to see the error."},
		{jobWorktrees, "Worktree prune", "removes worktrees whose PR merged, hourly", "See ~/.ox/logs/worktrees.log."},
		{jobMemory, "Memory audit", "checks Claude memory, weekly", "Run `ox memory audit` to see the error."},
		{jobBackup, "Backup", "snapshots to your Drive, hourly", "Run `ox backup status`."},
	} {
		st := jobs.Load(oxHome, j.name)
		c := web.Connection{Name: j.what, What: j.does}
		switch {
		case st.Failing():
			c.State, c.Detail, c.Fix = "broken", fmt.Sprintf("Failed %d times in a row: %s", st.Failures, st.LastError), j.fix
		case st.LastSuccess.IsZero() && st.LastAttempt.IsZero():
			c.State, c.Detail = "off", "Hasn't run yet."
		case st.LastSuccess.IsZero():
			c.State, c.Detail = "broken", "Never worked yet: "+st.LastError
			c.Fix = j.fix
		default:
			c.State, c.Detail = "working", "Last worked "+shortAge(now.Sub(st.LastSuccess))+" ago."
		}
		out = append(out, c)
	}
	return out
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

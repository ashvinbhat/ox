// Package engine keeps goals' runs moving: code, no model, running inside
// ox serve. Its state is the goals file (internal/goals) and each run's
// crew folder (internal/crew), so restarting ox serve loses nothing: a run
// that was at work is picked up where it was.
//
// What it does, each tick:
//   - starts the runs a goal allows. Until levels land every track asks
//     him, so each start is a Start card; his Go starts it;
//   - restarts a run that went quiet, at its step, with its brief, at most
//     twice without a card; the third time it raises one;
//   - makes sure every wait has a card: a run waiting on him, and a
//     desktop thread waiting with none;
//   - runs the fresh check before a run closes: a checker that never sees
//     the builder's notes, on Codex when Codex runs on his sign-in, else a
//     fresh Claude;
//   - finishes a run: its PR up, then a Merge card. ox never merges;
//   - honours the off switch: while it's on every run pauses at its next
//     step and nothing new starts. Cards stay. Only his click turns it off.
//   - honours each track's level (levels.go): a card goes with Drover's
//     pick after 15 minutes nobody stopped it, or at once and tells him
//     after, or as his "Didn't need to ask me" said; stops always ask;
//   - keeps his day (day.go): the morning top 3, the evening note,
//     Friday's parked goals, earned trust's suggestions, and pings only in
//     his hours, a reminder only after 3 hours and with news.
package engine

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/crew"
	"github.com/ashvinbhat/ox/internal/goals"
	"github.com/ashvinbhat/ox/internal/levels"
	"github.com/ashvinbhat/ox/internal/notify"
)

// Defaults.
const (
	// QuietAfter is how long a run may go without an event before the
	// engine calls it stuck.
	QuietAfter = 20 * time.Minute
	// MaxRestarts is how many times the engine restarts a quiet run on its
	// own before it raises a card instead.
	MaxRestarts = 2
	// MaxFixes is how many turns a run gets to fix a failed fresh check
	// before the engine asks him.
	MaxFixes = 2
	// PublishTries is how many times the engine tries to put a run's PR
	// up before it asks him: a push or GitHub can fail for a moment.
	PublishTries = 3
	// RetryAfter is the pause before a failed PR step tries again; it
	// doubles each time.
	RetryAfter = 15 * time.Second
	// TickEvery is how often the engine looks at every run.
	TickEvery = 5 * time.Second
	// SlowEvery is how often it reads yoke tasks and PR states.
	SlowEvery = 3 * time.Minute
)

// Config is what an Engine runs with.
type Config struct {
	Home    string
	Now     func() time.Time
	Agent   func(name string) (crew.Agent, error) // the adapter for claude or codex
	Policy  crew.Policy
	Publish Publisher // puts a run's PR up; nil means runs stop at the check
	Tasks   Tasks     // yoke; nil means goals get no task
	Fly     Flyer     // his chat with a run; nil means You fly isn't offered
	// Threads are the desktop threads waiting on him now, from ox serve's
	// last read of the app; nil means none.
	Threads func() []ThreadWait
	// Moved is when a desktop thread last had a turn in the app that he,
	// or another session for him, opened; zero when ox can't read it. Nil
	// means cards never clear that way.
	Moved    func(thread string) time.Time
	Quiet    time.Duration
	Every    time.Duration
	OnChange func() // goals or runs moved
	// TrackOf is the track a card shows under, as Today files it, and
	// whether Today has filed it yet; nil means the card's own.
	TrackOf func(c cards.Card) (string, bool)
	// Notify pings him, inside his hours only; nil means no pings.
	Notify notify.Notifier
	// Sends checks that each send landed; nil means none are checked.
	Sends SendChecker
	// RetryAfter is the pause before a failed PR step tries again; zero
	// means RetryAfter.
	RetryAfter time.Duration
}

// SendChecker looks for each send where it should be, and brings its card
// back when it isn't there.
type SendChecker interface {
	Check(now time.Time) bool
}

// Publisher puts a run's PR up and reads its state. It has no way to
// merge: ox never merges.
type Publisher interface {
	Publish(ctx context.Context, p PR) (url string, err error)
	State(ctx context.Context, url string) (string, error) // OPEN, MERGED or CLOSED
}

// PR is a run's PR to put up.
type PR struct {
	Repo, Worktree, Branch, Base, Title, Body string
}

// Tasks is yoke, as the engine needs it.
type Tasks interface {
	// Add makes the goal's task, found again by its key (goal:g3).
	Add(key, title, track string) (int, error)
	// Status is a task's status and its keys (thread:local_…, pr:…).
	Status(n int) (string, []string, error)
	Done(n int, outcome string) error
}

// Flyer opens and closes his own chat with a run.
type Flyer interface {
	// Fly opens his chat with the run: in its worktree, carrying its
	// session on when there is one.
	Fly(r FlyRun) (chat string, err error)
	// Land closes the chat and says the session it ended on.
	Land(chat string) (session string, err error)
}

// FlyRun is a run he takes the controls of.
type FlyRun struct {
	ID, Title, Dir, Session, Brief string
}

// ThreadWait is a desktop thread waiting on him.
type ThreadWait struct {
	ID, Title, Track string
	Ask              string    // its question, in its own words
	Since            time.Time // when it last moved
}

// Engine moves goals' runs along.
type Engine struct {
	cfg  Config
	ctx  context.Context
	kick chan struct{}

	mu     sync.Mutex
	live   map[string]*attempt  // run id → its turn at work now
	seen   map[string]time.Time // run id → its last event
	events map[string]int       // run id → events this process saw, so open pages move
	slowAt time.Time
	tasks  map[int]string // a task:<n> card's task → its status, from the last slow read

	started   time.Time // cards older than this were pinged before
	baselined bool
}

// attempt is one turn at work: a builder's, the checker's, or putting the
// PR up.
type attempt struct {
	run    string
	kind   string // build, check, publish
	cancel context.CancelFunc
	why    string // why the engine ended it: pause, stop, fly, restart
	pause  bool   // pause at its next step
	done   chan struct{}
}

// Turn kinds.
const (
	kindBuild   = "build"
	kindCheck   = "check"
	kindPublish = "publish"
)

// Why the engine ends a turn.
const (
	whyPause   = "pause"
	whyStop    = "stop"
	whyFly     = "fly"
	whyRestart = "restart"
)

// What his answer to a run's card does.
const (
	doesStart   = "start"
	doesAsk     = "ask"
	doesStuck   = "stuck"
	doesFailed  = "failed"
	doesCheck   = "check"
	doesPublish = "publish"
	doesMerge   = "merge"
	doesWait    = "wait"
)

// Answers on the engine's own cards.
const (
	optStart   = "Start"
	optRestart = "Restart it"
	optRetry   = "Try again"
	optFix     = "Fix it again"
	optStop    = "Stop it"
	optClose   = "Close it"
	optNotYet  = "Not yet"
)

// New is an engine over cfg whose turns end with ctx: ox serve's life.
func New(ctx context.Context, cfg Config) *Engine {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Quiet == 0 {
		cfg.Quiet = QuietAfter
	}
	if cfg.Every == 0 {
		cfg.Every = TickEvery
	}
	if cfg.RetryAfter == 0 {
		cfg.RetryAfter = RetryAfter
	}
	return &Engine{cfg: cfg, ctx: ctx, kick: make(chan struct{}, 1), live: map[string]*attempt{}, seen: map[string]time.Time{}, events: map[string]int{}, tasks: map[int]string{},
		started: cfg.Now()}
}

// Run ticks until ctx ends: every Every, and soon after anything moves.
func (e *Engine) Run() {
	t := time.NewTicker(e.cfg.Every)
	defer t.Stop()
	for {
		e.Tick()
		e.CheckSends()
		select {
		case <-e.ctx.Done():
			return
		case <-t.C:
		case <-e.kick:
		}
	}
}

// Kick asks for a tick soon.
func (e *Engine) Kick() {
	select {
	case e.kick <- struct{}{}:
	default:
	}
}

func (e *Engine) changed() {
	if e.cfg.OnChange != nil {
		e.cfg.OnChange()
	}
}

func (e *Engine) store() crew.Store { return crew.NewStore(e.cfg.Home) }

// Tick is one look at every goal and run.
func (e *Engine) Tick() {
	if e.ctx.Err() != nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.cfg.Now()
	moved := false
	all, err := cards.Load(e.cfg.Home)
	if err != nil {
		log.Printf("ox engine: read cards: %v", err)
		return
	}
	byID := map[string]cards.Card{}
	for _, c := range all {
		byID[c.ID] = c
	}
	slow := now.Sub(e.slowAt) >= SlowEvery
	if slow {
		e.slowAt = now
	}
	lv, _ := levels.Load(e.cfg.Home)
	top := lv.Day(lv.HoursOr().Day(now)).Top
	err = goals.Change(e.cfg.Home, func(f *goals.File) error {
		ch := false
		for _, c := range all {
			if c.State == cards.Answered && c.Delivered.IsZero() && isEngine(c) && c.Thread == "" {
				if e.apply(f, c, now) {
					ch = true
				}
				_ = cards.Delivered(e.cfg.Home, c.ID, now)
			}
			if c.State == cards.Answered && c.Delivered.IsZero() && isDay(c) {
				if e.applyDay(f, c, now) {
					ch = true
				}
				_ = cards.Delivered(e.cfg.Home, c.ID, now)
			}
		}
		if slow && e.slowChecks(f, now) {
			ch = true
		}
		for _, i := range topFirst(f.Goals, top) {
			if e.tickGoal(f, &f.Goals[i], byID, now) {
				ch = true
			}
		}
		if !ch {
			return goals.ErrUnchanged
		}
		moved = true
		return nil
	})
	if err != nil {
		log.Printf("ox engine: %v", err)
	}
	if e.threadCards(all, now) {
		moved = true
	}
	if slow {
		e.taskCards(all, now)
	}
	if e.dayTick(now, slow) {
		moved = true
	}
	if moved {
		e.changed()
	}
}

// tickGoal moves one goal's runs along and says whether anything changed.
func (e *Engine) tickGoal(f *goals.File, g *goals.Goal, byID map[string]cards.Card, now time.Time) bool {
	ch := false
	switch g.State {
	case goals.Done, goals.Stopped, goals.Closed:
		for _, r := range g.Runs {
			e.end(r.ID, whyStop)
		}
		return false
	}
	if g.Approved.IsZero() {
		c, ok := byID[g.Card]
		switch {
		case g.Card == "" || ok && c.State == cards.Withdrawn && c.Auto:
			e.raiseStart(g, now)
			return true
		case ok && c.State == cards.Withdrawn:
			g.State, g.Why, g.Updated = goals.Stopped, "its Start card was withdrawn: "+c.Why, now.UTC()
			return true
		}
		return false
	}
	off, parked := f.Off.On, g.State == goals.Parked
	for i := range g.Runs {
		r := &g.Runs[i]
		a := e.live[r.ID]
		if a != nil && a.why == "" {
			a.pause = off || parked // pauses at its next step, or when its turn ends
		}
		switch r.State {
		case goals.Queued:
			if r.Go.IsZero() {
				if g.StartsOnGo(*r) {
					r.Go = g.Approved // the goal's Go starts its first run, or the run a quick grew into
					ch = true
				} else if !r.After || g.Before(*r) {
					if e.ensureCard(g, r, byID, now) {
						ch = true
					}
				}
				if r.Go.IsZero() {
					continue
				}
			}
			if off || parked || (r.After && !g.Before(*r)) {
				continue
			}
			r.State, r.Started = goals.Working, now.UTC()
			r.Card, r.Wait, r.Does = "", "", ""
			r.Logf(now, "started on %s in its own worktree", agentName(r.Agent))
			e.launchBuild(g, r, now)
			ch = true
		case goals.Working:
			if a != nil {
				if a.kind == kindBuild && e.quiet(r.ID, now) {
					e.end(r.ID, whyRestart)
				}
				continue
			}
			if off || parked {
				r.State = goals.Paused
				r.Logf(now, "paused at step %d: %s", r.Step+1, pauseWhy(off))
				ch = true
				continue
			}
			if r.Crew != "" && len(r.Inbox) == 0 {
				r.Logf(now, "picked up at step %d after ox serve restarted", r.Step+1)
			}
			e.launchBuild(g, r, now)
			ch = true
		case goals.Paused:
			if off || parked || a != nil {
				continue
			}
			r.Logf(now, "carried on at step %d", min(r.Step+1, len(r.Steps)))
			switch {
			case r.Step > len(r.Steps):
				r.State = goals.Review
				e.launchPublish(g, r, now)
			case r.Step == len(r.Steps):
				r.State = goals.Checking
				e.launchCheck(g, r, now)
			default:
				r.State = goals.Working
				if len(r.Inbox) == 0 {
					r.Inbox = []string{fmt.Sprintf("You were paused at step %d. Carry on from there, toward the brief.", r.Step+1)}
				}
				e.launchBuild(g, r, now)
			}
			ch = true
		case goals.Checking:
			if a != nil {
				continue
			}
			if off || parked {
				r.State = goals.Paused
				r.Logf(now, "paused before the fresh check: %s", pauseWhy(off))
				ch = true
				continue
			}
			e.launchCheck(g, r, now)
			ch = true
		case goals.Waiting:
			if e.ensureCard(g, r, byID, now) {
				ch = true
			}
		case goals.Review:
			switch {
			case r.PR == "" && a == nil && !off && !parked:
				e.launchPublish(g, r, now)
				ch = true
			case r.PR != "":
				if e.ensureCard(g, r, byID, now) {
					ch = true
				}
			}
		}
	}
	if g.State == goals.Active && g.Quick && allDone(*g) {
		// a quick is its one run: merged, it's done, with no card to close it
		g.State, g.Why, g.Updated = goals.Done, "its PR merged", now.UTC()
		if e.cfg.Tasks != nil && g.Task > 0 {
			_ = e.cfg.Tasks.Done(g.Task, "Quick merged: "+g.EndState)
		}
		return true
	}
	if g.State == goals.Active && g.CloseCard == "" && allDone(*g) {
		c := e.raise(g, nil, cards.Card{Kind: cards.Call,
			Question: fmt.Sprintf("Every run of %q is done. Close the goal?", g.Title),
			Pick:     "Close it: " + g.DoneWhen,
			Go:       "Marks the goal done, and its yoke task with it.",
			Undo:     "Add a run to the goal to carry on.",
			Options:  []string{optClose, optNotYet}}, now)
		g.CloseCard = c
		ch = true
	}
	return ch
}

func pauseWhy(off bool) string {
	if off {
		return "everything is stopped"
	}
	return "the goal is parked"
}

func agentName(a string) string {
	if a == "codex" {
		return "Codex"
	}
	return "Claude"
}

// allDone says whether every run of a goal ended and one at least merged.
func allDone(g goals.Goal) bool {
	if len(g.Runs) == 0 {
		return false
	}
	one := false
	for _, r := range g.Runs {
		if r.State.Live() {
			return false
		}
		if r.State == goals.RunDone {
			one = true
		}
	}
	return one
}

// quiet says whether a run's turn has gone without an event past the
// threshold.
func (e *Engine) quiet(run string, now time.Time) bool {
	last, ok := e.seen[run]
	return ok && now.Sub(last) > e.cfg.Quiet
}

// end ends a run's turn at work, saying why. Its own goroutine settles it.
func (e *Engine) end(run, why string) {
	if a := e.live[run]; a != nil && a.why == "" {
		a.why = why
		a.cancel()
	}
}

func isEngine(c cards.Card) bool { return strings.HasPrefix(c.Source, cards.SourceEngine) }

// raise adds a card for a goal, or one of its runs, and returns its id.
func (e *Engine) raise(g *goals.Goal, r *goals.Run, c cards.Card, now time.Time) string {
	c.Goal, c.Track, c.Source = g.Key(), g.Track, cards.SourceEngine+g.ID
	c.Where = g.Title
	if r != nil {
		c.Source = cards.SourceEngine + r.ID
		c.Where = fmt.Sprintf("%s · run %d", g.Title, r.N)
	}
	out, err := cards.Add(e.cfg.Home, c, now)
	if err != nil {
		log.Printf("ox engine: raise a card for %s: %v", g.ID, err)
		return ""
	}
	return out.ID
}

// raiseStart raises a goal's Start card: the brief, for his Go. A quick's
// is its one line; a quick that grew asks for a brief at every level.
func (e *Engine) raiseStart(g *goals.Goal, now time.Time) {
	c := cards.Card{Kind: cards.Start, Topic: levels.TopicStartGoal,
		Question: "Start the goal: " + g.Title + "?",
		Pick:     "Start: " + g.EndState,
		Undo:     "Stop the goal from its page: its runs end and nothing merges without you.",
		Options:  []string{optStart}}
	first := "its first run"
	if len(g.Runs) > 0 {
		first = fmt.Sprintf("run 1, %q,", g.Runs[0].Title)
	}
	switch {
	case g.Quick:
		c.Topic, c.Question = levels.TopicStartQuick, "Start the quick: "+g.Title+"?"
		c.Pick = "Start: one run, then a PR you review."
		first = "its one run"
	case g.Grew != nil:
		c.Label = cards.BriefLabel
		c.Note = "It began as a quick and needs more than one run: " + g.Grew.Why + ". Change the brief, then start it."
		c.Pick = "Change the brief first: one line wasn't enough."
		first = fmt.Sprintf("run %d", g.Grew.Run)
	}
	c.Go = fmt.Sprintf("Approves the brief and starts %s on %s in its own worktree.", first, agentName(g.Agent))
	g.Card = e.raise(g, nil, c, now)
	g.Updated = now.UTC()
}

// ensureCard makes sure a run that waits on him has an open card: its
// Start card when it's queued, the card its wait raised otherwise. Every
// wait has a card.
func (e *Engine) ensureCard(g *goals.Goal, r *goals.Run, byID map[string]cards.Card, now time.Time) bool {
	if c, ok := byID[r.Card]; ok && c.State == cards.Open {
		return false
	}
	if c, ok := byID[r.Card]; ok && c.State == cards.Answered {
		return false // the answer is on its way
	}
	if c, ok := byID[r.Card]; ok && c.State == cards.Withdrawn && !c.Auto {
		// he dismissed it: the run ends rather than ask again
		r.State, r.Ended, r.Card, r.Wait, r.Does = goals.Ended, now.UTC(), "", "", ""
		r.Logf(now, "stopped: you dismissed its card (%s)", c.Why)
		g.CloseCard = ""
		return true
	}
	if r.State == goals.Queued {
		r.Does = doesStart
	} else if r.Does == "" {
		r.Does = doesWait
	}
	if r.State == goals.Review && r.PR != "" {
		r.Card = e.raise(g, r, mergeCard(*g, *r), now)
		return true
	}
	r.Card = e.raise(g, r, waitCard(*r), now)
	return true
}

// waitCard is the card a run's wait needs.
func waitCard(r goals.Run) cards.Card {
	switch {
	case r.State == goals.Queued:
		return cards.Card{Kind: cards.Start, Topic: levels.TopicStartRun, Question: fmt.Sprintf("Start run %d: %s?", r.N, r.Title),
			Go:      fmt.Sprintf("Starts run %d on %s in its own worktree.", r.N, agentName(r.Agent)),
			Undo:    "Stop the run from its page.",
			Options: []string{optStart}}
	case r.Does == doesAsk && r.Wait != "":
		return cards.Card{Kind: cards.Call, Question: r.Wait, Go: "Sends your answer to the run, which carries on.", Undo: "Message the run before it acts."}
	}
	q := r.Wait
	if q == "" {
		q = fmt.Sprintf("Run %d waits on you.", r.N)
	}
	return cards.Card{Kind: cards.Call, Question: q, Go: "Carries the run on.", Undo: "Stop the run from its page.", Options: []string{optRetry, optStop}}
}

// apply carries out his answer to one of the engine's cards, once.
func (e *Engine) apply(f *goals.File, c cards.Card, now time.Time) bool {
	id := strings.TrimPrefix(c.Source, cards.SourceEngine)
	if goals.ValidID(id) {
		g := f.Goal(id)
		if g == nil {
			return false
		}
		switch {
		case c.ID == g.Card && g.Approved.IsZero() && c.Answer == optStart:
			g.Approved, g.Updated = now.UTC(), now.UTC()
			if e.cfg.Tasks != nil && g.Task == 0 {
				if n, err := e.cfg.Tasks.Add(g.Key(), g.Title, g.Track); err == nil {
					g.Task = n
				} else {
					log.Printf("ox engine: yoke task for %s: %v", g.ID, err)
				}
			}
			return true
		case c.ID == g.CloseCard && g.State == goals.Active && c.Answer == optClose:
			g.State, g.Why, g.Updated = goals.Done, "you closed it", now.UTC()
			if e.cfg.Tasks != nil && g.Task > 0 {
				_ = e.cfg.Tasks.Done(g.Task, "Goal closed in ox: "+g.EndState)
			}
			return true
		}
		return false
	}
	g, r := f.Run(id)
	if r == nil || r.Card != c.ID {
		return false
	}
	r.Card = ""
	r.Answers = append(r.Answers, goals.Answer{Card: c.ID, Question: c.Question, Answer: c.Answer, Step: r.Step, At: now.UTC()})
	if c.Answer == optStop {
		e.stopRun(g, r, "you stopped it from its card", now)
		return true
	}
	switch r.Does {
	case doesStart:
		r.Go = now.UTC()
	case doesAsk:
		r.State = goals.Working
		r.Inbox = append([]string{fmt.Sprintf("Ashvin answered your question %q: %s", c.Question, c.Answer)}, r.Inbox...)
	case doesStuck:
		r.State, r.Restarts = goals.Working, 0
		r.Logf(now, "you said restart it")
		r.Session = "" // a fresh start, with its brief
		r.Inbox = append(r.Inbox, restartNote(*r))
	case doesFailed:
		r.State = goals.Working
		r.Inbox = append(r.Inbox, fmt.Sprintf("Ashvin said try again. Carry on from step %d toward the brief.", r.Step+1))
	case doesCheck:
		r.State, r.Fixes = goals.Working, 0
		r.Inbox = append(r.Inbox, fixNote(*r))
	case doesPublish:
		r.State = goals.Review
	default:
		r.State = goals.Working
	}
	r.Wait, r.Does = "", ""
	return true
}

// stopRun ends a run for good: its turn, its card.
func (e *Engine) stopRun(g *goals.Goal, r *goals.Run, why string, now time.Time) {
	e.end(r.ID, whyStop)
	if r.Card != "" {
		_, _ = cards.Withdraw(e.cfg.Home, r.Card, "the run was stopped", now)
	}
	r.State, r.Ended, r.Card, r.Wait, r.Does, r.Inbox = goals.Ended, now.UTC(), "", "", "", nil
	r.Logf(now, "stopped: %s", why)
	g.CloseCard = ""
}

// entry is a run's crew run.
func (e *Engine) entry(r *goals.Run) (crew.Entry, error) {
	if r.Crew == "" {
		return crew.Entry{}, errors.New("not started")
	}
	return e.store().Get(r.Crew)
}

// Worktree is where a run works, or "" before it starts.
func (e *Engine) Worktree(r goals.Run) string {
	if r.Crew == "" {
		return ""
	}
	return filepath.Join(e.store().Dir, r.Crew, "worktree")
}

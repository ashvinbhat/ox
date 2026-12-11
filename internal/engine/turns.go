package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/crew"
	"github.com/ashvinbhat/ox/internal/gitutil"
	"github.com/ashvinbhat/ox/internal/goals"
)

// A run's turns: the builder's, the fresh checker's, and putting its PR
// up. Each runs in its own goroutine; settle brings its end back under the
// engine's lock and into the goals file.

// start runs work as a run's turn at work.
func (e *Engine) start(run, kind string, work func(ctx context.Context, a *attempt)) {
	ctx, cancel := context.WithCancel(e.ctx)
	a := &attempt{run: run, kind: kind, cancel: cancel, done: make(chan struct{})}
	e.live[run] = a
	e.seen[run] = e.cfg.Now()
	go func() {
		defer close(a.done)
		defer cancel()
		work(ctx, a)
	}()
}

// settle ends a turn: the run is no longer at work, and fn records how it
// ended. While ox serve stops, nothing is recorded: the run stays as it
// was on disk and is picked up when the engine starts again.
func (e *Engine) settle(a *attempt, fn func(g *goals.Goal, r *goals.Run, now time.Time)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.live[a.run] == a {
		delete(e.live, a.run)
		delete(e.seen, a.run)
	}
	if e.ctx.Err() != nil {
		return
	}
	now := e.cfg.Now()
	_ = goals.Change(e.cfg.Home, func(f *goals.File) error {
		g, r := f.Run(a.run)
		if r == nil {
			return goals.ErrUnchanged
		}
		fn(g, r, now)
		return nil
	})
	e.changed()
	e.Kick()
}

// event is what every turn does with each event: the run isn't quiet.
func (e *Engine) event(a *attempt, ev crew.Event) {
	e.mu.Lock()
	if e.live[a.run] == a {
		e.seen[a.run] = e.cfg.Now()
		e.events[a.run]++
	}
	step := ev.Kind == crew.KindStep && a.kind == kindBuild
	if step {
		e.stepDone(a, ev.Text)
	}
	e.mu.Unlock()
	e.changed()
}

// stepDone records a step the builder finished, and pauses the run there
// when the off switch is on or its goal was parked.
func (e *Engine) stepDone(a *attempt, text string) {
	num, found, _ := strings.Cut(text, ": ")
	n, _ := strconv.Atoi(num)
	_ = goals.Change(e.cfg.Home, func(f *goals.File) error {
		_, r := f.Run(a.run)
		if r == nil {
			return goals.ErrUnchanged
		}
		if n < 1 || n > len(r.Steps) {
			n = r.Step + 1
		}
		if n > len(r.Steps) {
			return goals.ErrUnchanged
		}
		for len(r.Results) < n {
			r.Results = append(r.Results, "")
		}
		r.Results[n-1] = found
		if n > r.Step {
			r.Step = n
		}
		if r.Step >= len(r.Steps) {
			r.Step = len(r.Steps) - 1 // the last step ends with the turn
		}
		return nil
	})
	if a.pause && a.why == "" {
		a.why = whyPause
		a.cancel()
	}
}

// launchBuild starts a builder's turn: its first, with the brief; one
// carrying his answer or messages on (the inbox); or, after ox serve
// restarted, one picking the run up where it was.
func (e *Engine) launchBuild(g *goals.Goal, r *goals.Run, now time.Time) {
	agent, err := e.cfg.Agent(r.Agent)
	if err != nil {
		e.wait(g, r, now, doesFailed, fmt.Sprintf("Run %d can't start on %s. Try again?", r.N, agentName(r.Agent)), err.Error(), optRetry, optStop)
		return
	}
	var ent crew.Entry
	if r.Crew == "" {
		b := runBrief(*g, *r)
		b.Profile = e.profile(g.Repo)
		b.BaseBranch = freshBase(g.Repo, g.Base)
		ent, err = crew.Prepare(crew.Job{Store: e.store(), Agent: agent, Policy: e.cfg.Policy, Brief: b})
		if err == nil {
			r.Crew = ent.ID
			r.Logf(now, "its worktree starts from %s at %s", ent.Base, shortSHA(ent.BaseSHA))
		}
	} else {
		ent, err = e.entry(r)
		if err == nil {
			err = e.cfg.Policy.AgentAllowed(ent.Repo, agent.Name())
		}
	}
	if err != nil {
		e.wait(g, r, now, doesFailed, fmt.Sprintf("Run %d can't start. Try again?", r.N), err.Error(), optRetry, optStop)
		return
	}
	note := strings.Join(r.Inbox, "\n\n")
	r.Inbox = nil
	turn := crew.Turn{Agent: agent}
	switch {
	case r.Session != "" && note != "":
		turn.Resume, turn.Prompt = r.Session, note
	case r.Session != "":
		turn.Resume, turn.Prompt = r.Session, fmt.Sprintf("ox restarted while you worked. Carry on from step %d toward the brief.", r.Step+1)
	case note != "":
		turn.Prompt = ent.Brief.Prompt() + "\n" + note
	}
	e.start(r.ID, kindBuild, func(ctx context.Context, a *attempt) {
		turn.OnEvent = func(ev crew.Event) { e.event(a, ev) }
		rep, err := crew.Attempt(ctx, ent, turn)
		if err != nil && rep.Error == "" {
			rep.Status, rep.Error = crew.StatusFailed, err.Error()
		}
		e.settle(a, func(g *goals.Goal, r *goals.Run, now time.Time) { e.built(a, rep, g, r, now) })
	})
}

// built is how a builder's turn ended.
func (e *Engine) built(a *attempt, rep crew.Report, g *goals.Goal, r *goals.Run, now time.Time) {
	if rep.Session != "" {
		r.Session = rep.Session
	}
	r.His = addHis(r.His, rep.His)
	switch a.why {
	case whyStop, whyFly:
		return
	case whyPause:
		if r.State != goals.Working {
			return
		}
		if rep.Status == crew.StatusDone && len(r.Inbox) == 0 {
			r.Step = len(r.Steps)
		}
		if rep.Status != crew.StatusAsked {
			r.State = goals.Paused
			r.Logf(now, "paused after step %d: %s", min(r.Step, len(r.Steps)), pauseWhy(e.offNow()))
			return
		}
		// it asked as it reached the step: the question stands, with its card
	case whyRestart:
		if r.State != goals.Working {
			return
		}
		if r.Restarts < MaxRestarts {
			r.Restarts++
			r.Logf(now, "quiet for %s, restarted at step %d with its brief", shortDur(e.cfg.Quiet), r.Step+1)
			r.Session = ""
			r.Inbox = append(r.Inbox, restartNote(*r))
			e.launchBuild(g, r, now)
			return
		}
		r.Logf(now, "quiet again after %d restarts: a card for you", MaxRestarts)
		e.wait(g, r, now, doesStuck, fmt.Sprintf("Run %d went quiet %d times. Restart it, or stop it?", r.N, MaxRestarts+1), "", optRestart, optStop)
		return
	}
	if r.State != goals.Working {
		return
	}
	switch rep.Status {
	case crew.StatusAsked:
		r.State, r.Wait, r.Does = goals.Waiting, rep.Ask.Question, doesAsk
		kind := cards.Call
		if rep.Ask.Kind == "Fact" {
			kind = cards.Fact
		}
		r.Card = e.raise(g, r, cards.Card{Kind: kind, Question: rep.Ask.Question, Pick: rep.Ask.Pick, Options: rep.Ask.Options,
			Go: "Sends your answer to the run, which carries on.", Undo: "Message the run before it acts."}, now)
		r.Logf(now, "asked you at step %d", r.Step+1)
	case crew.StatusDone:
		if len(r.Inbox) > 0 {
			e.launchBuild(g, r, now)
			return
		}
		r.Step = len(r.Steps)
		if a.pause {
			r.State = goals.Paused
			r.Logf(now, "paused before the fresh check: %s", pauseWhy(e.offNow()))
			return
		}
		r.State = goals.Checking
		e.launchCheck(g, r, now)
	default:
		why := firstLine(rep.Error)
		if rep.Status == crew.StatusFailed && strings.TrimSpace(rep.Summary) != "" {
			why = strings.TrimSuffix(clipText(rep.Summary, 300), ".") // its own account says what's in the way
		}
		if why == "" {
			why = string(rep.Status)
		}
		r.Logf(now, "its turn ended short: %s", why)
		e.wait(g, r, now, doesFailed, fmt.Sprintf("Run %d stopped short. Try again?", r.N), why, optRetry, optStop)
	}
}

// offNow reads the off switch.
func (e *Engine) offNow() bool {
	f, _ := goals.Load(e.cfg.Home)
	return f.Off.On
}

// wait puts a run in front of him: a card with his options, and what his
// answer does. The question is a plain headline; why, the raw error or
// the check's words, folds under it in full.
func (e *Engine) wait(g *goals.Goal, r *goals.Run, now time.Time, does, question, why string, options ...string) {
	e.waitDetail(g, r, now, does, question, why, "", options...)
}

// waitDetail is wait with what lies behind the question folded under the
// card's Details: the command that failed and what it said.
func (e *Engine) waitDetail(g *goals.Goal, r *goals.Run, now time.Time, does, question, why, detail string, options ...string) {
	r.State, r.Wait, r.Does = goals.Waiting, question, does
	r.Card = e.raise(g, r, cards.Card{Kind: cards.Call, Question: question, Full: strings.TrimSpace(why), Detail: detail, Go: goWords(does), Undo: "Stop the run from its page.", Options: options}, now)
}

func goWords(does string) string {
	switch does {
	case doesStuck:
		return "Restarts the run at its step, with its brief."
	case doesCheck:
		return "Sends what the fresh check found back to the run, to fix."
	case doesPublish:
		return "Tries to put the PR up again."
	}
	return "Carries the run on from its step."
}

// restartNote is what a restarted run is told after its brief.
func restartNote(r goals.Run) string {
	return fmt.Sprintf("An earlier turn on this run went quiet at step %d and was stopped. The worktree holds its changes so far: look at them first, then carry on from step %d.", r.Step+1, r.Step+1)
}

// fixNote sends a failed fresh check back to the builder: what it found,
// never how the builder got there.
func fixNote(r goals.Run) string {
	if len(r.Checks) == 0 {
		return "The fresh check failed. Run the tests, fix what fails, then end with your report."
	}
	c := r.Checks[len(r.Checks)-1]
	s := "A fresh check of your change failed. It said: " + c.Summary
	if c.Tail != "" {
		s += "\n\nThe end of its test output:\n" + c.Tail
	}
	return s + "\n\nFix what it found, run the tests, then end with your report."
}

// runBrief is a run's brief as its agent reads it: what the run does, its
// steps, and the goal around it.
func runBrief(g goals.Goal, r goals.Run) crew.Brief {
	ctx := fmt.Sprintf("This is run %d of the goal %q. Do only this run's steps: earlier runs did other parts of the goal, and later runs will do the rest.\nThe goal's end state: %s\nDone when: %s\n\nThe goal's brief, for background:\n%s", r.N, g.Title, g.EndState, g.DoneWhen, g.Brief)
	if r.Brief != "" {
		ctx += "\n\nThis run's brief:\n" + r.Brief
	}
	return crew.Brief{Goal: r.Title, DoneWhen: []string{"Every step below is done, with the tests that cover it passing."},
		Steps: r.Steps, Asks: true, Context: ctx, Repo: g.Repo, BaseBranch: g.Base}
}

// launchCheck starts the fresh check: a checker in a worktree of its own
// at the builder's branch, told only the brief and where the diff starts.
// It runs on Codex when Codex runs on his sign-in, else a fresh Claude.
func (e *Engine) launchCheck(g *goals.Goal, r *goals.Run, now time.Time) {
	builder, err := e.entry(r)
	if err != nil {
		e.wait(g, r, now, doesFailed, fmt.Sprintf("Run %d can't be checked. Try again?", r.N), err.Error(), optRetry, optStop)
		return
	}
	name := "claude"
	if e.cfg.Policy.CodexReady() == nil {
		name = "codex"
	}
	agent, err := e.cfg.Agent(name)
	if err != nil && name == "codex" {
		name = "claude"
		agent, err = e.cfg.Agent(name)
	}
	var ent crew.Entry
	p := e.profile(g.Repo)
	if err == nil {
		ent, err = crew.Prepare(crew.Job{Store: e.store(), Agent: agent, Policy: e.cfg.Policy,
			Brief: crew.Brief{Goal: "Fresh check: " + r.Title, Repo: builder.Repo, BaseBranch: builder.Branch, DoneWhen: []string{g.DoneWhen}, Profile: p}})
	}
	if err != nil {
		e.wait(g, r, now, doesFailed, fmt.Sprintf("Run %d's fresh check can't start. Try again?", r.N), err.Error(), optRetry, optStop)
		return
	}
	r.Checks = append(r.Checks, goals.Check{Agent: name, Crew: ent.ID, Started: now.UTC()})
	r.Logf(now, "fresh check started on %s, which never sees the builder's notes", agentName(name))
	in := checkInput(*g, *r, builder.BaseSHA)
	in.Profile = p
	prompt := CheckPrompt(in)
	e.start(r.ID, kindCheck, func(ctx context.Context, a *attempt) {
		rep, err := crew.Attempt(ctx, ent, crew.Turn{Agent: agent, Prompt: prompt, NoCommit: true, OnEvent: func(ev crew.Event) { e.event(a, ev) }})
		if err != nil && rep.Error == "" {
			rep.Status, rep.Error = crew.StatusFailed, err.Error()
		}
		e.settle(a, func(g *goals.Goal, r *goals.Run, now time.Time) { e.checked(a, rep, passLine(p), g, r, now) })
	})
}

// passLine is the profile's pass line, or "".
func passLine(p *crew.Profile) string {
	if p == nil {
		return ""
	}
	return p.Pass
}

// checked is how a fresh check ended: passed, the PR goes up; failed, the
// builder gets what it found, twice at most, then he does. With a pass
// line, the check passes only when its last test output held that line,
// whatever the checker said or the exit code was.
func (e *Engine) checked(a *attempt, rep crew.Report, pass string, g *goals.Goal, r *goals.Run, now time.Time) {
	if len(r.Checks) == 0 || a.why == whyStop || a.why == whyFly {
		return
	}
	c := &r.Checks[len(r.Checks)-1]
	c.Ended = now.UTC()
	c.Summary, c.Tail = rep.Summary, rep.TestTail
	if rep.Error != "" && rep.Summary == "" {
		c.Summary = firstLine(rep.Error)
	}
	if a.why == whyPause || r.State != goals.Checking {
		c.Summary = "stopped before it finished"
		if r.State == goals.Checking {
			r.State = goals.Paused
		}
		return
	}
	r.His = addHis(r.His, rep.His)
	c.Passed = rep.Status == crew.StatusDone
	if c.Passed && pass != "" && !rep.PassLine {
		c.Passed = false
		c.Summary = strings.TrimSpace(fmt.Sprintf("No test output held the line %q, so the tests didn't pass. %s", pass, c.Summary))
	}
	if c.Passed {
		r.Logf(now, "fresh check passed on %s", agentName(c.Agent))
		r.Step = len(r.Steps) + 1
		if a.pause || e.offNow() || g.State == goals.Parked {
			r.State = goals.Paused
			r.Logf(now, "paused before the PR: %s", pauseWhy(e.offNow()))
			return
		}
		r.State = goals.Review
		e.launchPublish(g, r, now)
		return
	}
	r.Logf(now, "fresh check failed on %s: %s", agentName(c.Agent), clipText(c.Summary, 200))
	if r.Fixes < MaxFixes {
		r.Fixes++
		r.State = goals.Working
		r.Inbox = append(r.Inbox, fixNote(*r))
		e.launchBuild(g, r, now)
		return
	}
	e.wait(g, r, now, doesCheck, fmt.Sprintf("The fresh check failed %d times on run %d. Fix it again?", MaxFixes+1, r.N), c.Summary, optFix, optStop)
}

// launchPublish puts a run's PR up, then raises its Merge card. A failed
// try is tried again, PublishTries in all, before he's asked.
func (e *Engine) launchPublish(g *goals.Goal, r *goals.Run, now time.Time) {
	ent, err := e.entry(r)
	if err == nil && e.cfg.Publish == nil {
		err = errors.New("ox serve can't put PRs up here")
	}
	if err != nil {
		r.Logf(now, "couldn't put the PR up: %s", firstLine(err.Error()))
		e.publishFailed(g, r, now, 0, err)
		return
	}
	p := e.profile(g.Repo)
	title := r.Title
	if p != nil && p.PRTitle != "" {
		if strings.Contains(p.PRTitle, "{ticket}") && g.Ticket == "" {
			g.Ticket = ticketIn(*g)
		}
		if strings.Contains(p.PRTitle, "{ticket}") && g.Ticket == "" {
			e.askTicket(g, r, p.PRTitle, now)
			return
		}
		title = prTitle(p.PRTitle, g.Ticket, r.Title)
	}
	pr := PR{Repo: ent.Repo, Worktree: ent.Worktree, Branch: ent.Branch, Base: strings.TrimPrefix(ent.Base, "origin/"), Title: title, Body: prBody(*g, *r, p)}
	e.start(r.ID, kindPublish, func(ctx context.Context, a *attempt) {
		url, errs, held := e.publish(ctx, a, pr)
		e.settle(a, func(g *goals.Goal, r *goals.Run, now time.Time) {
			if a.why != "" || r.State != goals.Review {
				return
			}
			for i, err := range errs {
				r.Logf(now, "PR try %d of %d failed: %s", i+1, PublishTries, firstLine(err.Error()))
			}
			switch {
			case url == "" && held:
				r.State = goals.Paused
				r.Logf(now, "paused before the PR: %s", pauseWhy(e.offNow()))
				return
			case url == "":
				if len(errs) > 0 {
					e.publishFailed(g, r, now, len(errs), errs[len(errs)-1])
				}
				return
			}
			r.PR, r.Does, r.Wait = url, doesMerge, "Merge it on GitHub"
			r.Logf(now, "PR up: %s", url)
			r.Card = e.raise(g, r, mergeCard(*r), now)
		})
	})
}

// publish tries to put the PR up, PublishTries times at most, pausing
// between tries, and returns each failed try's error. It stops, held, when
// the off switch went on or the goal was parked since the last try.
func (e *Engine) publish(ctx context.Context, a *attempt, pr PR) (url string, errs []error, held bool) {
	pause := e.cfg.RetryAfter
	for {
		url, err := e.cfg.Publish.Publish(ctx, pr)
		if err == nil {
			return url, errs, false
		}
		errs = append(errs, err)
		if len(errs) >= PublishTries {
			return "", errs, false
		}
		select {
		case <-ctx.Done():
			return "", errs, false
		case <-time.After(pause):
		}
		if e.held(a) {
			return "", errs, true
		}
		pause *= 2
	}
}

// held says whether a turn should stop at its next chance: the off switch
// is on, or its goal was parked.
func (e *Engine) held(a *attempt) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return a.pause
}

// publishFailed asks him once the PR won't go up: a plain headline, with
// the command that failed and what it said folded under Details.
func (e *Engine) publishFailed(g *goals.Goal, r *goals.Run, now time.Time, tries int, err error) {
	q := fmt.Sprintf("Run %d's PR didn't go up. Try again?", r.N)
	if tries > 1 {
		q = fmt.Sprintf("Run %d's PR didn't go up after %d tries. Try again?", r.N, tries)
	}
	e.waitDetail(g, r, now, doesPublish, q, "", failDetail(err), optRetry, optStop)
}

// failDetail is a failure as Details shows it: the command that ran and
// all it said, or the error when no command ran.
func failDetail(err error) string {
	var ce *CmdError
	if errors.As(err, &ce) {
		out := []rune(strings.TrimSpace(ce.Out))
		if len(out) > 4000 {
			out = append(out[:3999], '…')
		}
		return "Ran: " + ce.Line + "\n\nIt said:\n" + string(out)
	}
	return err.Error()
}

// mergeCard is a run's Merge card. Its Go opens the PR on GitHub, where he
// merges: ox never merges.
func mergeCard(r goals.Run) cards.Card {
	pick := "Merge: the fresh check passed."
	if n := len(r.Checks); n > 0 && r.Checks[n-1].Passed {
		pick = fmt.Sprintf("Merge: the fresh check passed on %s.", agentName(r.Checks[n-1].Agent))
	}
	return cards.Card{Kind: cards.Merge, Question: fmt.Sprintf("Merge run %d: %s?", r.N, r.Title), Link: r.PR, Pick: pick,
		Go: "Opens the PR on GitHub, where you merge. ox never merges.", Undo: "Nothing to undo until you merge."}
}

// prBody is a run's PR description: what it does, the check, and what's
// his to run before he merges.
func prBody(g goals.Goal, r goals.Run, p *crew.Profile) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Run %d of the goal **%s**.\n\n**End state:** %s\n\n", r.N, g.Title, g.EndState)
	if r.Brief != "" {
		fmt.Fprintf(&b, "%s\n\n", r.Brief)
	}
	b.WriteString("**Steps**\n")
	for i, s := range r.Steps {
		fmt.Fprintf(&b, "%d. %s\n", i+1, s)
	}
	if n := len(r.Checks); n > 0 {
		c := r.Checks[n-1]
		fmt.Fprintf(&b, "\n**Fresh check** (%s, which never saw the builder's notes): %s\n", agentName(c.Agent), c.Summary)
	}
	if his := yours(p, r); len(his) > 0 {
		b.WriteString("\n**Yours to run** (ox never runs these):\n")
		for _, h := range his {
			fmt.Fprintf(&b, "- %s\n", h)
		}
	}
	b.WriteString("\nPut up by ox's engine. ox never merges: you do, here.\n")
	return b.String()
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return clipText(line, 200)
}

func clipText(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func shortDur(d time.Duration) string {
	n, unit := int(d.Seconds()), "second"
	switch {
	case d >= time.Hour && d%time.Hour == 0:
		n, unit = int(d.Hours()), "hour"
	case d >= time.Minute && d%time.Minute == 0:
		n, unit = int(d.Minutes()), "minute"
	}
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

// fetchFor bounds the fetch before a run's worktree is cut.
const fetchFor = 20 * time.Second

// freshBase is the ref a run's worktree starts from: origin's copy of the
// base branch, fetched now, so a run starts from what earlier runs merged
// on GitHub; the local branch when the repo has no origin or the fetch
// fails. An empty base is the repo's current branch.
func freshBase(repo, base string) string {
	if base == "" {
		b, err := gitutil.CurrentBranch(repo)
		if err != nil {
			return ""
		}
		base = b
	}
	if strings.HasPrefix(base, "origin/") {
		return base
	}
	ctx, cancel := context.WithTimeout(context.Background(), fetchFor)
	defer cancel()
	fetch := exec.CommandContext(ctx, "git", "-C", repo, "fetch", "--quiet", "origin", base)
	fetch.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if fetch.Run() != nil {
		return base
	}
	if _, err := gitutil.RunOutput(repo, "rev-parse", "--verify", "--quiet", "origin/"+base+"^{commit}"); err != nil {
		return base
	}
	return "origin/" + base
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

package crew

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ashvinbhat/ox/internal/gitutil"
	"github.com/ashvinbhat/ox/internal/usage"
)

// Job is one crew run to execute.
type Job struct {
	Store   Store
	Agent   Agent
	Policy  Policy
	Brief   Brief
	OnEvent func(Event) // called with each event once it's logged; may be nil
	Usage   usage.Store // where the run's capacity readings and cost go
}

// Execute runs one crew member end to end: Prepare, then one Attempt.
func Execute(ctx context.Context, j Job) (Entry, error) {
	e, err := Prepare(j)
	if err != nil {
		return e, err
	}
	rep, err := Attempt(ctx, e, Turn{Agent: j.Agent, OnEvent: j.OnEvent, Usage: j.Usage})
	e.Report = &rep
	return e, err
}

// Prepare checks the brief and the policy before anything else, then makes
// the run's folder and cuts its worktree from the base: branch crew/<id>.
// The run starts with Attempt; a goal's run takes several, all in this one
// worktree.
func Prepare(j Job) (Entry, error) {
	b := j.Brief
	if err := b.Validate(); err != nil {
		return Entry{}, err
	}
	repo, err := repoRoot(b.Repo)
	if err != nil {
		return Entry{}, err
	}
	b.Repo = repo
	if err := j.Policy.AgentAllowed(repo, j.Agent.Name()); err != nil {
		return Entry{}, err
	}
	if b.BaseBranch == "" {
		if b.BaseBranch, err = gitutil.CurrentBranch(repo); err != nil {
			return Entry{}, err
		}
	}
	baseSHA, err := gitutil.RunOutput(repo, "rev-parse", "--verify", "--quiet", b.BaseBranch+"^{commit}")
	if err != nil {
		return Entry{}, fmt.Errorf("base %q isn't a commit in %s", b.BaseBranch, repo)
	}

	now := time.Now()
	id := newID(now)
	if b.ID == "" {
		b.ID = id
	}
	dir := filepath.Join(j.Store.Dir, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Entry{}, err
	}
	info := Info{
		ID: id, Agent: j.Agent.Name(), Repo: repo,
		Base: b.BaseBranch, BaseSHA: strings.TrimSpace(baseSHA),
		Branch: "crew/" + id, Worktree: filepath.Join(dir, "worktree"),
		PID: os.Getpid(), Started: now,
	}
	e := Entry{Info: info, Dir: dir, Brief: b}
	if err := writeJSON(filepath.Join(dir, "brief.json"), b); err != nil {
		return e, err
	}
	if err := writeJSON(filepath.Join(dir, "run.json"), info); err != nil {
		return e, err
	}
	if err := gitutil.CreateWorktreeFromRef(repo, info.Worktree, info.Branch, info.BaseSHA); err != nil {
		return e, err
	}
	note := oxEvent(KindNote, fmt.Sprintf("worktree on %s from %s at %s", info.Branch, b.BaseBranch, short(info.BaseSHA)))
	if err := appendEvents(dir, note); err != nil {
		return e, err
	}
	if j.OnEvent != nil {
		j.OnEvent(note)
	}
	return e, nil
}

// Turn is one go of an agent in a prepared run: the brief's prompt the
// first time, or Prompt (his answer, his message, a restart note, a
// failed check) carrying Resume's session on when the agent can.
type Turn struct {
	Agent   Agent
	Prompt  string
	Resume  string
	OnEvent func(Event)
	// NoCommit leaves the worktree as the agent left it: a fresh checker's
	// turn, which only reads and runs.
	NoCommit bool
	// Usage is where the turn's capacity readings and cost go.
	Usage usage.Store
}

// Attempt runs one turn of an agent in e's worktree, appending every event
// to the run's events.jsonl, then settles: it lists the files changed
// against the base, flags any outside stay-inside, commits them once the
// agent reports done, and writes the report. A run that stopped to ask
// commits nothing: the next turn carries on in the same worktree.
func Attempt(ctx context.Context, e Entry, t Turn) (Report, error) {
	log, err := os.OpenFile(filepath.Join(e.Dir, "events.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return Report{}, err
	}
	defer log.Close()
	emit := func(ev Event) {
		line, _ := json.Marshal(ev)
		log.Write(append(line, '\n'))
		if t.OnEvent != nil {
			t.OnEvent(ev)
		}
	}
	now := time.Now()
	var rep Report
	run, err := t.Agent.Start(ctx, Spec{Brief: e.Brief, Workdir: e.Worktree, Dir: e.Dir, Prompt: t.Prompt, Resume: t.Resume, Usage: t.Usage})
	if err != nil {
		rep = Report{Status: StatusFailed, Error: err.Error(), Agent: t.Agent.Name(), Unsure: []string{}, Started: now, Finished: time.Now()}
		emit(oxEvent(KindError, firstLine(err.Error())))
	} else {
		for ev := range run.Events() {
			emit(ev)
		}
		rep = run.Wait()
	}
	if !t.NoCommit {
		for _, ev := range settle(e.Info, e.Brief, &rep) {
			emit(ev)
		}
	}
	return rep, writeJSON(filepath.Join(e.Dir, "report.json"), rep)
}

// appendEvents adds ox's own events to a run's log.
func appendEvents(dir string, evs ...Event) error {
	f, err := os.OpenFile(filepath.Join(dir, "events.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	for _, ev := range evs {
		line, _ := json.Marshal(ev)
		if _, err := f.Write(append(line, '\n')); err != nil {
			return err
		}
	}
	return nil
}

// Log adds a line of ox's own to a run's events: the engine restarting it,
// say.
func (e Entry) Log(kind Kind, text string) error {
	return appendEvents(e.Dir, oxEvent(kind, text))
}

// settle lists what the run changed and, when the agent reported done,
// commits it. ox commits, not the agent: the sandbox keeps the agent out of
// the repo's .git. Hooks are off for that commit, since the worktree's
// content (a .husky folder, say) is the agent's.
func settle(info Info, b Brief, rep *Report) []Event {
	wt := info.Worktree
	if err := gitutil.Run(wt, "add", "-A"); err != nil {
		rep.Unsure = append(rep.Unsure, "ox couldn't stage the changes: "+gitErr(err))
		return []Event{oxEvent(KindError, "couldn't stage the changes")}
	}
	out, _ := gitutil.RunOutput(wt, "diff", "--cached", "--name-only", info.BaseSHA)
	rep.Changed = []string{}
	for _, f := range strings.Split(strings.TrimSpace(out), "\n") {
		if f != "" {
			rep.Changed = append(rep.Changed, f)
		}
	}
	for _, f := range outside(rep.Changed, info.Repo, b.StayInside) {
		rep.Unsure = append(rep.Unsure, "changed outside stay-inside: "+f)
	}
	if rep.Status != StatusDone {
		return nil
	}
	var evs []Event
	if gitutil.HasUncommittedChanges(wt) {
		msg := fmt.Sprintf("%s\n\nox crew run %s (%s)", b.Goal, info.ID, info.Agent)
		if err := gitutil.Run(wt, "-c", "core.hooksPath=/dev/null", "commit", "--no-verify", "-q", "-m", msg); err != nil {
			rep.Unsure = append(rep.Unsure, "ox couldn't commit the changes: "+gitErr(err))
			return []Event{oxEvent(KindError, "couldn't commit the changes")}
		}
		files := "files"
		if len(rep.Changed) == 1 {
			files = "file"
		}
		evs = append(evs, oxEvent(KindNote, fmt.Sprintf("committed %d %s", len(rep.Changed), files)))
	} else {
		evs = append(evs, oxEvent(KindNote, "no changes to commit"))
	}
	if head, err := gitutil.RunOutput(wt, "rev-parse", "HEAD"); err == nil && strings.TrimSpace(head) != info.BaseSHA {
		rep.Commit = strings.TrimSpace(head)
	}
	return evs
}

// outside lists the changed files under none of the stay-inside paths.
func outside(changed []string, repo string, stay []string) []string {
	if len(stay) == 0 {
		return nil
	}
	var roots []string
	for _, p := range stay {
		if filepath.IsAbs(p) {
			if r, err := filepath.Rel(repo, p); err == nil {
				p = r
			}
		}
		p = strings.Trim(filepath.ToSlash(filepath.Clean(p)), "/")
		if p == "" || p == "." {
			return nil
		}
		roots = append(roots, p)
	}
	var out []string
	for _, f := range changed {
		in := false
		for _, r := range roots {
			if f == r || strings.HasPrefix(f, r+"/") {
				in = true
				break
			}
		}
		if !in {
			out = append(out, f)
		}
	}
	return out
}

func repoRoot(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	top, err := gitutil.RunOutput(abs, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("%s isn't a git repo", path)
	}
	return strings.TrimSpace(top), nil
}

func oxEvent(kind Kind, text string) Event {
	return Event{Time: time.Now(), Kind: kind, Text: text}
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func gitErr(err error) string {
	return clip(strings.Join(strings.Fields(err.Error()), " "), 300)
}

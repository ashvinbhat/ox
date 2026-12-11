// Package goals keeps goals and their runs: one file,
// ~/.ox/goals/goals.json, changed under filelock.With.
//
// A goal has one end state. Its steps are runs, each in its own worktree,
// on Claude or Codex. A goal starts as a Start card holding its brief; Go
// approves the brief and starts its first run. The engine
// (internal/engine) moves runs along and keeps their state here, so a
// restart of ox serve loses nothing. The off switch lives here too: while
// it's on, every run pauses at its next step and nothing new starts.
package goals

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ashvinbhat/ox/internal/filelock"
)

// State is where a goal stands.
type State string

const (
	Active  State = "active"
	Parked  State = "parked"
	Done    State = "done"
	Stopped State = "stopped"
	// Closed is a parked goal he closed in the Friday review: its
	// branches, worktrees and notes stay, and Reopen parks it again.
	Closed State = "closed"
)

// Ended says whether a goal is over: done, stopped or closed.
func (s State) Ended() bool { return s == Done || s == Stopped || s == Closed }

// RunState is where a run stands.
type RunState string

const (
	Queued   RunState = "queued"   // not started: its Start card, the runs before it, or the off switch
	Working  RunState = "working"  // its agent is at work
	Waiting  RunState = "waiting"  // on his card
	Checking RunState = "checking" // the fresh check runs
	Paused   RunState = "paused"   // stopped at a step: the off switch, or the goal parked
	Flying   RunState = "flying"   // he steers it in its own chat
	Review   RunState = "review"   // its PR is up and a Merge card waits
	RunDone  RunState = "done"     // its PR merged
	Ended    RunState = "stopped"  // stopped for good
)

// Live says whether a run still has work ahead.
func (s RunState) Live() bool { return s != RunDone && s != Ended }

// Mode is who drives a run: the engine, or him.
type Mode string

const (
	Autopilot Mode = "autopilot"
	Fly       Mode = "fly"
)

// Agents a run works on.
var Agents = []string{"claude", "codex"}

// Goal is one end state and the runs that get there.
type Goal struct {
	ID       string `json:"id"`
	Track    string `json:"track,omitempty"`
	Title    string `json:"title"`
	EndState string `json:"endState"`
	DoneWhen string `json:"doneWhen"`
	Brief    string `json:"brief"`
	Repo     string `json:"repo"`           // where its runs work
	Base     string `json:"base,omitempty"` // the branch they start from; the repo's current one when empty
	Agent    string `json:"agent"`          // its runs' agent unless a run names one
	// Card is its Start card; Approved is when he said Go to the brief.
	Card     string    `json:"card,omitempty"`
	Approved time.Time `json:"approved,omitzero"`
	Task     int       `json:"task,omitempty"`    // its yoke task
	Threads  []string  `json:"threads,omitempty"` // desktop threads its task names
	State    State     `json:"state"`
	Why      string    `json:"why,omitempty"` // why it was parked, stopped or closed
	// CloseCard asks him to close the goal once every run is done.
	CloseCard string `json:"closeCard,omitempty"`
	// Parked is when it was last parked; ClosedCards the cards closing it
	// withdrew, which Reopen puts back.
	Parked      time.Time `json:"parked,omitzero"`
	ClosedCards []string  `json:"closedCards,omitempty"`
	// Quick marks a quick: his one line is its brief, and it gets one run.
	// Grew is a quick that became a goal.
	Quick   bool      `json:"quick,omitempty"`
	Grew    *Grew     `json:"grew,omitempty"`
	Runs    []Run     `json:"runs"`
	Created time.Time `json:"created"`
	Updated time.Time `json:"updated"`
}

// Grew is a quick that became a goal: when, why, and the run his Go on its
// new Start card starts.
type Grew struct {
	At  time.Time `json:"at"`
	Why string    `json:"why"`
	Run int       `json:"run"`
}

// StartsOnGo says whether his Go on the goal's Start card starts run r: its
// first run, or the run a quick that grew waits to start.
func (g Goal) StartsOnGo(r Run) bool {
	return r.N == 1 || g.Grew != nil && r.N == g.Grew.Run
}

// Key is the goal's key on its cards: one open card per key.
func (g Goal) Key() string { return Key(g.ID) }

// Key is a goal's key on cards.
func Key(id string) string { return "goal:" + id }

// Run is one step of a goal, in its own worktree.
type Run struct {
	ID    string   `json:"id"` // g3-2: the goal, then which run
	N     int      `json:"n"`
	Title string   `json:"title"` // what this run does, in a line
	Brief string   `json:"brief,omitempty"`
	Steps []string `json:"steps,omitempty"`
	Agent string   `json:"agent"`
	After bool     `json:"after,omitempty"` // starts once the runs before it are done
	Mode  Mode     `json:"mode"`
	State RunState `json:"state"`
	// Step is the step it's on, from 0; Results what each step it finished
	// found.
	Step    int      `json:"step"`
	Results []string `json:"results,omitempty"`
	Answers []Answer `json:"answers,omitempty"`
	Crew    string   `json:"crew,omitempty"`    // its crew run: folder, worktree, events
	Session string   `json:"session,omitempty"` // the agent session that carries on
	// Restarts counts the engine's restarts of a quiet run since he last
	// said; at the cap the next one is a card.
	Restarts int `json:"restarts"`
	// Card is the card it waits on; Wait says what for, Does what his
	// answer does.
	Card  string   `json:"card,omitempty"`
	Wait  string   `json:"wait,omitempty"`
	Does  string   `json:"does,omitempty"`
	Inbox []string `json:"inbox,omitempty"` // his messages, sent when its turn ends
	Log   []Line   `json:"log,omitempty"`   // the engine's: started, restarted, why
	// Checks are the fresh checks run on it; Fixes the turns it got to fix
	// a failed one.
	Checks []Check `json:"checks,omitempty"`
	Fixes  int     `json:"fixes"`
	PR     string  `json:"pr,omitempty"`
	Chat   string  `json:"chat,omitempty"` // his chat with it while he flies it
	// Go is when he said Go to starting it: the goal's Start card for its
	// first run, the run's own Start card for the rest.
	Go      time.Time `json:"go,omitzero"`
	Created time.Time `json:"created"`
	Started time.Time `json:"started,omitzero"`
	Ended   time.Time `json:"ended,omitzero"`
}

// Line is one line of the engine's log on a run.
type Line struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

// Answer is a card he answered for a run, at the step it asked on.
type Answer struct {
	Card     string    `json:"card"`
	Question string    `json:"question"`
	Answer   string    `json:"answer"`
	Step     int       `json:"step"`
	At       time.Time `json:"at"`
}

// Check is one fresh check: which agent ran it, its crew run, and whether
// it passed.
type Check struct {
	Agent   string    `json:"agent"`
	Crew    string    `json:"crew,omitempty"`
	Passed  bool      `json:"passed"`
	Summary string    `json:"summary,omitempty"`
	Tail    string    `json:"tail,omitempty"` // the end of the tests it ran
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended,omitzero"`
}

// Off is the off switch.
type Off struct {
	On    bool      `json:"on"`
	Since time.Time `json:"since,omitzero"`
	By    string    `json:"by,omitempty"` // where it was pressed: today, a goal, a run, drover, cli
}

// File is every goal, and the off switch.
type File struct {
	Next  int    `json:"next"`
	Off   Off    `json:"off"`
	Goals []Goal `json:"goals"`
}

// Dir is where goals live under OX_HOME.
func Dir(oxHome string) string { return filepath.Join(oxHome, "goals") }

func path(oxHome string) string     { return filepath.Join(Dir(oxHome), "goals.json") }
func lockPath(oxHome string) string { return filepath.Join(Dir(oxHome), "lock") }

// ErrNotFound is a goal or run that isn't there.
var ErrNotFound = errors.New("there's no such goal or run")

// Load reads every goal. Writes replace the file whole.
func Load(oxHome string) (File, error) {
	var f File
	b, err := os.ReadFile(path(oxHome))
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return f, fmt.Errorf("read %s: %w", path(oxHome), err)
	}
	return f, nil
}

// ErrUnchanged, returned by a Change's fn, leaves the file as it was.
var ErrUnchanged = errors.New("nothing changed")

// Change reads the goals, applies fn and writes them back, holding the
// lock throughout. Nothing is written when fn fails or says ErrUnchanged,
// which Change returns as nil.
func Change(oxHome string, fn func(f *File) error) error {
	if err := os.MkdirAll(Dir(oxHome), 0o755); err != nil {
		return err
	}
	return filelock.With(lockPath(oxHome), func() error {
		f, err := Load(oxHome)
		if err != nil {
			return err
		}
		if err := fn(&f); errors.Is(err, ErrUnchanged) {
			return nil
		} else if err != nil {
			return err
		}
		b, err := json.MarshalIndent(f, "", "  ")
		if err != nil {
			return err
		}
		tmp := path(oxHome) + ".tmp"
		if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
			return err
		}
		return os.Rename(tmp, path(oxHome))
	})
}

// Goal finds a goal by id.
func (f *File) Goal(id string) *Goal {
	for i := range f.Goals {
		if f.Goals[i].ID == id {
			return &f.Goals[i]
		}
	}
	return nil
}

// Run finds a run by id, with its goal.
func (f *File) Run(id string) (*Goal, *Run) {
	gid, _, ok := strings.Cut(id, "-")
	if !ok {
		return nil, nil
	}
	g := f.Goal(gid)
	if g == nil {
		return nil, nil
	}
	for i := range g.Runs {
		if g.Runs[i].ID == id {
			return g, &g.Runs[i]
		}
	}
	return nil, nil
}

// ByCrew finds the run a crew run belongs to.
func (f *File) ByCrew(crewID string) (*Goal, *Run) {
	for i := range f.Goals {
		g := &f.Goals[i]
		for j := range g.Runs {
			if g.Runs[j].Crew == crewID {
				return g, &g.Runs[j]
			}
		}
	}
	return nil, nil
}

// Get reads one goal.
func Get(oxHome, id string) (Goal, error) {
	f, err := Load(oxHome)
	if err != nil {
		return Goal{}, err
	}
	if g := f.Goal(id); g != nil {
		return *g, nil
	}
	return Goal{}, ErrNotFound
}

// RunSpec is a run to add: what it does, and on which agent.
type RunSpec struct {
	Title string   `json:"title"`
	Brief string   `json:"brief,omitempty"`
	Steps []string `json:"steps,omitempty"`
	Agent string   `json:"agent,omitempty"`
	After bool     `json:"after,omitempty"`
}

// Limits keep a goal to what a page shows.
const (
	titleMax = 120
	fieldMax = 600
	briefMax = 10000
	stepsMax = 12
	runsMax  = 20
)

var (
	goalID  = regexp.MustCompile(`^g[0-9]{1,9}$`)
	runID   = regexp.MustCompile(`^g[0-9]{1,9}-[0-9]{1,6}$`)
	trackRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
)

// prAsk matches a line that asks for ox's own part of a run: a commit, a
// push, or its PR. It looks for an order (at the line's start, after
// punctuation, or after "and" or "then") or a claim that the PR is up, so
// a goal about PRs ("Today shows each open PR") still reads as code.
var prAsk = func() *regexp.Regexp {
	lead := `(?:^|[,;:.(*_` + "`" + `-]\s*|\b(?:and|then|finally|also)\s+)`
	art := `(?:(?:a|an|the|its|this|his|your)\s+)?(?:(?:new|draft)\s+)?`
	pr := `(?:pr|pull\s+request|merge\s+request)\b`
	return regexp.MustCompile(`(?i)` + strings.Join([]string{
		lead + `(?:open|raise|create|submit|put\s+up)\s+` + art + pr,
		lead + `put\s+` + art + pr + `\s+up\b`,
		lead + `(?:a|an|the|its)\s+(?:(?:new|draft)\s+)?` + pr + `\s+(?:is|gets|has\s+been)\s+(?:open|opened|up|raised|created|submitted)\b`,
		lead + `(?:push|commit)\s+(?:(?:the|a|its|this|your|all)\s+)?(?:branch|changes?|commits?|code|work|fix|it|to\s+(?:origin|github|main))\b`,
		`\b(?:gh\s+pr\s+create|git\s+(?:commit|push))\b`,
	}, "|"))
}()

// AsksForPR says whether a line asks for a commit, a push or a PR. ox does
// all three itself once a run's fresh check passes, so a step, end state
// or done-when that asks for one trips the run: the builder may not do it,
// and the check fails the run without it.
func AsksForPR(s string) bool { return prAsk.MatchString(s) }

// noPR refuses a line that asks for ox's own part of a run, saying what to
// write instead.
func noPR(what, line, instead string) error {
	if !AsksForPR(line) {
		return nil
	}
	return fmt.Errorf("%s asks for a commit, push or PR (%q): ox does those itself once the fresh check passes, so %s", what, line, instead)
}

// ValidID says whether id has a goal's shape: g3.
func ValidID(id string) bool { return goalID.MatchString(id) }

// ValidRunID says whether id has a goal run's shape: g3-2.
func ValidRunID(id string) bool { return runID.MatchString(id) }

// New makes a goal from what Drover or he wrote: active, its brief not yet
// approved, with its runs queued. A goal with no runs named gets one: build
// it, on its own brief.
func New(oxHome string, g Goal, runs []RunSpec, now time.Time) (Goal, error) {
	if err := g.check(); err != nil {
		return Goal{}, err
	}
	if len(runs) == 0 {
		runs = []RunSpec{{Title: g.Title}}
	}
	if len(runs) > runsMax {
		return Goal{}, fmt.Errorf("give at most %d runs", runsMax)
	}
	var out Goal
	err := Change(oxHome, func(f *File) error {
		f.Next++
		g.ID = "g" + strconv.Itoa(f.Next)
		g.State, g.Created, g.Updated = Active, now.UTC(), now.UTC()
		g.Runs = nil
		for _, rs := range runs {
			if _, err := g.addRun(rs, now); err != nil {
				return err
			}
		}
		f.Goals = append(f.Goals, g)
		out = g
		return nil
	})
	return out, err
}

func (g *Goal) check() error {
	g.Title, g.EndState, g.DoneWhen = oneLine(g.Title), oneLine(g.EndState), oneLine(g.DoneWhen)
	g.Track, g.Repo, g.Base, g.Agent = strings.TrimSpace(g.Track), strings.TrimSpace(g.Repo), strings.TrimSpace(g.Base), strings.TrimSpace(g.Agent)
	g.Brief = strings.TrimSpace(g.Brief)
	switch {
	case g.Title == "":
		return errors.New("a goal needs a title")
	case runes(g.Title) > titleMax:
		return fmt.Errorf("keep the title under %d characters", titleMax)
	case g.EndState == "":
		return errors.New("a goal needs its end state: what's true when it's done")
	case g.DoneWhen == "":
		return errors.New("a goal needs its done-when: how you'll know")
	case runes(g.EndState) > fieldMax || runes(g.DoneWhen) > fieldMax:
		return fmt.Errorf("keep the end state and done-when under %d characters", fieldMax)
	case g.Brief == "":
		return errors.New("a goal needs its brief")
	case runes(g.Brief) > briefMax:
		return fmt.Errorf("keep the brief under %d characters", briefMax)
	case g.Track != "" && !trackRe.MatchString(g.Track):
		return fmt.Errorf("track %q isn't a track's label", g.Track)
	case !filepath.IsAbs(g.Repo):
		return fmt.Errorf("repo %q isn't an absolute path", g.Repo)
	}
	if fi, err := os.Stat(g.Repo); err != nil || !fi.IsDir() {
		return fmt.Errorf("repo %s isn't a folder", g.Repo)
	}
	for _, f := range [][3]string{{"the end state", g.EndState, "say what's true of the code instead"}, {"done-when", g.DoneWhen, "name the checks that pass instead"}} {
		if err := noPR(f[0], f[1], f[2]); err != nil {
			return err
		}
	}
	if g.Agent == "" {
		g.Agent = "claude"
	}
	if !validAgent(g.Agent) {
		return fmt.Errorf("agent %q isn't claude or codex", g.Agent)
	}
	return nil
}

// Quick limits: his line is a line.
const lineMax = 500

// QuickDoneWhen is a quick's done-when: his line has nothing more.
const QuickDoneWhen = "The change the line asks for is in the code, with a test that covers it, and the repo's tests pass."

// QuickEndState stands in for a line that also asks for the PR: the PR is
// ox's part of every quick, and the brief keeps his words.
const QuickEndState = "The change the line asks for is in the code."

// QuickAsk is his one line of repo work, as Drover or a track's chat
// passes it on.
type QuickAsk struct {
	Line  string
	Repo  string // a git checkout, as an absolute path
	Agent string // claude or codex; claude when empty
	// Track is the track he picked or named, which wins; Closest is
	// Drover's guess, taken only when no track's match words fit.
	Track   string
	Closest string
}

// NewQuick makes a quick from his one line: a goal whose brief and end
// state are the line, with one run. It starts unapproved, like any goal:
// its Start card goes as its track's level says.
func NewQuick(oxHome, line, repo, track, agent string, now time.Time) (Goal, error) {
	line = oneLine(line)
	switch {
	case line == "":
		return Goal{}, errors.New("a quick needs his line")
	case runes(line) > lineMax:
		return Goal{}, fmt.Errorf("a quick is one line: keep it under %d characters, or write a goal's brief", lineMax)
	}
	title := line
	if runes(title) > titleMax {
		title = string([]rune(title)[:titleMax-1]) + "…"
	}
	end, run := line, RunSpec{Title: title}
	if AsksForPR(line) {
		end, run.Steps = QuickEndState, []string{"Make the change the line asks for."}
	}
	return New(oxHome, Goal{Track: track, Title: title, EndState: end, DoneWhen: QuickDoneWhen, Brief: line, Repo: repo, Agent: agent, Quick: true},
		[]RunSpec{run}, now)
}

// Grow makes a quick a goal: run r ends, its work kept on its branch, and
// a new run waits for the brief he writes on the goal's Start card. why
// says what outgrew one run, found what the run said it did, and branch
// where its work is.
func (g *Goal) Grow(r *Run, why, found, branch string, now time.Time) error {
	if !g.Quick {
		return errors.New("only a quick grows into a goal")
	}
	if len(g.Runs) >= runsMax {
		return fmt.Errorf("a goal holds at most %d runs", runsMax)
	}
	r.State, r.Ended, r.Card, r.Wait, r.Does, r.Inbox = Ended, now.UTC(), "", "", "", nil
	r.Logf(now, "grew into a goal: %s", why)
	brief := fmt.Sprintf("%s\n\nRun %d tried this as a quick and stopped: %s", g.Brief, r.N, why)
	if found = strings.TrimSpace(found); found != "" {
		brief += "\nIt said: " + found
	}
	where := "Its work so far is on its own branch in this repo"
	if branch != "" {
		where = "Its work so far is on branch " + branch + " in this repo"
	}
	next, err := g.addRun(RunSpec{Title: g.Title, Brief: fmt.Sprintf("Run %d tried this as a quick and stopped: %s. %s: look at it first and build on what holds.", r.N, why, where)}, now)
	if err != nil {
		return err
	}
	if b := strings.TrimSpace(brief); runes(b) <= briefMax {
		g.Brief = b
	}
	g.Quick, g.Grew = false, &Grew{At: now.UTC(), Why: why, Run: next.N}
	g.Approved, g.Card, g.CloseCard, g.Updated = time.Time{}, "", "", now.UTC()
	return nil
}

// AddRun adds a run to a goal: queued, so the engine starts it with a
// Start card once the goal allows.
func AddRun(oxHome, goalID string, rs RunSpec, now time.Time) (Run, error) {
	var out Run
	err := Change(oxHome, func(f *File) error {
		g := f.Goal(goalID)
		if g == nil {
			return ErrNotFound
		}
		if g.State == Done || g.State == Stopped {
			return fmt.Errorf("the goal is %s: start a new one", g.State)
		}
		if g.Quick {
			return errors.New("a quick is one run: it becomes a goal, asking for a brief, when one run isn't enough")
		}
		if len(g.Runs) >= runsMax {
			return fmt.Errorf("a goal holds at most %d runs", runsMax)
		}
		r, err := g.addRun(rs, now)
		if err != nil {
			return err
		}
		g.CloseCard, g.Updated = "", now.UTC()
		out = r
		return nil
	})
	return out, err
}

func (g *Goal) addRun(rs RunSpec, now time.Time) (Run, error) {
	rs.Title, rs.Brief, rs.Agent = oneLine(rs.Title), strings.TrimSpace(rs.Brief), strings.TrimSpace(rs.Agent)
	switch {
	case rs.Title == "":
		return Run{}, errors.New("a run needs a line on what it does")
	case runes(rs.Title) > titleMax:
		return Run{}, fmt.Errorf("keep what the run does under %d characters", titleMax)
	case runes(rs.Brief) > briefMax:
		return Run{}, fmt.Errorf("keep the run's brief under %d characters", briefMax)
	case len(rs.Steps) > stepsMax:
		return Run{}, fmt.Errorf("give a run at most %d steps", stepsMax)
	}
	if rs.Agent == "" {
		rs.Agent = g.Agent
	}
	if !validAgent(rs.Agent) {
		return Run{}, fmt.Errorf("agent %q isn't claude or codex", rs.Agent)
	}
	var steps []string
	for _, s := range rs.Steps {
		if s = oneLine(s); s != "" {
			if runes(s) > titleMax*2 {
				return Run{}, fmt.Errorf("keep each step under %d characters", titleMax*2)
			}
			steps = append(steps, s)
		}
	}
	if len(steps) == 0 {
		steps = []string{rs.Title}
	}
	for i, s := range steps {
		if err := noPR(fmt.Sprintf("step %d", i+1), s, "leave it out"); err != nil {
			return Run{}, err
		}
	}
	n := 1
	for _, r := range g.Runs {
		if r.N >= n {
			n = r.N + 1
		}
	}
	r := Run{ID: fmt.Sprintf("%s-%d", g.ID, n), N: n, Title: rs.Title, Brief: rs.Brief, Steps: steps, Agent: rs.Agent,
		After: rs.After, Mode: Autopilot, State: Queued, Created: now.UTC()}
	g.Runs = append(g.Runs, r)
	return r, nil
}

// ChangeBrief changes a goal's brief before he says Go; after Go the brief
// is what the runs work from.
func ChangeBrief(oxHome, goalID, brief string, now time.Time) (Goal, error) {
	var out Goal
	brief = strings.TrimSpace(brief)
	err := Change(oxHome, func(f *File) error {
		g := f.Goal(goalID)
		if g == nil {
			return ErrNotFound
		}
		if !g.Approved.IsZero() {
			return errors.New("you said Go to this brief already: its runs work from it. Add a run to change course")
		}
		if brief == "" {
			return errors.New("the brief is empty")
		}
		if runes(brief) > briefMax {
			return fmt.Errorf("keep the brief under %d characters", briefMax)
		}
		g.Brief, g.Updated = brief, now.UTC()
		out = *g
		return nil
	})
	return out, err
}

// Log adds a line to a run's engine log.
func (r *Run) Logf(now time.Time, format string, args ...any) {
	r.Log = append(r.Log, Line{At: now.UTC(), Text: fmt.Sprintf(format, args...)})
	if len(r.Log) > 100 {
		r.Log = r.Log[len(r.Log)-100:]
	}
}

// Done counts a goal's runs that are done.
func (g Goal) DoneRuns() int {
	n := 0
	for _, r := range g.Runs {
		if r.State == RunDone {
			n++
		}
	}
	return n
}

// Before says whether every run before r is done or stopped: a run marked
// After starts only then.
func (g Goal) Before(r Run) bool {
	for _, o := range g.Runs {
		if o.N < r.N && o.State.Live() {
			return false
		}
	}
	return true
}

func validAgent(a string) bool {
	for _, x := range Agents {
		if a == x {
			return true
		}
	}
	return false
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func runes(s string) int { return utf8.RuneCountInString(s) }

package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/crew"
	"github.com/ashvinbhat/ox/internal/engine"
	"github.com/ashvinbhat/ox/internal/goals"
)

// Goals and their runs (boards 4 and 5): a goal's page shows its end
// state, its brief, its one open card and its runs; a run's page what it
// does, its steps, the engine's log and what it touched. The engine does
// the work; these pages read the goals file and call the engine's API.
// The off switch ("Stop everything") is on Today, a goal's page and a
// run's page; only his click on a page turns it back on.

func (s *Server) goalRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /goals/{id}", s.goalPage)
	if s.Engine == nil {
		return
	}
	mux.HandleFunc("POST /goals/{id}/{action}", s.mutating(s.goalAction))
	mux.HandleFunc("POST /goals/{id}/track/{label}", s.mutating(s.moveGoal))
	mux.HandleFunc("POST /runs/{id}/{action}", s.mutating(s.runAction))
	mux.HandleFunc("POST /engine/{action}", s.mutating(s.engineAction))
}

// goalURL is a goal's page here.
func goalURL(id string) string {
	if !goals.ValidID(id) {
		return ""
	}
	return "/goals/" + id
}

// engineURL is the page an engine card opens: its goal's, its run's, or
// the thread it stands in for.
func engineURL(source string) string {
	id, ok := strings.CutPrefix(source, cards.SourceEngine)
	switch {
	case !ok:
		return ""
	case goals.ValidID(id):
		return goalURL(id)
	case goals.ValidRunID(id):
		return runURL(id)
	}
	return threadURL(id)
}

// offView is the off switch as a page shows it.
type offView struct {
	Since string
	By    string
}

// offIn is the off banner's data: the switch, and whether its button works.
func offIn(o *offView, act bool) struct {
	Off *offView
	Act bool
} {
	return struct {
		Off *offView
		Act bool
	}{o, act}
}

// sideGoalsIn is a list of goals on the side list, and the page he's on.
func sideGoalsIn(gs []SideGoal, here string) struct {
	Goals []SideGoal
	Here  string
} {
	return struct {
		Goals []SideGoal
		Here  string
	}{gs, here}
}

func offOf(o goals.Off, now time.Time) *offView {
	if !o.On {
		return nil
	}
	by := map[string]string{"today": "on Today", "goal": "on a goal's page", "run": "on a run's page", "drover": "by telling Drover", "cli": "from a terminal"}[o.By]
	return &offView{Since: o.Since.In(now.Location()).Format("15:04"), By: by}
}

// goalRuns are Today's rows for goals: one per goal, its state from the
// run that most needs him. Finished is what ended today.
func goalRuns(in Inputs, names map[string]string, now time.Time) (runs, finished []Run) {
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	for _, g := range in.Goals {
		r := Run{ID: "goal:" + g.ID, Title: g.Title, Track: g.Track, TrackName: names[g.Track], At: g.Updated,
			Open: Action{Label: labelOpen, URL: goalURL(g.ID)}}
		if r.Open.URL == "" {
			continue
		}
		r.State, r.Dot = goalState(g, in.Off.On, in.Live)
		if g.State == goals.Done || g.State == goals.Stopped {
			if !g.Updated.Before(today) {
				finished = append(finished, r)
			}
			continue
		}
		runs = append(runs, r)
	}
	return runs, finished
}

// onCard names the card a goal waits on, which Today lists above its
// row: the row never says it's his turn too.
func onCard(words, id string) string {
	if id == "" {
		return words + " above"
	}
	return words + " " + id + " above"
}

// goalState is a goal in a line, from the run that most needs him.
func goalState(g goals.Goal, off bool, live map[string]engine.Live) (string, string) {
	switch {
	case g.State == goals.Done:
		return "done: " + orDefault(g.Why, "every run merged"), dotDone
	case g.State == goals.Stopped:
		return "stopped: " + orDefault(g.Why, "you stopped it"), dotDone
	case g.Approved.IsZero():
		return onCard("its brief waits on card", g.Card), dotQuiet
	case g.State == goals.Parked:
		return "parked by you", dotParked
	}
	rank := map[goals.RunState]int{goals.Waiting: 0, goals.Review: 1, goals.Flying: 2, goals.Working: 3, goals.Checking: 3, goals.Paused: 4, goals.Queued: 5}
	var best *goals.Run
	for i := range g.Runs {
		r := &g.Runs[i]
		if _, ok := rank[r.State]; ok && (best == nil || rank[r.State] < rank[best.State]) {
			best = r
		}
	}
	if best == nil {
		return fmt.Sprintf("%d of %d runs done", g.DoneRuns(), len(g.Runs)), dotQuiet
	}
	n := fmt.Sprintf("run %d", best.N)
	switch best.State {
	case goals.Waiting:
		return onCard(n+" waits on card", best.Card), dotQuiet
	case goals.Review:
		return onCard(n+"'s PR waits on Merge card", best.Card), dotReview
	case goals.Flying:
		return "you're flying " + n, dotWorking
	case goals.Checking:
		return n + ": the fresh check runs", dotWorking
	case goals.Working:
		if _, ok := live[best.ID]; !ok && off {
			return n + " pauses at its next step", dotQuiet
		}
		return fmt.Sprintf("%s working, step %d of %d", n, min(best.Step+1, max(len(best.Steps), 1)), max(len(best.Steps), 1)), dotWorking
	case goals.Paused:
		if off {
			return n + " paused: everything is stopped", dotQuiet
		}
		return n + " paused", dotQuiet
	}
	if off {
		return n + " waits: everything is stopped", dotQuiet
	}
	return n + " waits to start", dotQuiet
}

// goalCrew is every crew run a goal's runs and checks used: Today lists
// the goal, not them.
func goalCrew(gs []goals.Goal) map[string]bool {
	out := map[string]bool{}
	for _, g := range gs {
		for _, r := range g.Runs {
			if r.Crew != "" {
				out[r.Crew] = true
			}
			for _, c := range r.Checks {
				if c.Crew != "" {
					out[c.Crew] = true
				}
			}
		}
	}
	return out
}

// moveGoal is "change" by a goal's track: the goal and its open cards go
// to another track, with Undo back to the one it was on.
func (s *Server) moveGoal(w http.ResponseWriter, r *http.Request) {
	id, label := r.PathValue("id"), r.PathValue("label")
	if !goals.ValidID(id) {
		http.Error(w, "There's no such goal.", http.StatusNotFound)
		return
	}
	name := s.trackName(label)
	if name == "" {
		http.Error(w, fmt.Sprintf("There's no track %q.", label), http.StatusBadRequest)
		return
	}
	from, err := s.Engine.MoveGoal(id, label)
	if err != nil {
		engineErr(w, err)
		return
	}
	s.Changed()
	out := map[string]string{"said": "Moved to " + name + ", with its open cards.", "ver": s.refreshNow(s.Now())}
	if from != "" {
		out["undo"] = "/goals/" + id + "/track/" + from
	}
	writeJSON(w, out)
}

// discardFor bounds closing a PR on GitHub.
const discardFor = 30 * time.Second

// discard is his Discard on a run whose PR waits on Merge: the PR closes
// and its branch goes, through ClosePR, then the engine ends the run, and
// a quick with it. Only his click here does it: the engine can't.
func (s *Server) discard(ctx context.Context, id string) (string, error) {
	f, err := goals.Load(s.OxHome)
	if err != nil {
		return "", err
	}
	_, run := f.Run(id)
	switch {
	case run == nil:
		return "", engine.ErrNotFound
	case run.State != goals.Review || run.PR == "":
		return "", engine.ErrNotInReview
	case s.ClosePR == nil:
		return "", errors.New("Discard needs gh, which ox serve doesn't have here. Close the PR on GitHub.")
	}
	ctx, cancel := context.WithTimeout(ctx, discardFor)
	defer cancel()
	if err := s.ClosePR(ctx, run.PR); err != nil {
		return "", fmt.Errorf("The PR didn't close: %w", err)
	}
	if err := s.Engine.Discarded(id); err != nil {
		return "", err
	}
	said := "Discarded: " + prName(run.PR) + " is closed and its branch deleted."
	if wt := s.Engine.Worktree(*run); wt != "" {
		said += " Its commit stays in " + tilde(wt) + "."
	}
	return said, nil
}

// prURL is a PR on GitHub, as a run keeps it.
var prURL = regexp.MustCompile(`^https://github\.com/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/pull/[0-9]{1,9}$`)

// CloseWithGH is ClosePR on the gh CLI and his sign-in: gh pr close <url>
// --delete-branch, and nothing else. It runs outside any checkout, so
// only the PR's branch on GitHub goes; the run's worktree keeps its
// commit. bin "" means gh on PATH.
func CloseWithGH(bin string) func(ctx context.Context, url string) error {
	if bin == "" {
		bin = "gh"
	}
	return func(ctx context.Context, url string) error {
		if !prURL.MatchString(url) {
			return fmt.Errorf("%q isn't a PR on GitHub", url)
		}
		cmd := exec.CommandContext(ctx, bin, "pr", "close", url, "--delete-branch")
		cmd.Dir = os.TempDir()
		cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			said := strings.TrimSpace(string(out))
			if said == "" {
				said = err.Error()
			}
			line, _, _ := strings.Cut(said, "\n")
			return fmt.Errorf("gh pr close: %s", clip(line, 200))
		}
		return nil
	}
}

// prName is a PR's URL as a page names it: repo#7.
func prName(url string) string {
	parts := strings.Split(strings.TrimPrefix(url, "https://github.com/"), "/")
	if len(parts) == 4 && parts[2] == "pull" {
		return parts[1] + "#" + parts[3]
	}
	return url
}

// discardOf is the run a Merge card's Discard ends: an engine run whose PR
// is up and waiting, or "".
func discardOf(c cards.Card, gs []goals.Goal) string {
	id, ok := strings.CutPrefix(c.Source, cards.SourceEngine)
	if !ok || c.Kind != cards.Merge || !goals.ValidRunID(id) {
		return ""
	}
	for _, g := range gs {
		for _, r := range g.Runs {
			if r.ID == id && r.State == goals.Review && r.PR != "" {
				return id
			}
		}
	}
	return ""
}

// goalCard fills a goal's Start card: the brief it holds, and whether he
// can still change it.
func goalCard(v *CardView, src string, gs []goals.Goal) {
	id, ok := strings.CutPrefix(src, cards.SourceEngine)
	if !ok || !goals.ValidID(id) || v.Kind != string(cards.Start) {
		return
	}
	for _, g := range gs {
		if g.ID == id {
			v.Brief = g.Brief
			if g.Approved.IsZero() && g.Card == v.ID {
				v.BriefGoal = g.ID
			}
			v.Facts = []Fact{{"Repo", tilde(g.Repo)}, {"Done when", g.DoneWhen}, {"Comes back as", "a PR you review"}}
			if g.Quick {
				v.Facts = []Fact{{"Repo", tilde(g.Repo)}, {"Runs", "one, from your line"}, {"Comes back as", "a PR you review"}}
			}
		}
	}
}

// goalData is a goal's page.
type goalData struct {
	G         goals.Goal
	TrackName string
	TrackURL  string
	Line      string // its yoke task and how many runs are done
	Approved  string
	Card      *CardView
	CardURL   string
	Behind    int
	Runs      []goalRunRow
	Threads   []Run
	Off       *offView
	Act       bool // the engine runs here, so the buttons work
	Open      bool // active or parked: there's something to do
	Agents    []string
	// Moves are the tracks "change" moves it to: every track but its own.
	Moves []Track
}

// goalRunRow is a run on its goal's page.
type goalRunRow struct {
	Title, Who, State, Mark, URL string
}

// marks are how a row or a step shows where it stands.
const (
	markDone    = "done"
	markNow     = "now"
	markWaiting = "waiting"
	markNext    = "next"
	markStopped = "stopped"
)

func (s *Server) goalPage(w http.ResponseWriter, r *http.Request) {
	now := s.Now()
	sh := s.cached(now)
	g, ok := findGoal(sh.in.Goals, r.PathValue("id"))
	if !ok {
		http.Error(w, "There's no such goal. Today lists the ones going: /", http.StatusNotFound)
		return
	}
	names := trackNames(sh.in.Tracks)
	gd := &goalData{G: g, TrackName: names[g.Track], Off: offOf(sh.in.Off, now), Act: s.Engine != nil,
		Open: g.State == goals.Active || g.State == goals.Parked, Agents: goals.Agents}
	if gd.TrackName != "" {
		gd.TrackURL = trackURL(g.Track)
	}
	for _, t := range sh.in.Tracks {
		if t.Label != g.Track && gd.Act && gd.Open {
			gd.Moves = append(gd.Moves, t)
		}
	}
	var parts []string
	if g.Task > 0 {
		parts = append(parts, fmt.Sprintf("yoke #%d", g.Task))
	}
	parts = append(parts, fmt.Sprintf("%d of %d %s done", g.DoneRuns(), len(g.Runs), plural(len(g.Runs), "run", "runs")))
	switch g.State {
	case goals.Parked, goals.Done, goals.Stopped:
		parts = append(parts, string(g.State)+orDefault(prefix(": ", g.Why), ""))
	}
	gd.Line = strings.Join(parts, " · ")
	if !g.Approved.IsZero() {
		gd.Approved = "approved " + g.Approved.In(now.Location()).Format("2 Jan 15:04")
	}
	for _, c := range sh.in.Cards {
		if c.State == cards.Open && c.Goal == g.Key() && cards.Behind(sh.in.Cards, c) == "" {
			v := cardView(c, sh.in.Cards, names, now)
			gd.Card, gd.CardURL, gd.Behind = &v, cardURL(v), v.Behind
		}
	}
	for _, run := range g.Runs {
		gd.Runs = append(gd.Runs, goalRunRow{Title: run.Title, Who: who(run), State: runLine(run, sh.in.Off.On), Mark: runMark(run), URL: runURL(run.ID)})
	}
	for _, t := range sh.in.Threads {
		for _, id := range g.Threads {
			if t.ID == id && threadURL(t.ID) != "" {
				gd.Threads = append(gd.Threads, Run{ID: "thread:" + t.ID, Title: t.Title, State: stateWords(t.State), Dot: dotQuiet,
					Open: Action{Label: labelOpen, URL: threadURL(t.ID)}})
			}
		}
	}
	d := s.pageData(sh, clip(g.Title, 60), goalURL(g.ID))
	d.Page, d.Goal = "goal", gd
	s.render(w, "page", d)
}

func findGoal(gs []goals.Goal, id string) (goals.Goal, bool) {
	for _, g := range gs {
		if g.ID == id {
			return g, true
		}
	}
	return goals.Goal{}, false
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func prefix(p, s string) string {
	if s == "" {
		return ""
	}
	return p + s
}

func agentWord(a string) string {
	if a == "codex" {
		return "Codex"
	}
	return "Claude"
}

// who is a run's agent and who drives it.
func who(r goals.Run) string {
	switch {
	case r.State == goals.RunDone && len(r.Checks) > 0:
		return agentWord(r.Agent) + " · checked"
	case r.Mode == goals.Fly:
		return agentWord(r.Agent) + " · you fly"
	}
	return agentWord(r.Agent) + " · autopilot"
}

// runLine is a run's state in a line on its goal's page.
func runLine(r goals.Run, off bool) string {
	switch r.State {
	case goals.Queued:
		if r.After {
			return "after the runs before it"
		}
		if r.Go.IsZero() {
			return "waits on your Go"
		}
		if off {
			return "waits: everything is stopped"
		}
		return "starting"
	case goals.Working:
		return fmt.Sprintf("step %d of %d", min(r.Step+1, max(len(r.Steps), 1)), max(len(r.Steps), 1))
	case goals.Waiting:
		return "waiting on your card"
	case goals.Checking:
		return "fresh check running"
	case goals.Paused:
		return fmt.Sprintf("paused at step %d", min(r.Step+1, max(len(r.Steps), 1)))
	case goals.Flying:
		return "you're flying it"
	case goals.Review:
		if r.PR != "" {
			return "PR up: merge it on GitHub"
		}
		return "putting its PR up"
	case goals.RunDone:
		return "merged"
	}
	return "stopped"
}

func runMark(r goals.Run) string {
	switch r.State {
	case goals.RunDone:
		return markDone
	case goals.Ended:
		return markStopped
	case goals.Waiting, goals.Review:
		return markWaiting
	case goals.Working, goals.Checking, goals.Flying:
		return markNow
	}
	return markNext
}

// runPageData is a goal run's page.
type runPageData struct {
	G         goals.Goal
	R         goals.Run
	TrackName string
	TrackURL  string
	GoalURL   string
	Of        int
	Who       string
	Repo      string
	Steps     []stepRow
	Card      *CardView
	CardURL   string
	Log       []string
	LogLine   string
	Touched   touched
	Did       []runStepRow // what its agent did, each step opening
	DidLine   string
	ChatURL   string
	Fly       bool // You fly is offered here
	Off       *offView
	Act       bool
	Open      bool // the run is live: Message, Stop and the controls apply
}

// stepRow is one line of a run's timeline.
type stepRow struct {
	Mark, Text, Note, When, Link string
}

func (s *Server) goalRunPage(w http.ResponseWriter, r *http.Request, sh shot, g goals.Goal, run goals.Run) {
	now := s.Now()
	names := trackNames(sh.in.Tracks)
	rd := &runPageData{G: g, R: run, TrackName: names[g.Track], GoalURL: goalURL(g.ID), Of: len(g.Runs), Who: agentWord(run.Agent),
		Repo: filepath.Base(g.Repo), Off: offOf(sh.in.Off, now), Act: s.Engine != nil, Open: run.State.Live()}
	if rd.TrackName != "" {
		rd.TrackURL = trackURL(g.Track)
	}
	rd.Fly = rd.Act && rd.Open && s.Engine.CanFly() && run.Crew != ""
	if run.Chat != "" {
		rd.ChatURL = "/chats/" + run.Chat
	}
	_, working := sh.in.Live[run.ID]
	rd.Steps = timeline(run, working, now)
	for _, c := range sh.in.Cards {
		if c.ID == run.Card && c.State == cards.Open {
			v := cardView(c, sh.in.Cards, names, now)
			rd.Card, rd.CardURL = &v, cardURL(v)
		}
	}
	for _, l := range run.Log {
		rd.Log = append(rd.Log, l.At.In(now.Location()).Format("15:04")+" "+l.Text)
	}
	rd.LogLine = logLine(run)
	if run.Crew != "" && s.OxHome != "" {
		if e, err := crew.NewStore(s.OxHome).Get(run.Crew); err == nil {
			evs, _ := e.Events()
			var changed []string
			if e.Report != nil {
				changed = e.Report.Changed
			}
			rd.Touched = touchedBy(evs, e.Worktree, changed)
			var left int
			rd.Did, left = runSteps(evs, run.ID, now.Location())
			rd.DidLine = stepsLine(rd.Did, left)
		}
	}
	if rd.DidLine == "" {
		rd.DidLine = stepsLine(nil, 0)
	}
	d := s.pageData(sh, clip(run.Title, 60), runURL(run.ID))
	d.Page, d.GoalRun = "goalrun", rd
	s.render(w, "page", d)
}

// timeline is a run's steps: done ones with what they found, the cards he
// answered at each, the step it's on, then the fresh check and the PR.
func timeline(r goals.Run, working bool, now time.Time) []stepRow {
	var out []stepRow
	at := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.In(now.Location()).Format("15:04")
	}
	past := r.Step >= len(r.Steps) || !r.State.Live() && r.State == goals.RunDone
	for i, st := range r.Steps {
		for _, a := range r.Answers {
			if a.Step == i {
				out = append(out, stepRow{Mark: markDone, Text: "Card: " + a.Question, Note: "You said: " + a.Answer + ".", When: at(a.At)})
			}
		}
		row := stepRow{Text: st}
		if i < len(r.Results) && r.Results[i] != "" {
			row.Note = r.Results[i]
		}
		switch {
		case past || i < r.Step:
			row.Mark = markDone
		case i == r.Step:
			row.Mark, row.When = stepNow(r, working)
		default:
			row.Mark = markNext
		}
		out = append(out, row)
	}
	check := stepRow{Mark: markNext, Text: "Fresh check: Codex on your sign-in, else a fresh Claude. It never sees the builder's notes, and runs the tests and a live check."}
	if n := len(r.Checks); n > 0 {
		c := r.Checks[n-1]
		check.Text = fmt.Sprintf("Fresh check on %s, which never sees the builder's notes: the tests and a live check", agentWord(c.Agent))
		switch {
		case r.State == goals.Checking && c.Ended.IsZero():
			check.Mark, check.When = markNow, "now"
		case c.Passed:
			check.Mark, check.Note, check.When = markDone, "Passed: "+c.Summary, at(c.Ended)
		default:
			check.Mark, check.Note, check.When = markWaiting, "Failed: "+c.Summary, at(c.Ended)
			if r.State == goals.Working {
				check.Mark = markNext
			}
		}
		if failed := n - passed(r.Checks); failed > 0 && c.Passed {
			check.Note += fmt.Sprintf(" (it failed %d %s first, and the builder fixed it)", failed, plural(failed, "time", "times"))
		}
	}
	out = append(out, check)
	pr := stepRow{Mark: markNext, Text: "PR up, then a Merge card for you. ox never merges."}
	switch {
	case r.State == goals.RunDone:
		pr.Mark, pr.Note, pr.Link = markDone, "Merged on GitHub.", web(r.PR)
	case r.PR != "" && r.State == goals.Ended:
		pr.Mark, pr.Note, pr.Link = markStopped, "Closed, not merged.", web(r.PR)
	case r.PR != "":
		pr.Mark, pr.Note, pr.Link = markWaiting, "Its PR is up. Merge it on GitHub.", web(r.PR)
	}
	return append(out, pr)
}

func stepNow(r goals.Run, working bool) (string, string) {
	switch r.State {
	case goals.Working:
		if working {
			return markNow, "now"
		}
		return markNow, "next turn"
	case goals.Waiting:
		return markWaiting, "waits on you"
	case goals.Paused:
		return markWaiting, "paused"
	case goals.Flying:
		return markNow, "you fly"
	case goals.Ended:
		return markStopped, "stopped"
	}
	return markNext, ""
}

func passed(cs []goals.Check) int {
	n := 0
	for _, c := range cs {
		if c.Passed {
			n++
		}
	}
	return n
}

// logLine folds the engine's log into a line: its restarts, and whether
// any needed him.
func logLine(r goals.Run) string {
	restarts := 0
	for _, l := range r.Log {
		if strings.Contains(l.Text, "restarted at step") {
			restarts++
		}
	}
	switch {
	case len(r.Log) == 0:
		return "Engine · nothing yet"
	case restarts == 0:
		return fmt.Sprintf("Engine · %d %s, no restarts", len(r.Log), plural(len(r.Log), "line", "lines"))
	case r.Does == "stuck":
		return fmt.Sprintf("Engine · restarted %s, then a card for you", times(restarts))
	}
	return fmt.Sprintf("Engine · restarted %s, no card for you", times(restarts))
}

func times(n int) string {
	switch n {
	case 1:
		return "once"
	case 2:
		return "twice"
	}
	return fmt.Sprintf("%d times", n)
}

// touched is what a run's builder touched: the files it changed, the
// commands it ran, and any write outside its worktree.
type touched struct {
	Files    []string
	Commands []string
	Outside  []string
}

// touchedMax keeps each list to a page.
const touchedMax = 60

// touchedBy reads a run's events and the files its report says changed
// against the base, which holds what a shell command wrote: an edit's path
// inside the worktree shows relative; one outside it is a write outside.
func touchedBy(evs []crew.Event, worktree string, changed []string) touched {
	var t touched
	seen := map[string]bool{}
	add := func(p string) {
		if rel, ok := strings.CutPrefix(p, worktree+"/"); ok && worktree != "" {
			p = rel
		}
		if seen[p] || p == "" {
			return
		}
		seen[p] = true
		if filepath.IsAbs(p) {
			t.Outside = append(t.Outside, p)
		} else if len(t.Files) < touchedMax {
			t.Files = append(t.Files, p)
		}
	}
	for _, ev := range evs {
		text := strings.TrimSpace(ev.Text)
		switch ev.Kind {
		case crew.KindEdit:
			add(text)
		case crew.KindRun:
			if text != "" && len(t.Commands) < touchedMax {
				t.Commands = append(t.Commands, clip(text, 160))
			}
		}
	}
	for _, f := range changed {
		add(f)
	}
	sort.Strings(t.Files)
	return t
}

// Line is touched in a line.
func (t touched) Line() string {
	out := "no writes outside its worktree"
	if n := len(t.Outside); n > 0 {
		out = fmt.Sprintf("%d %s outside its worktree", n, plural(n, "write", "writes"))
	}
	return fmt.Sprintf("What it touched · %d %s, %d %s, %s", len(t.Files), plural(len(t.Files), "file", "files"),
		len(t.Commands), plural(len(t.Commands), "command", "commands"), out)
}

// goalAction is a button on a goal's page or its Start card.
func (s *Server) goalAction(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !goals.ValidID(id) {
		http.Error(w, "There's no such goal.", http.StatusNotFound)
		return
	}
	var in struct {
		Brief string `json:"brief"`
		Title string `json:"title"`
		Steps string `json:"steps"`
		Agent string `json:"agent"`
		After bool   `json:"after"`
	}
	if err := readJSON(r, &in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var err error
	said := ""
	switch r.PathValue("action") {
	case "brief":
		_, err = s.Engine.ChangeBrief(id, in.Brief)
		said = "Brief changed. Its Start card shows the new one."
	case "runs":
		var run goals.Run
		run, err = s.Engine.StartRun(id, goals.RunSpec{Title: in.Title, Steps: lines(in.Steps), Agent: in.Agent, After: in.After})
		said = fmt.Sprintf("Run %d added. It starts on your Go on its Start card.", run.N)
		if in.After {
			said = fmt.Sprintf("Run %d added. It asks to start once the runs before it are done.", run.N)
		}
	case "park":
		err, said = s.Engine.Park(id), "Parked. Its runs pause at their next step; its cards stay."
	case "unpark":
		err, said = s.Engine.Unpark(id), "Carrying on."
	case "stop":
		err, said = s.Engine.StopGoal(id), "Stopped. Its runs ended and its cards were withdrawn. Nothing merged."
	case "reopen":
		err, said = s.Engine.Reopen(id), "Reopened. It's parked, with its cards back."
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		engineErr(w, err)
		return
	}
	s.Changed()
	writeJSON(w, map[string]string{"said": said, "ver": s.refreshNow(s.Now())})
}

// runAction is a button on a run's page.
func (s *Server) runAction(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !goals.ValidRunID(id) {
		http.Error(w, "There's no such run.", http.StatusNotFound)
		return
	}
	var in struct {
		Text string `json:"text"`
	}
	if err := readJSON(r, &in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var err error
	said, to := "", ""
	switch r.PathValue("action") {
	case "message":
		said, err = s.Engine.Message(id, in.Text)
	case "stop":
		err, said = s.Engine.StopRun(id), "Stopped. Nothing merged; its worktree stays."
	case "fly":
		var chat string
		chat, err = s.Engine.Fly(id)
		said, to = "You have the controls. Its chat opens.", "/chats/"+chat
	case "autopilot":
		err, said = s.Engine.Autopilot(id), "Back on autopilot. It carries on from where you left it."
	case "discard":
		said, err = s.discard(r.Context(), id)
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		engineErr(w, err)
		return
	}
	s.Changed()
	out := map[string]string{"said": said, "ver": s.refreshNow(s.Now())}
	if to != "" && chatPath.MatchString(to) {
		out["url"] = to
	}
	writeJSON(w, out)
}

// engineAction is the off switch: Stop everything, and his click to turn
// it back on.
func (s *Server) engineAction(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Where string `json:"where"`
	}
	if err := readJSON(r, &in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var err error
	said := ""
	switch r.PathValue("action") {
	case "stop":
		where := in.Where
		if where != "goal" && where != "run" {
			where = "today"
		}
		err, said = s.Engine.StopEverything(where), "Everything is stopped. Runs pause at their next step and nothing new starts. Your cards stay."
	case "on":
		err, said = s.Engine.TurnOn(), "Back on. Paused runs carry on."
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		engineErr(w, err)
		return
	}
	s.Changed()
	writeJSON(w, map[string]string{"said": said, "ver": s.refreshNow(s.Now())})
}

func engineErr(w http.ResponseWriter, err error) {
	if errors.Is(err, goals.ErrNotFound) {
		http.Error(w, "There's no such goal or run.", http.StatusNotFound)
		return
	}
	http.Error(w, sentence(strings.TrimSuffix(err.Error(), "."))+".", http.StatusBadRequest)
}

// lines is a box's text, one item a line.
func lines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "-*0123456789.)")); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// stopWords says whether his message to Drover is the off switch.
func stopWords(text string) bool {
	t := strings.ToLower(strings.Trim(strings.TrimSpace(text), ".!"))
	return t == "stop everything" || t == "stop everything now"
}

// stopContext tells Drover the off switch is on, under his words.
const stopContext = "ox's off switch is now on: every run pauses at its next step and nothing new starts. His cards stay. Only his click on a page turns it back on. Tell him so in a line."

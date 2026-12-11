package web

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ashvinbhat/ox/internal/crew"
	"github.com/ashvinbhat/ox/internal/drover"
	"github.com/ashvinbhat/ox/internal/goals"
	"github.com/ashvinbhat/ox/internal/usage"
)

// amberAt is the share of a window used at which its line turns amber.
// Nothing turns red: a full window needs no move from him yet.
const amberAt = 0.80

// staleAfter is how old a reading gets before the line says when it was
// taken: Claude prints one with each request, so a quiet hour leaves the
// last one standing.
const staleAfter = 10 * time.Minute

// capView is Today's capacity line: how much of his plans' windows is
// used, with the other windows and today's cost by run and chat folded
// under it. It's quiet: no card, no ping, out of the count.
type capView struct {
	Line  string    `json:"line"`
	Amber bool      `json:"amber,omitempty"`
	Rows  []capRow  `json:"rows,omitempty"`
	Costs []costRow `json:"costs,omitempty"`
	Total string    `json:"total,omitempty"`
}

// capRow is a window in the fold.
type capRow struct {
	Text  string `json:"text"`
	Amber bool   `json:"amber,omitempty"`
}

// costRow is what one run or chat cost today.
type costRow struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	USD  string `json:"usd"`
}

// capacityOf lays out the capacity line from the readings and today's
// costs; nil when there's neither.
func capacityOf(in Inputs, now time.Time) *capView {
	f := in.Usage
	costs, total := costsToday(in, now)
	if len(f.Windows) == 0 && len(costs) == 0 {
		return nil
	}
	v := &capView{Costs: costs}
	if total > 0 {
		v.Total = dollars(total)
	}
	var line []string
	ws := slices.Clone(f.Windows)
	sort.SliceStable(ws, func(i, j int) bool { return windowRank(ws[i].Name) < windowRank(ws[j].Name) })
	for _, plan := range plansOf(ws) {
		head := headline(ws, plan)
		var mine []string
		var oldest time.Time
		for _, w := range ws {
			if w.Plan != plan {
				continue
			}
			text, amber, old := windowText(w, now)
			// The headline window is always on the line; another joins it
			// once it's nearly full, so the line never turns amber over a
			// number it doesn't show. Claude's overage window stays in the
			// fold: what it means on his Team seat isn't known.
			if w.Name == head || amber && w.Name != "overage" {
				mine = append(mine, text)
				v.Amber = v.Amber || amber
				if old && (oldest.IsZero() || w.Seen.Before(oldest)) {
					oldest = w.Seen
				}
				continue
			}
			if old {
				text += ", as of " + when(w.Seen, now)
			}
			v.Rows = append(v.Rows, capRow{Text: text, Amber: amber})
		}
		// One event reads a plan's windows together: the line says once
		// when that was, at the end of the plan's part.
		if len(mine) > 0 && !oldest.IsZero() {
			mine[len(mine)-1] += ", as of " + when(oldest, now)
		}
		line = append(line, mine...)
	}
	v.Line = strings.Join(line, " · ")
	if v.Line == "" {
		v.Line = "No capacity reading yet"
	}
	return v
}

// plansOf is the plans the windows come from, Claude first.
func plansOf(ws []usage.Window) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range append([]string{usage.Claude, usage.Codex}, plansIn(ws)...) {
		if seen[p] {
			continue
		}
		seen[p] = true
		for _, w := range ws {
			if w.Plan == p {
				out = append(out, p)
				break
			}
		}
	}
	return out
}

func plansIn(ws []usage.Window) []string {
	var out []string
	for _, w := range ws {
		out = append(out, w.Plan)
	}
	return out
}

// headline is the window a plan's line leads with: Claude's 5-hour
// window, else the plan's first.
func headline(ws []usage.Window, plan string) string {
	first := ""
	for _, w := range ws {
		if w.Plan != plan {
			continue
		}
		if plan == usage.Claude && w.Name == "five_hour" {
			return w.Name
		}
		if first == "" {
			first = w.Name
		}
	}
	return first
}

// windowText is one window in words: "Claude 5-hour window 29% used,
// resets 21:00", whether it's amber, and whether its reading is old
// enough to say when it was taken. A window that has reset since its
// reading says so, and is neither.
func windowText(w usage.Window, now time.Time) (text string, amber, old bool) {
	name := planName(w.Plan) + " " + windowName(w.Name)
	if !w.Resets.IsZero() && !w.Resets.After(now) {
		return fmt.Sprintf("%s reset at %s, no reading since", name, when(w.Resets, now)), false, false
	}
	text = fmt.Sprintf("%s %d%% used", name, percent(w.Used))
	if !w.Resets.IsZero() {
		text += ", resets " + when(w.Resets, now)
	}
	return text, w.Used >= amberAt, stale(w, now)
}

// stale says a reading is old enough that the line says when it was taken.
func stale(w usage.Window, now time.Time) bool {
	return now.Sub(w.Seen) > staleAfter
}

func planName(plan string) string {
	switch plan {
	case usage.Claude:
		return "Claude"
	case usage.Codex:
		return "Codex"
	}
	return sentence(plan)
}

// windowRank orders a plan's windows: the 5-hour, the 7-day, then the
// rest as the CLI names them.
func windowRank(name string) int {
	switch name {
	case "five_hour":
		return 0
	case "seven_day":
		return 1
	}
	return 2
}

// windowName is a window as the line names it: Claude's own name, read
// out.
func windowName(name string) string {
	switch name {
	case "five_hour":
		return "5-hour window"
	case "seven_day":
		return "7-day window"
	}
	return strings.ReplaceAll(name, "_", " ")
}

func percent(used float64) int {
	p := int(used*100 + 0.5)
	return max(0, min(p, 100))
}

// when is a time as the line says it: the time today, the weekday and
// time this week, else the date.
func when(t, now time.Time) string {
	t = t.In(now.Location())
	y1, m1, d1 := t.Date()
	y2, m2, d2 := now.Date()
	switch {
	case y1 == y2 && m1 == m2 && d1 == d2:
		return t.Format("15:04")
	case t.After(now.AddDate(0, 0, -6)) && t.Before(now.AddDate(0, 0, 6)):
		return t.Format("Mon 15:04")
	}
	return t.Format("2 Jan 15:04")
}

// costsToday is what each run and chat cost today, most first, with a
// goal run's builder and checks as the one run, and the total.
func costsToday(in Inputs, now time.Time) ([]costRow, float64) {
	var order []costRow
	sums := map[costRow]float64{}
	var total float64
	for _, sp := range in.Usage.On(usage.Day(now)) {
		k := costOf(in, sp)
		if _, ok := sums[k]; !ok {
			order = append(order, k)
		}
		sums[k] += sp.USD
		total += sp.USD
	}
	sort.SliceStable(order, func(i, j int) bool { return sums[order[i]] > sums[order[j]] })
	for i := range order {
		order[i].USD = dollars(sums[order[i]])
	}
	return order, total
}

// costOf names what a spend belongs to and links its page.
func costOf(in Inputs, sp usage.Spend) costRow {
	switch sp.Kind {
	case usage.KindChat:
		url := "/chats/" + sp.ID
		if !chatPath.MatchString(url) {
			url = ""
		}
		for _, c := range in.Chats {
			if c.ID == sp.ID {
				return costRow{Name: "Chat: " + clip(c.Title, 60), URL: url}
			}
		}
		return costRow{Name: "A chat", URL: url}
	case usage.KindRun:
		if r := goalRunOf(in.Goals, sp.ID); r != nil {
			return costRow{Name: "Run: " + clip(r.Title, 60), URL: runURL(r.ID)}
		}
		for _, c := range in.Crew {
			if c.ID == sp.ID {
				return costRow{Name: "Run: " + clip(c.Goal, 60), URL: runURL(c.ID)}
			}
		}
		return costRow{Name: "A run", URL: runURL(sp.ID)}
	}
	return costRow{Name: "Something else"}
}

// goalRunOf is the goal run a crew run built or checked, or nil.
func goalRunOf(gs []goals.Goal, crewID string) *goals.Run {
	for i := range gs {
		for j := range gs[i].Runs {
			r := &gs[i].Runs[j]
			if r.Crew == crewID {
				return r
			}
			for _, c := range r.Checks {
				if c.Crew == crewID {
					return r
				}
			}
		}
	}
	return nil
}

// dollars is a cost as the page shows it.
func dollars(usd float64) string {
	if usd < 0.005 {
		return "under $0.01"
	}
	return fmt.Sprintf("$%.2f", usd)
}

// spent sums what turns cost from their end lines; priced says any had a
// cost.
type spent struct {
	usd    float64
	priced bool
	codex  bool // a Codex part, which prints no cost
}

func (s *spent) crew(agent string, evs []crew.Event) {
	if agent == "codex" {
		s.codex = true
	}
	for _, ev := range evs {
		if ev.Cost > 0 {
			s.usd, s.priced = s.usd+ev.Cost, true
		}
	}
}

func (s *spent) chat(evs []drover.Event) {
	for _, ev := range evs {
		if ev.Cost > 0 {
			s.usd, s.priced = s.usd+ev.Cost, true
		}
	}
}

// line is what a run cost, as its page says it.
func (s spent) line() string {
	switch {
	case s.priced && s.codex:
		return dollars(s.usd) + ", plus Codex turns, which print no cost"
	case s.priced:
		return dollars(s.usd)
	case s.codex:
		return "Codex prints no cost"
	}
	return "None recorded"
}

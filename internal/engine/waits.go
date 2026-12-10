package engine

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/goals"
	"github.com/ashvinbhat/ox/internal/stops"
)

// Every wait has a card: a desktop thread waiting on him with no card open
// gets one from the engine, and loses it once the thread moves on. A card
// a thread raised clears once he carries on in the app. The slow checks
// follow PRs to their merge and yoke tasks to done.

// CarriedOn says which open cards to withdraw because their desktop thread
// had a new turn in the app after the card was raised: he carried on
// there, so what he said is the answer the card waited on. A Merge card
// stays: a turn never merges.
func CarriedOn(all []cards.Card, moved func(thread string) time.Time) []string {
	if moved == nil {
		return nil
	}
	at := map[string]time.Time{}
	var out []string
	for _, c := range all {
		if c.State != cards.Open || c.Thread == "" || !c.Raised() || c.Kind == cards.Merge {
			continue
		}
		t, ok := at[c.Thread]
		if !ok {
			t = moved(c.Thread)
			at[c.Thread] = t
		}
		if t.After(c.Created) {
			out = append(out, c.ID)
		}
	}
	return out
}

// ThreadCards says which cards the engine raises for threads waiting on
// him with none, each asking the thread's own question, and which of its
// own thread cards to withdraw because their thread no longer waits: it
// moved on, or he set its question aside. A thread already has a card when one is open on
// it, or one was answered or put away by him since it last moved. The
// card gate holds here as for the asks queue (cards.Gate): a question
// with no stop kind, or one pointing at an open card, raises none and
// withdraws one raised before the gate (retire), so the thread shows as
// a quiet row.
func ThreadCards(waits []ThreadWait, all []cards.Card, list []stops.Stop) (raise []cards.Card, withdraw, retire []string) {
	waiting := map[string]bool{}
	for _, w := range waits {
		waiting[w.ID] = true
	}
	for _, c := range all {
		if c.State == cards.Open && isEngine(c) && c.Thread != "" && !waiting[c.Thread] {
			withdraw = append(withdraw, c.ID)
		}
	}
	for _, w := range waits {
		g := cards.Gate(w.Ask, list, all)
		if !g.OK() {
			for _, c := range all {
				if c.State == cards.Open && isEngine(c) && c.Thread == w.ID {
					retire = append(retire, c.ID)
				}
			}
			continue
		}
		if hasCard(w, all) {
			continue
		}
		title := strings.TrimSpace(w.Title)
		if title == "" {
			title = "A thread"
		}
		c := cards.Card{Kind: g.Kind, Question: g.Question, Options: cards.Defaults(g.Kind),
			Track: w.Track, Thread: w.ID, Goal: "thread:" + w.ID, Source: cards.SourceEngine + w.ID, Where: title,
			Go: "Sends your answer to the thread, which carries on.", Undo: "Reply in the thread before it acts."}
		switch g.Kind {
		case cards.Do:
			c.Link = cards.FirstLink(w.Ask)
		case cards.Send:
			c.Question, c.Text = cards.SplitQuote(c.Question)
			if c.Text == "" {
				continue // a Send with no exact text waits for the asks queue's card
			}
		case cards.Merge:
			continue // a Merge needs its PR's link: the asks queue's card has it
		}
		raise = append(raise, c)
	}
	return raise, withdraw, retire
}

func hasCard(w ThreadWait, all []cards.Card) bool {
	for _, c := range all {
		if c.Thread != w.ID && c.Goal != "thread:"+w.ID {
			continue
		}
		switch {
		case c.State == cards.Open:
			return true
		case c.State == cards.Answered && !c.AnsweredAt.Before(w.Since):
			return true // the answer is on its way
		case c.State == cards.Withdrawn && !c.Auto && !c.Updated.Before(w.Since):
			return true // he put it away: no new card until the thread moves
		}
	}
	return false
}

// threadCards withdraws the cards of threads he carried on in, then
// raises and withdraws the engine's own thread cards.
func (e *Engine) threadCards(all []cards.Card, now time.Time) bool {
	gone := 0
	for _, id := range CarriedOn(all, e.cfg.Moved) {
		if _, err := cards.Withdraw(e.cfg.Home, id, cards.CarriedOn, now); err == nil {
			gone++
		}
	}
	if e.cfg.Threads == nil {
		return gone > 0
	}
	if gone > 0 {
		if fresh, err := cards.Load(e.cfg.Home); err == nil {
			all = fresh
		}
	}
	list, _ := stops.Load(e.cfg.Home)
	raise, withdraw, retire := ThreadCards(e.cfg.Threads(), all, list)
	for _, id := range withdraw {
		_, _ = cards.Withdraw(e.cfg.Home, id, "the thread no longer waits on you", now)
	}
	for _, id := range retire {
		_, _ = cards.Retire(e.cfg.Home, id, cards.Quiet, now)
	}
	for _, c := range raise {
		if _, err := cards.Add(e.cfg.Home, c, now); err != nil {
			log.Printf("ox engine: a card for thread %s: %v", c.Thread, err)
		}
	}
	return gone+len(raise)+len(withdraw)+len(retire) > 0
}

// slowChecks follows each run's PR (merged: the run is done; closed: it
// ended) and each goal's yoke task (done: the goal is, and its cards are
// withdrawn; its keys name the desktop threads that belong to it).
func (e *Engine) slowChecks(f *goals.File, now time.Time) bool {
	ch := false
	for i := range f.Goals {
		g := &f.Goals[i]
		if g.State.Ended() {
			continue
		}
		if e.cfg.Publish != nil {
			for j := range g.Runs {
				r := &g.Runs[j]
				if r.State != goals.Review || r.PR == "" {
					continue
				}
				ctx, cancel := context.WithTimeout(e.ctx, 30*time.Second)
				state, err := e.cfg.Publish.State(ctx, r.PR)
				cancel()
				if err != nil {
					continue
				}
				switch strings.ToUpper(state) {
				case "MERGED":
					r.State, r.Ended = goals.RunDone, now.UTC()
					r.Logf(now, "merged on GitHub")
					if r.Card != "" {
						_, _ = cards.Withdraw(e.cfg.Home, r.Card, "you merged it", now)
					}
					r.Card, r.Wait, r.Does = "", "", ""
					ch = true
				case "CLOSED":
					e.stopRun(g, r, "its PR was closed", now)
					ch = true
				}
			}
		}
		if e.cfg.Tasks == nil || g.Task == 0 {
			continue
		}
		status, keys, err := e.cfg.Tasks.Status(g.Task)
		if err != nil {
			continue
		}
		threads := threadKeys(keys)
		if strings.Join(threads, ",") != strings.Join(g.Threads, ",") {
			g.Threads = threads
			ch = true
		}
		if status == "done" || status == "dropped" {
			for j := range g.Runs {
				if g.Runs[j].State.Live() {
					e.stopRun(g, &g.Runs[j], "its goal's yoke task is "+status, now)
				}
			}
			g.State, g.Why, g.Updated = goals.Done, fmt.Sprintf("its yoke task #%d is %s", g.Task, status), now.UTC()
			_, _ = cards.WithdrawGoal(e.cfg.Home, g.Key(), fmt.Sprintf("its yoke task #%d is %s", g.Task, status), now)
			ch = true
		}
	}
	return ch
}

// threadKeys are the desktop threads a yoke task's keys name.
func threadKeys(keys []string) []string {
	var out []string
	for _, k := range keys {
		if id, ok := strings.CutPrefix(k, "thread:"); ok && strings.HasPrefix(id, "local_") {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// taskCardsMax keeps one slow round's yoke reads few.
const taskCardsMax = 20

// taskCards withdraws open cards on a task:<n> goal once that yoke task is
// done or dropped.
func (e *Engine) taskCards(all []cards.Card, now time.Time) {
	if e.cfg.Tasks == nil {
		return
	}
	seen := map[int]bool{}
	for _, c := range all {
		n, ok := taskOf(c.Goal)
		if c.State != cards.Open || !ok || seen[n] || len(seen) >= taskCardsMax {
			continue
		}
		seen[n] = true
		status, _, err := e.cfg.Tasks.Status(n)
		if err != nil {
			continue
		}
		e.tasks[n] = status
		if status == "done" || status == "dropped" {
			_, _ = cards.WithdrawGoal(e.cfg.Home, c.Goal, fmt.Sprintf("its yoke task #%d is %s", n, status), now)
		}
	}
}

func taskOf(goal string) (int, bool) {
	s, ok := strings.CutPrefix(goal, "task:")
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	return n, err == nil && n > 0
}

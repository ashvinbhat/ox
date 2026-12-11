package engine

import (
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/goals"
	"github.com/ashvinbhat/ox/internal/levels"
	"github.com/ashvinbhat/ox/internal/tracks"
)

// Quicks: a goal with no separate brief and one run. His one line is the
// brief; ox picks the track and never asks which; the track's level starts
// it as it starts a goal's Start card; it ends at its PR and a Merge card.
// When one run isn't enough it grows into a goal and asks for a brief.

// QuickFixes is how many turns a quick's builder gets to fix a failed
// fresh check: the second failure grows it into a goal.
const QuickFixes = 1

// NewQuick starts a quick: ox picks its track, raises its Start card and
// runs it past the track's level at once, so on a track that tells him
// after it starts with no card waiting on him, even for a tick.
func (e *Engine) NewQuick(q goals.QuickAsk) (goals.Goal, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.cfg.Now()
	ts, err := tracks.Load(e.cfg.Home)
	if err != nil {
		return goals.Goal{}, err
	}
	gf, err := goals.Load(e.cfg.Home)
	if err != nil {
		return goals.Goal{}, err
	}
	track, err := PickTrack(ts, gf.Goals, q.Track, q.Closest, q.Line, q.Repo)
	if err != nil {
		return goals.Goal{}, err
	}
	out, err := goals.NewQuick(e.cfg.Home, q.Line, q.Repo, track, q.Agent, now)
	if err != nil {
		return goals.Goal{}, err
	}
	err = goals.Change(e.cfg.Home, func(f *goals.File) error {
		g := f.Goal(out.ID)
		if g == nil || g.Card != "" {
			return goals.ErrUnchanged
		}
		e.raiseStart(g, now)
		out = *g
		return nil
	})
	if err != nil {
		return out, err
	}
	e.levelNow(out.Card, now)
	if g, err := goals.Get(e.cfg.Home, out.ID); err == nil {
		out = g
	}
	e.changed()
	e.Kick()
	return out, nil
}

// PickTrack is the track a quick goes on, never a question: the one he
// picked or named; else the first whose match words start a word in the
// line or the repo's name, as ox now files threads; else Drover's closest
// guess; else the track of the last goal on the same repo; else the first
// track. With no tracks there's none.
func PickTrack(ts []tracks.Track, gs []goals.Goal, named, closest, line, repo string) (string, error) {
	if named != "" {
		if tracks.ByLabel(ts, named) == nil {
			return "", fmt.Errorf("there's no track %q", named)
		}
		return named, nil
	}
	if len(ts) == 0 {
		return "", nil
	}
	if t := tracks.Of(ts, line, filepath.Base(repo)); t != nil {
		return t.Label(), nil
	}
	if closest != "" && tracks.ByLabel(ts, closest) != nil {
		return closest, nil
	}
	for i := len(gs) - 1; i >= 0; i-- {
		if gs[i].Repo == repo && gs[i].Track != "" && tracks.ByLabel(ts, gs[i].Track) != nil {
			return gs[i].Track, nil
		}
	}
	return ts[0].Label(), nil
}

// levelNow runs a new card past its track's level at once, as the next
// tick would, and carries out ox's own answer. The rule is applyLevels's:
// nothing here decides a level.
func (e *Engine) levelNow(id string, now time.Time) {
	c, err := cards.Get(e.cfg.Home, id)
	if err != nil {
		return
	}
	ts, err := tracks.Load(e.cfg.Home)
	if err != nil {
		return
	}
	st, err := levels.Load(e.cfg.Home)
	if err != nil {
		return
	}
	e.applyLevels([]cards.Card{c}, ts, st, st.HoursOr(), now)
	c, err = cards.Get(e.cfg.Home, id)
	if err != nil || c.State != cards.Answered || !c.Delivered.IsZero() {
		return
	}
	_ = goals.Change(e.cfg.Home, func(f *goals.File) error {
		if !e.apply(f, c, now) {
			return goals.ErrUnchanged
		}
		return nil
	})
	_ = cards.Delivered(e.cfg.Home, c.ID, now)
}

// grow makes a quick a goal when one run isn't enough: its builder said it
// needs a second run, or the fresh check failed twice. The run ends with
// its work on its branch, and the goal's Start card asks him for a brief
// at every level.
func (e *Engine) grow(g *goals.Goal, r *goals.Run, why, found string, now time.Time) {
	branch := ""
	if ent, err := e.entry(r); err == nil {
		branch = ent.Branch
	}
	if err := g.Grow(r, why, found, branch, now); err != nil {
		log.Printf("ox engine: grow %s: %v", g.ID, err)
		e.wait(g, r, now, doesFailed, fmt.Sprintf("Run %d needs more than one run. Try again?", r.N), why, optRetry, optStop)
		return
	}
	e.raiseStart(g, now)
}

// ErrNotInReview is a Discard on a run whose PR isn't up and waiting.
var ErrNotInReview = errors.New("only a run whose PR is up and waiting on Merge can be discarded")

// Discarded is his Discard, once his click on a page closed the run's PR
// and deleted its branch: the run ends and its Merge card goes, and a
// quick ends with it. The engine never closes a PR: GH runs only gh pr
// view and gh pr create.
func (e *Engine) Discarded(runID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.cfg.Now()
	err := goals.Change(e.cfg.Home, func(f *goals.File) error {
		g, r := f.Run(runID)
		if r == nil {
			return ErrNotFound
		}
		if r.PR == "" {
			return ErrNotInReview
		}
		if r.State.Live() {
			if r.Card != "" {
				_, _ = cards.Withdraw(e.cfg.Home, r.Card, "you discarded it", now)
			}
			e.stopRun(g, r, "you discarded it: its PR is closed and its branch deleted", now)
		}
		if g.Quick && !g.State.Ended() {
			g.State, g.Why, g.Updated = goals.Stopped, "you discarded it", now.UTC()
			_, _ = cards.WithdrawGoal(e.cfg.Home, g.Key(), "you discarded it", now)
		}
		return nil
	})
	if err == nil {
		e.changed()
	}
	return err
}

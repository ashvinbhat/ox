package engine

import (
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/drover"
	"github.com/ashvinbhat/ox/internal/goals"
	"github.com/ashvinbhat/ox/internal/levels"
	"github.com/ashvinbhat/ox/internal/notify"
	"github.com/ashvinbhat/ox/internal/tracks"
)

// Levels and the day. Each tick, after the runs:
//   - each open card on a track goes as the track's level says, or as his
//     "Didn't need to ask me" rule says; a card that always asks never
//     goes on its own (cards.AlwaysAsks, refused again in the store);
//   - the morning, evening and Friday cards come on time, inside his
//     hours;
//   - earned trust suggests a lower level when he keeps agreeing;
//   - pings go out only inside his hours: a new card once, a reminder
//     after 3 hours and only with news;
//   - each send is looked for where it went.

// MorningFor is how long after his hours start the morning card may still
// come, when ox serve wasn't running at the start.
const MorningFor = 4 * time.Hour

func isDay(c cards.Card) bool { return strings.HasPrefix(c.Source, cards.SourceDay) }

// trackOf is the track a card shows under.
func (e *Engine) trackOf(c cards.Card) (string, bool) {
	if e.cfg.TrackOf != nil {
		return e.cfg.TrackOf(c)
	}
	return c.Track, true
}

// topFirst is the goals' order for a tick: his top 3 first.
func topFirst(gs []goals.Goal, top []string) []int {
	var first, rest []int
	for i := range gs {
		if slices.Contains(top, gs[i].Key()) {
			first = append(first, i)
		} else {
			rest = append(rest, i)
		}
	}
	slices.SortStableFunc(first, func(a, b int) int {
		return slices.Index(top, gs[a].Key()) - slices.Index(top, gs[b].Key())
	})
	return append(first, rest...)
}

// dayTick is levels, the day's cards, trust and pings.
func (e *Engine) dayTick(now time.Time, slow bool) bool {
	ts, err := tracks.Load(e.cfg.Home)
	if err != nil {
		log.Printf("ox engine: read tracks: %v", err)
	}
	st, err := levels.Load(e.cfg.Home)
	if err != nil {
		log.Printf("ox engine: read levels: %v", err)
		return false
	}
	h := st.HoursOr()
	moved := false
	all, err := cards.Load(e.cfg.Home)
	if err != nil {
		return false
	}
	if e.applyLevels(all, ts, st, h, now) {
		moved = true
	}
	gf, _ := goals.Load(e.cfg.Home)
	if e.dayCards(ts, st, h, gf, now) {
		moved = true
	}
	if slow && e.trust(ts, st, h, now) {
		moved = true
	}
	all, _ = cards.Load(e.cfg.Home)
	if e.pings(all, h, gf, now) {
		moved = true
	}
	return moved
}

// CheckSends looks for each send where it went, outside the engine's lock:
// gh may take a while. A send that didn't land brings its card back, and
// the next tick pings him about it.
func (e *Engine) CheckSends() {
	if e.cfg.Sends == nil || e.ctx.Err() != nil {
		return
	}
	if e.cfg.Sends.Check(e.cfg.Now()) {
		e.changed()
		e.Kick()
	}
}

// applyLevels goes through the open cards as their tracks' levels and his
// rules say.
func (e *Engine) applyLevels(all []cards.Card, ts []tracks.Track, st levels.State, h levels.Hours, now time.Time) bool {
	level := map[string]tracks.Level{}
	for _, t := range ts {
		level[t.Label()] = t.LevelOf()
	}
	moved := false
	for _, c := range all {
		if c.State != cards.Open || c.Snoozed.After(now) || cards.Behind(all, c) != "" {
			continue
		}
		if cards.AlwaysAsks(c) != "" || !c.Stopped.IsZero() {
			if !c.GoesAt.IsZero() {
				_, _ = cards.GoAhead(e.cfg.Home, c.ID, time.Time{}, now)
				moved = true
			}
			continue
		}
		// A card Today hasn't filed yet (ox serve just started, or it's
		// new since the last look) waits: its level isn't known, and
		// treating it as "Asks you" would restart its countdown.
		track, known := e.trackOf(c)
		if !known {
			continue
		}
		if r := levels.Match(st.Rules, c, track); r != nil {
			if _, err := cards.GoWithPick(e.cfg.Home, c.ID, cards.InRule, r.ID, now); err == nil {
				_ = levels.Skipped(e.cfg.Home, r.ID, now)
				moved = true
			}
			continue
		}
		switch level[track] {
		case tracks.After:
			if _, err := cards.GoWithPick(e.cfg.Home, c.ID, cards.InAfter, "", now); err == nil {
				moved = true
			}
		case tracks.Ahead:
			switch {
			case c.GoesAt.IsZero():
				// The 15 minutes count only inside his hours: a countdown
				// nobody can see is no chance to stop it.
				if h.In(now) {
					if _, err := cards.GoAhead(e.cfg.Home, c.ID, now.Add(levels.Ahead), now); err == nil {
						moved = true
					}
				}
			case !now.Before(c.GoesAt):
				if _, err := cards.GoWithPick(e.cfg.Home, c.ID, cards.InAhead, "", now); err == nil {
					moved = true
				}
			}
		default:
			if !c.GoesAt.IsZero() {
				_, _ = cards.GoAhead(e.cfg.Home, c.ID, time.Time{}, now)
				moved = true
			}
		}
	}
	return moved
}

func trackNames(ts []tracks.Track) map[string]string {
	out := map[string]string{}
	for _, t := range ts {
		out[t.Label()] = t.Name
	}
	return out
}

// dayCards raises the morning, evening and Friday cards on time, inside
// his hours.
func (e *Engine) dayCards(ts []tracks.Track, st levels.State, h levels.Hours, gf goals.File, now time.Time) bool {
	moved := e.sweepDay(h, now)
	if !h.In(now) {
		return moved
	}
	day := h.Day(now)
	d := st.Day(day)
	names := trackNames(ts)
	if d.Morning == "" && now.Before(h.StartOn(now).Add(MorningFor)) {
		all, _ := cards.Load(e.cfg.Home)
		if top, rest := levels.Top(gf.Goals, all, names, now); len(top) > 0 {
			c, err := cards.Add(e.cfg.Home, levels.MorningCard(day, top, rest), now)
			if err == nil {
				_ = levels.Change(e.cfg.Home, now, func(s *levels.State) error {
					s.SetDay(day, func(d *levels.DayCards) { d.Morning = c.ID })
					return nil
				})
				moved = true
			}
		}
	}
	if d.Evening.IsZero() && !now.Before(h.EndOn(now)) {
		if d.Morning != "" {
			_, _ = cards.Withdraw(e.cfg.Home, d.Morning, "the day ended", now)
		}
		all, _ := cards.Load(e.cfg.Home)
		for i := range all {
			all[i].Track, _ = e.trackOf(all[i])
		}
		acts, _ := drover.LoadActs(e.cfg.Home)
		ev := levels.BuildEvening(now, h, all, acts, gf.Goals)
		pinged := false
		if !ev.Empty() && e.cfg.Notify != nil {
			n := len(ev.Lines)
			body := fmt.Sprintf("%d %s. Undo any of them on Today.", n, plural(n, "thing", "things"))
			if n == 0 {
				body = fmt.Sprintf("The engine restarted %d quiet %s.", ev.Restarts, plural(ev.Restarts, "run", "runs"))
			}
			pinged = e.cfg.Notify.Notify(notify.Ping{Title: "What I did without asking today", Body: body, At: now}) == nil
		}
		_ = levels.Change(e.cfg.Home, now, func(s *levels.State) error {
			s.SetDay(day, func(d *levels.DayCards) { d.Evening, d.Pinged = now.UTC(), pinged })
			return nil
		})
		moved = true
	}
	week := h.Week(now)
	local := h.Local(now)
	friday := local.Weekday() == time.Friday && !now.Before(h.At(now, levels.FridayAt)) || local.Weekday() == time.Saturday || local.Weekday() == time.Sunday
	if friday && st.Fridays[week] == "" {
		if close, keep := levels.Parked(gf.Goals, names, h, now); len(close) > 0 {
			c, err := cards.Add(e.cfg.Home, levels.FridayCard(week, close, keep), now)
			if err == nil {
				_ = levels.Change(e.cfg.Home, now, func(s *levels.State) error {
					if s.Fridays == nil {
						s.Fridays = map[string]string{}
					}
					s.Fridays[week] = c.ID
					return nil
				})
				moved = true
			}
		}
	}
	return moved
}

// trust suggests a lower level for a track where he keeps picking what
// Drover would have: TrustOf in every TrustIn, at least TrustMin times in
// two weeks, counted again from his last answer to a suggestion.
func (e *Engine) trust(ts []tracks.Track, st levels.State, h levels.Hours, now time.Time) bool {
	if !h.In(now) {
		return false
	}
	all, err := cards.Load(e.cfg.Home)
	if err != nil {
		return false
	}
	open := map[string]bool{}
	for i := range all {
		all[i].Track, _ = e.trackOf(all[i])
		if all[i].State == cards.Open && strings.HasPrefix(all[i].Source, cards.SourceDay+"trust-") {
			open[strings.TrimPrefix(all[i].Source, cards.SourceDay+"trust-")] = true
		}
	}
	moved := false
	for _, t := range ts {
		label := t.Label()
		if open[label] || t.LevelOf() == tracks.After {
			continue
		}
		s := st.Trust[label]
		tally := levels.Count(all, label, s.Since, now)
		next, ok := levels.Next(t.LevelOf(), tally)
		if !ok {
			continue
		}
		c, err := cards.Add(e.cfg.Home, levels.Ask(label, t.Name, next, tally), now)
		if err != nil {
			log.Printf("ox engine: trust card for %s: %v", label, err)
			continue
		}
		_ = levels.Change(e.cfg.Home, now, func(s *levels.State) error {
			if s.Trust == nil {
				s.Trust = map[string]levels.Suggestion{}
			}
			s.Trust[label] = levels.Suggestion{Card: c.ID, Level: next, At: now.UTC(), Since: st.Trust[label].Since}
			return nil
		})
		moved = true
	}
	return moved
}

// applyDay carries out his answer to one of the day's cards, once.
func (e *Engine) applyDay(f *goals.File, c cards.Card, now time.Time) bool {
	id := strings.TrimPrefix(c.Source, cards.SourceDay)
	switch {
	case strings.HasPrefix(id, "morning-") && c.Answer == "Go":
		day := strings.TrimPrefix(id, "morning-")
		var top []string
		for _, it := range c.Items {
			top = append(top, it.Ref)
		}
		_ = levels.Change(e.cfg.Home, now, func(s *levels.State) error {
			s.SetDay(day, func(d *levels.DayCards) { d.Top = top })
			return nil
		})
		return true
	case strings.HasPrefix(id, "friday-") && strings.HasPrefix(c.Answer, "Close "):
		ch := false
		for _, it := range c.Items {
			g := f.Goal(strings.TrimPrefix(it.Ref, "goal:"))
			if g == nil || g.State != goals.Parked {
				continue
			}
			g.State, g.Why, g.Updated = goals.Closed, "you closed it in the Friday review", now.UTC()
			ids, _ := cards.WithdrawGoal(e.cfg.Home, g.Key(), closedWhy, now)
			g.ClosedCards = ids
			ch = true
		}
		return ch
	case strings.HasPrefix(id, "trust-"):
		track := strings.TrimPrefix(id, "trust-")
		st, _ := levels.Load(e.cfg.Home)
		s := st.Trust[track]
		if c.Answer == "Yes" && s.Card == c.ID {
			if _, err := tracks.SetLevel(e.cfg.Home, track, s.Level); err != nil {
				log.Printf("ox engine: set %s's level: %v", track, err)
			}
		}
		_ = levels.Change(e.cfg.Home, now, func(st *levels.State) error {
			s := st.Trust[track]
			s.Answer, s.Since = c.Answer, now.UTC()
			st.Trust[track] = s
			return nil
		})
		return true
	}
	return false
}

// closedWhy is why a closed goal's cards were withdrawn: Reopen puts back
// exactly these.
const closedWhy = "its goal was closed in the Friday review"

// sweepDay withdraws a day card whose time passed: a morning card once
// its day's hours end (ox serve may have been off at the end), a Friday
// card once its week is over.
func (e *Engine) sweepDay(h levels.Hours, now time.Time) bool {
	all, err := cards.Load(e.cfg.Home)
	if err != nil {
		return false
	}
	moved := false
	for _, c := range all {
		if c.State != cards.Open {
			continue
		}
		id, ok := strings.CutPrefix(c.Source, cards.SourceDay)
		if !ok {
			continue
		}
		why := ""
		switch {
		case strings.HasPrefix(id, "morning-") && (strings.TrimPrefix(id, "morning-") != h.Day(now) || now.After(h.EndOn(now))):
			why = "the day ended"
		case strings.HasPrefix(id, "friday-") && strings.TrimPrefix(id, "friday-") != h.Week(now):
			why = "the week ended"
		}
		if why != "" {
			if _, err := cards.Withdraw(e.cfg.Home, c.ID, why, now); err == nil {
				moved = true
			}
		}
	}
	return moved
}

// pings tells him, only inside his hours: each new card once, and a card
// waiting 3 hours again, only when something new happened since.
func (e *Engine) pings(all []cards.Card, h levels.Hours, gf goals.File, now time.Time) bool {
	if e.cfg.Notify == nil {
		return false
	}
	if !e.baselined {
		// Cards from before ox serve started were seen already: no burst.
		for _, c := range all {
			if c.State == cards.Open && c.Pinged.IsZero() && c.Created.Before(e.started) {
				_ = cards.Pinged(e.cfg.Home, c.ID, false, e.started)
			}
		}
		e.baselined = true
		all, _ = cards.Load(e.cfg.Home)
	}
	if !h.In(now) {
		return false
	}
	var fresh []cards.Card
	moved := false
	for _, c := range cards.Active(all, now) {
		switch {
		case c.Pinged.IsZero():
			fresh = append(fresh, c)
		case now.Sub(c.Pinged) >= levels.RemindAfter && news(c, all, gf):
			if e.cfg.Notify.Notify(notify.Ping{Title: "Still waiting on you: " + string(c.Kind), Body: c.Question, Card: c.ID, Reminder: true, At: now}) == nil {
				_ = cards.Pinged(e.cfg.Home, c.ID, true, now)
				moved = true
			}
		}
	}
	if len(fresh) == 0 {
		return moved
	}
	p := notify.Ping{Title: "ox · " + string(fresh[0].Kind), Body: fresh[0].Question, Card: fresh[0].ID, At: now}
	if !fresh[0].GoesAt.IsZero() {
		p.Title = "Goes ahead in 15 minutes unless you stop it"
	}
	if strings.HasPrefix(fresh[0].Source, cards.SourceDay) {
		p.Title = "ox · your day"
	}
	if len(fresh) > 1 {
		p = notify.Ping{Title: fmt.Sprintf("%d cards wait on you", len(fresh)), Body: fresh[0].Question + " · and " + fmt.Sprint(len(fresh)-1) + " more on Today", At: now}
	}
	if e.cfg.Notify.Notify(p) == nil {
		for _, c := range fresh {
			_ = cards.Pinged(e.cfg.Home, c.ID, false, now)
		}
		moved = true
	}
	return moved
}

// news says whether something happened on a card since its last ping: the
// card changed, another card on its goal came or was answered, or its
// goal's runs moved.
func news(c cards.Card, all []cards.Card, gf goals.File) bool {
	if c.Updated.After(c.Pinged) {
		return true
	}
	for _, o := range all {
		if o.ID != c.ID && c.Goal != "" && o.Goal == c.Goal && (o.Created.After(c.Pinged) || o.AnsweredAt.After(c.Pinged)) {
			return true
		}
	}
	if id, ok := strings.CutPrefix(c.Goal, "goal:"); ok {
		if g := gf.Goal(id); g != nil {
			for _, r := range g.Runs {
				if n := len(r.Log); n > 0 && r.Log[n-1].At.After(c.Pinged) {
					return true
				}
			}
		}
	}
	return false
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// UndoAuto undoes ox's own answer to one of the engine's Start cards the
// way the card's Undo says: what started stops. Nothing merges.
func (e *Engine) UndoAuto(c cards.Card) error {
	if !isEngine(c) || !c.ByOx() || !c.Undone.IsZero() {
		return errors.New("that isn't ox's own answer to the engine's card")
	}
	id := strings.TrimPrefix(c.Source, cards.SourceEngine)
	var err error
	switch {
	case goals.ValidID(id):
		err = e.endGoal(id, goals.Stopped, "you undid ox starting it")
	case goals.ValidRunID(id):
		err = e.StopRun(id)
	default:
		return errors.New("that card starts nothing ox can stop")
	}
	if err != nil {
		return err
	}
	_, err = cards.Undid(e.cfg.Home, c.ID, e.cfg.Now())
	e.changed()
	return err
}

// Reopen parks again a goal he closed in the Friday review, with the
// cards it had.
func (e *Engine) Reopen(goalID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.cfg.Now()
	err := goals.Change(e.cfg.Home, func(f *goals.File) error {
		g := f.Goal(goalID)
		if g == nil {
			return ErrNotFound
		}
		if g.State != goals.Closed {
			return fmt.Errorf("the goal is %s, not closed", g.State)
		}
		g.State, g.Why, g.Updated, g.Parked = goals.Parked, "you reopened it", now.UTC(), now.UTC()
		for _, id := range g.ClosedCards {
			_, _ = cards.Restore(e.cfg.Home, id, closedWhy, now)
		}
		g.ClosedCards = nil
		return nil
	})
	if err == nil {
		e.changed()
		e.Kick()
	}
	return err
}

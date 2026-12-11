package engine

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/goals"
)

// The engine's API: what Today's pages call, and what Drover's typed tools
// (slice 2b) will. Every call changes the goals file under the engine's
// lock, then lets the next tick carry it out.

// ErrNotFound is a goal or run that isn't there.
var ErrNotFound = goals.ErrNotFound

// messageMax keeps a message to a run to a page.
const messageMax = 4000

// NewGoal makes a goal and raises its Start card, which holds the brief.
// His Go approves the brief and starts its first run.
func (e *Engine) NewGoal(g goals.Goal, runs []goals.RunSpec) (goals.Goal, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.cfg.Now()
	out, err := goals.New(e.cfg.Home, g, runs, now)
	if err != nil {
		return goals.Goal{}, err
	}
	err = goals.Change(e.cfg.Home, func(f *goals.File) error {
		g := f.Goal(out.ID)
		if g == nil || g.Card != "" {
			return goals.ErrUnchanged
		}
		if wait, _ := e.profileWait(g, nil, now); !wait {
			e.raiseStart(g, now)
		}
		out = *g
		return nil
	})
	e.changed()
	return out, err
}

// ChangeBrief changes a goal's brief before his Go: the Start card shows
// the new one.
func (e *Engine) ChangeBrief(goalID, brief string) (goals.Goal, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	g, err := goals.ChangeBrief(e.cfg.Home, goalID, brief, e.cfg.Now())
	if err == nil {
		e.changed()
	}
	return g, err
}

// StartRun adds a run to a goal. Until levels land every track asks him,
// so it starts once he says Go on its Start card.
func (e *Engine) StartRun(goalID string, rs goals.RunSpec) (goals.Run, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	r, err := goals.AddRun(e.cfg.Home, goalID, rs, e.cfg.Now())
	if err == nil {
		e.changed()
		e.Kick()
	}
	return r, err
}

// Message sends his words to a run. A run at work reads them when its turn
// ends; one waiting on its question takes them as his answer. It says what
// happens, in a sentence.
func (e *Engine) Message(runID, text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", errors.New("write a message first")
	}
	if len([]rune(text)) > messageMax {
		return "", fmt.Errorf("keep the message under %d characters", messageMax)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.cfg.Now()
	said := ""
	err := goals.Change(e.cfg.Home, func(f *goals.File) error {
		_, r := f.Run(runID)
		if r == nil {
			return ErrNotFound
		}
		msg := "A message from Ashvin: " + text
		switch {
		case !r.State.Live():
			return fmt.Errorf("the run has %s", endedWords(r.State))
		case r.State == goals.Flying:
			return errors.New("you're flying it: write in its chat")
		case r.State == goals.Waiting && r.Does == doesAsk:
			if r.Card != "" {
				_, _ = cards.Withdraw(e.cfg.Home, r.Card, "you messaged the run instead", now)
			}
			r.Card, r.Wait, r.Does, r.State = "", "", "", goals.Working
			r.Inbox = append(r.Inbox, msg)
			said = "Sent. It takes your message as the answer to its question."
		case r.State == goals.Waiting && (r.Does == doesFailed || r.Does == doesStuck || r.Does == doesCheck):
			// a run stalled on "try again?": his message is his go, with what to do
			if r.Card != "" {
				_, _ = cards.Withdraw(e.cfg.Home, r.Card, "you messaged the run instead", now)
			}
			switch r.Does {
			case doesStuck:
				r.Restarts, r.Session = 0, ""
				r.Inbox = append(r.Inbox, restartNote(*r))
			case doesCheck:
				r.Fixes = 0
				r.Inbox = append(r.Inbox, fixNote(*r))
			}
			r.Card, r.Wait, r.Does, r.State = "", "", "", goals.Working
			r.Inbox = append(r.Inbox, msg)
			said = "Sent. It carries on with your message."
		case r.State == goals.Working && e.live[r.ID] != nil:
			r.Inbox = append(r.Inbox, msg)
			said = "It reads your message when this turn ends."
		default:
			r.Inbox = append(r.Inbox, msg)
			said = "It reads your message when it next works."
		}
		r.Logf(now, "you sent it a message")
		return nil
	})
	if err != nil {
		return "", err
	}
	e.changed()
	e.Kick()
	return said, nil
}

// DroverNote is Drover's message to a run. It goes in the run's inbox as
// Drover's, never as his: a run waiting on his card waits for his answer,
// and a note from Drover doesn't answer it, withdraw it or restart the run.
func (e *Engine) DroverNote(runID, text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", errors.New("write a message first")
	}
	if len([]rune(text)) > messageMax {
		return "", fmt.Errorf("keep the message under %d characters", messageMax)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.cfg.Now()
	said := ""
	err := goals.Change(e.cfg.Home, func(f *goals.File) error {
		_, r := f.Run(runID)
		if r == nil {
			return ErrNotFound
		}
		switch {
		case !r.State.Live():
			return fmt.Errorf("the run has %s", endedWords(r.State))
		case r.State == goals.Flying:
			return errors.New("Ashvin is flying it: only he writes to it")
		case r.State == goals.Waiting:
			return errors.New("the run waits on Ashvin's card: his answer goes there, not a note from Drover")
		}
		r.Inbox = append(r.Inbox, "A note from Drover, Ashvin's assistant, not from Ashvin: "+text)
		said = "It reads Drover's note when it next works."
		if r.State == goals.Working && e.live[r.ID] != nil {
			said = "It reads Drover's note when this turn ends."
		}
		r.Logf(now, "Drover sent it a note")
		return nil
	})
	if err != nil {
		return "", err
	}
	e.changed()
	e.Kick()
	return said, nil
}

func endedWords(s goals.RunState) string {
	if s == goals.RunDone {
		return "finished: its PR merged"
	}
	return "stopped"
}

// StopRun ends a run for good: its agent, its card. Nothing merges.
func (e *Engine) StopRun(runID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.cfg.Now()
	err := goals.Change(e.cfg.Home, func(f *goals.File) error {
		g, r := f.Run(runID)
		if r == nil {
			return ErrNotFound
		}
		if !r.State.Live() {
			return goals.ErrUnchanged
		}
		e.stopRun(g, r, "you stopped it", now)
		return nil
	})
	if err == nil {
		e.changed()
	}
	return err
}

// StopGoal ends a goal and every run in it, and withdraws its cards.
func (e *Engine) StopGoal(goalID string) error {
	return e.endGoal(goalID, goals.Stopped, "you stopped it")
}

func (e *Engine) endGoal(goalID string, to goals.State, why string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.cfg.Now()
	err := goals.Change(e.cfg.Home, func(f *goals.File) error {
		g := f.Goal(goalID)
		if g == nil {
			return ErrNotFound
		}
		if g.State.Ended() {
			return goals.ErrUnchanged
		}
		for i := range g.Runs {
			if g.Runs[i].State.Live() {
				e.stopRun(g, &g.Runs[i], "the goal was stopped", now)
			}
		}
		g.State, g.Why, g.Updated = to, why, now.UTC()
		_, _ = cards.WithdrawGoal(e.cfg.Home, g.Key(), "the goal was "+string(to), now)
		return nil
	})
	if err == nil {
		e.changed()
	}
	return err
}

// MoveGoal moves a goal, and its open cards, to another track. It
// returns the track it was on, so the move can be undone.
func (e *Engine) MoveGoal(goalID, track string) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.cfg.Now()
	var from string
	err := goals.Change(e.cfg.Home, func(f *goals.File) error {
		g := f.Goal(goalID)
		if g == nil {
			return ErrNotFound
		}
		if g.Track == track {
			return fmt.Errorf("%s is already on that track", goalID)
		}
		from = g.Track
		g.Track, g.Updated = track, now.UTC()
		return nil
	})
	if err != nil {
		return "", err
	}
	if _, err := cards.Retrack(e.cfg.Home, goals.Key(goalID), track, now); err != nil {
		return from, fmt.Errorf("moved the goal, but not its cards: %w", err)
	}
	e.changed()
	return from, nil
}

// Park parks a goal: its runs pause at their next step and nothing new
// starts in it. Its cards stay.
func (e *Engine) Park(goalID string) error {
	return e.setGoal(goalID, goals.Active, goals.Parked, "you parked it")
}

// Unpark carries a parked goal on.
func (e *Engine) Unpark(goalID string) error {
	return e.setGoal(goalID, goals.Parked, goals.Active, "")
}

func (e *Engine) setGoal(goalID string, from, to goals.State, why string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.cfg.Now()
	err := goals.Change(e.cfg.Home, func(f *goals.File) error {
		g := f.Goal(goalID)
		if g == nil {
			return ErrNotFound
		}
		if g.State != from {
			return fmt.Errorf("the goal is %s", g.State)
		}
		g.State, g.Why, g.Updated = to, why, now.UTC()
		if to == goals.Parked {
			g.Parked = now.UTC()
		}
		return nil
	})
	if err == nil {
		e.changed()
		e.Kick()
	}
	return err
}

// StopEverything turns the off switch on: every run pauses at its next
// step and nothing new starts. Cards stay where they are. by says where it
// was pressed. Only his click turns it back off (TurnOn).
func (e *Engine) StopEverything(by string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.cfg.Now()
	err := goals.Change(e.cfg.Home, func(f *goals.File) error {
		if f.Off.On {
			return goals.ErrUnchanged
		}
		f.Off = goals.Off{On: true, Since: now.UTC(), By: by}
		for _, a := range e.live {
			a.pause = true
		}
		return nil
	})
	if err == nil {
		e.changed()
	}
	return err
}

// TurnOn turns the off switch off: paused runs carry on and starts resume.
// It's for his click on a page only: Drover's tools never call it.
func (e *Engine) TurnOn() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	err := goals.Change(e.cfg.Home, func(f *goals.File) error {
		if !f.Off.On {
			return goals.ErrUnchanged
		}
		f.Off = goals.Off{}
		for _, a := range e.live {
			a.pause = false
		}
		return nil
	})
	if err == nil {
		e.changed()
		e.Kick()
	}
	return err
}

// Off is the off switch as it stands.
func (e *Engine) Off() goals.Off {
	f, _ := goals.Load(e.cfg.Home)
	return f.Off
}

// CanFly says whether You fly is offered here.
func (e *Engine) CanFly() bool { return e.cfg.Fly != nil }

// Fly hands a run to him: its turn ends now, and his own chat with it opens
// in its worktree, carrying its session on. Drover and the engine leave it
// alone until he hands it back (Autopilot).
func (e *Engine) Fly(runID string) (string, error) {
	if e.cfg.Fly == nil {
		return "", errors.New("You fly needs Drover chats, which don't run here")
	}
	e.mu.Lock()
	var done chan struct{}
	err := goals.Change(e.cfg.Home, func(f *goals.File) error {
		_, r := f.Run(runID)
		if r == nil {
			return ErrNotFound
		}
		switch {
		case r.State == goals.Flying:
			return goals.ErrUnchanged
		case !r.State.Live():
			return fmt.Errorf("the run has %s", endedWords(r.State))
		case r.Crew == "":
			return errors.New("the run hasn't started yet: there's nothing to fly")
		}
		if a := e.live[r.ID]; a != nil {
			done = a.done
			e.end(r.ID, whyFly)
		}
		r.State, r.Mode = goals.Flying, goals.Fly
		return nil
	})
	e.mu.Unlock()
	if err != nil {
		return "", err
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(20 * time.Second):
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.cfg.Now()
	var chat string
	err = goals.Change(e.cfg.Home, func(f *goals.File) error {
		g, r := f.Run(runID)
		if r == nil {
			return ErrNotFound
		}
		if r.Chat != "" {
			chat = r.Chat
			return goals.ErrUnchanged
		}
		session := ""
		if r.Agent == "claude" {
			session = r.Session
		}
		ent, _ := e.entry(r)
		var err error
		chat, err = e.cfg.Fly.Fly(FlyRun{ID: r.ID, Title: fmt.Sprintf("Run %d: %s", r.N, r.Title), Dir: e.Worktree(*r), Session: session, Brief: ent.Brief.Prompt()})
		if err != nil {
			r.State, r.Mode = goals.Working, goals.Autopilot
			return err
		}
		r.Chat = chat
		if r.Card != "" {
			_, _ = cards.Withdraw(e.cfg.Home, r.Card, "you took the controls", now)
			r.Card, r.Wait, r.Does = "", "", ""
		}
		r.Logf(now, "you took the controls in its own chat")
		_ = g
		return nil
	})
	e.changed()
	return chat, err
}

// Autopilot hands a run he flew back to the engine: his chat closes and the
// run carries on from where he left it, on the same session.
func (e *Engine) Autopilot(runID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.cfg.Now()
	err := goals.Change(e.cfg.Home, func(f *goals.File) error {
		_, r := f.Run(runID)
		if r == nil {
			return ErrNotFound
		}
		if r.State != goals.Flying {
			return goals.ErrUnchanged
		}
		if r.Chat != "" && e.cfg.Fly != nil {
			session, err := e.cfg.Fly.Land(r.Chat)
			if err != nil {
				return err
			}
			if session != "" && r.Agent == "claude" {
				r.Session = session
			}
		}
		r.Chat, r.Mode, r.State = "", goals.Autopilot, goals.Working
		r.Inbox = append(r.Inbox, "Ashvin flew this run for a while and handed it back to you. Look at where the worktree is now, then carry on toward the brief.")
		r.Logf(now, "you handed it back to autopilot")
		return nil
	})
	if err == nil {
		e.changed()
		e.Kick()
	}
	return err
}

// Answered carries out his answer to one of the engine's cards, as soon as
// he gives it. A card he answered from a terminal is picked up on the next
// tick instead.
func (e *Engine) Answered(c cards.Card) error {
	if !isEngine(c) && !isDay(c) || c.Thread != "" {
		return fmt.Errorf("card %s isn't the engine's", c.ID)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.cfg.Now()
	err := goals.Change(e.cfg.Home, func(f *goals.File) error {
		done := false
		if isDay(c) {
			done = e.applyDay(f, c, now)
		} else {
			done = e.apply(f, c, now)
		}
		if !done {
			return goals.ErrUnchanged
		}
		return nil
	})
	if err == nil || errors.Is(err, goals.ErrUnchanged) {
		_ = cards.Delivered(e.cfg.Home, c.ID, now)
	}
	e.changed()
	e.Kick()
	return err
}

// Live is what the engine has at work now, by run: the turn's kind and how
// many events it has seen, so a page can tell when a run moved.
type Live struct {
	Kind   string
	Events int
	Last   time.Time
}

// Working lists the runs with a turn at work.
func (e *Engine) Working() map[string]Live {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := map[string]Live{}
	for id, a := range e.live {
		out[id] = Live{Kind: a.kind, Events: e.events[id], Last: e.seen[id]}
	}
	return out
}

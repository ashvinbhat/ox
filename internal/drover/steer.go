package drover

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

// Steering: he can write to Drover while it works. His message goes to
// Claude at once and Claude takes it in after the tool call it's on,
// before its next step; Claude echoes it back then (--replay-user-
// messages), and the chat shows "Drover read this before its next step".
// Or it waits until the turn ends ("After it's done"), held in Queued.

// How is when a message of his reaches a Drover chat that's working.
type How string

const (
	HowNow   How = ""      // before Drover's next step
	HowAfter How = "after" // once the turn ends
)

// Tell sends his message to a chat. A Drover chat that's working reads it
// before its next step, or, with HowAfter, gets it when the turn ends. A
// chat that continues a thread or flies a run refuses it while busy.
func (m *Manager) Tell(id, text, context string, how How) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return errors.New("the message is empty")
	}
	meta, err := m.cfg.Store.Get(id)
	if err != nil {
		return err
	}
	if roleOf(meta) != roleDrover {
		return m.send(id, text, context)
	}
	m.sendMu.Lock()
	m.mu.Lock()
	p := m.live[id]
	working := p != nil && p.busy && !p.stopping
	m.mu.Unlock()
	if !working {
		m.sendMu.Unlock()
		return m.send(id, text, context)
	}
	defer m.sendMu.Unlock()
	if how == HowAfter {
		_, err := m.cfg.Store.Update(id, m.cfg.Now(), func(c *Meta) {
			if c.Queued != "" {
				text = c.Queued + "\n\n" + text
			}
			c.Queued = text
		})
		m.changed(id)
		return err
	}
	you := Event{Time: m.cfg.Now(), Kind: KindYou, Text: text, Context: strings.TrimSpace(context), Steer: true}
	if note := undidNote(meta.Undid); note != "" {
		you.Context = strings.TrimSpace(you.Context + "\n\n" + note)
	}
	if _, err := m.cfg.Store.Append(id, you); err != nil {
		return err
	}
	if len(meta.Undid) > 0 {
		_, _ = m.cfg.Store.Update(id, m.cfg.Now(), func(c *Meta) { c.Undid = c.Undid[min(len(meta.Undid), len(c.Undid)):] })
	}
	line, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": content(you)}})
	m.mu.Lock()
	_, werr := p.stdin.Write(append(line, '\n'))
	m.mu.Unlock()
	m.notify(id)
	if werr != nil {
		return errors.New("Drover's process closed before it took the message")
	}
	return nil
}

// SayIn is Say from the track he's on ("" for none), with a working
// Drover's choice: read before its next step, or after the turn. The
// track stays on the chat, so the plan or goal his words start goes under
// it.
func (m *Manager) SayIn(track, text, context string, how How) (Meta, error) {
	if strings.TrimSpace(text) == "" {
		return Meta{}, errors.New("the message is empty")
	}
	meta, err := m.mainChat()
	if err != nil {
		return Meta{}, err
	}
	was := meta.Track
	if meta, err = m.cfg.Store.Update(meta.ID, m.cfg.Now(), func(c *Meta) { c.Track = track }); err != nil {
		return Meta{}, err
	}
	if err := m.Tell(meta.ID, text, context, how); err != nil {
		_, _ = m.cfg.Store.Update(meta.ID, m.cfg.Now(), func(c *Meta) { c.Track = was })
		return Meta{}, err
	}
	return meta, nil
}

// markRead notes that Drover read a message he sent mid-turn: the latest
// one not read yet whose words Claude echoed.
func (m *Manager) markRead(id, text string) {
	evs, _ := m.cfg.Store.Events(id)
	read := map[int]bool{}
	for _, ev := range evs {
		if ev.Kind == KindRead {
			n, _ := strconv.Atoi(ev.ID)
			read[n] = true
		}
	}
	text = strings.TrimSpace(text)
	for i := len(evs) - 1; i >= 0; i-- {
		ev := evs[i]
		if ev.Kind == KindYou && ev.Steer && !read[ev.Seq] && strings.TrimSpace(content(ev)) == text {
			m.log(id, Event{Kind: KindRead, ID: strconv.Itoa(ev.Seq)})
			return
		}
	}
}

// sendAfter sends what he held for the end of a Drover chat's turn.
func (m *Manager) sendAfter(id string) {
	meta, err := m.cfg.Store.Get(id)
	if err != nil || meta.Queued == "" || roleOf(meta) != roleDrover {
		return
	}
	_ = m.SendQueued(id)
}

// holdAfter keeps a held message from going once he stops the turn: it
// goes back in the input box.
func (m *Manager) holdAfter(id string) {
	meta, err := m.cfg.Store.Get(id)
	if err != nil || meta.Queued == "" || roleOf(meta) != roleDrover {
		return
	}
	_ = m.Unqueue(id)
}

// Steers says whether the chat is Drover's own, where he can write while
// it works: a thread's or a run's chat waits for its turn to end.
func (m Meta) Steers() bool { return roleOf(m) == roleDrover }

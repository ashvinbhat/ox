package drover

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

// Steering: he can write to any chat while it works, Drover's own, a
// thread's or a run's. His message goes to Claude at once and Claude takes
// it in after the tool call it's on, before its next step; Claude echoes it
// back then (--replay-user-messages), and the chat shows "Drover read this
// before its next step". Or it waits until the turn ends ("After it's
// done"), held in Queued. While a permission card waits, his message is
// his answer: the call doesn't run, and Claude reads his words as why.

// How is when a message of his reaches a Drover chat that's working.
type How string

const (
	HowNow   How = ""      // before Drover's next step
	HowAfter How = "after" // once the turn ends
)

// Tell sends his message to a chat. A chat waiting on a card takes it as
// his answer: each waiting call is denied with his words. A chat that's
// working reads it before its next step, or, with HowAfter, gets it when
// the turn ends.
func (m *Manager) Tell(id, text, context string, how How) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return errors.New("the message is empty")
	}
	meta, err := m.cfg.Store.Get(id)
	if err != nil {
		return err
	}
	m.sendMu.Lock()
	m.mu.Lock()
	var cards []string
	for card, pm := range m.permits {
		if pm.chat == id {
			cards = append(cards, card)
		}
	}
	if len(cards) > 0 {
		m.mu.Unlock()
		defer m.sendMu.Unlock()
		return m.wrote(meta, cards, text, context)
	}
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

// wrote closes the cards waiting in a chat with his message: each call is
// denied with his words as why, so Claude reads them before its next step,
// and the chat shows his message as read.
func (m *Manager) wrote(meta Meta, cards []string, text, context string) error {
	you := Event{Time: m.cfg.Now(), Kind: KindYou, Text: text, Context: strings.TrimSpace(context), Steer: true}
	if note := undidNote(meta.Undid); note != "" {
		you.Context = strings.TrimSpace(you.Context + "\n\n" + note)
	}
	evs, err := m.cfg.Store.Append(meta.ID, you)
	if err != nil {
		return err
	}
	if len(meta.Undid) > 0 {
		_, _ = m.cfg.Store.Update(meta.ID, m.cfg.Now(), func(c *Meta) { c.Undid = c.Undid[min(len(meta.Undid), len(c.Undid)):] })
	}
	said := content(you)
	for _, card := range cards {
		m.mu.Lock()
		pm := m.permits[card]
		delete(m.permits, card)
		if pm != nil {
			pm.said = said
		}
		m.mu.Unlock()
		if pm == nil {
			continue // answered meanwhile
		}
		m.log(meta.ID, Event{Time: m.cfg.Now(), Kind: KindDecided, ID: card, Decision: Wrote})
		pm.answer <- Wrote
	}
	if len(evs) > 0 {
		m.log(meta.ID, Event{Kind: KindRead, ID: strconv.Itoa(evs[len(evs)-1].Seq)})
	}
	m.settle(meta.ID)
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

// sendAfter sends what he held for the end of a chat's turn.
func (m *Manager) sendAfter(id string) {
	meta, err := m.cfg.Store.Get(id)
	if err != nil || meta.Queued == "" {
		return
	}
	_ = m.SendQueued(id)
}

// holdAfter keeps a held message from going once he stops the turn: it
// goes back in the input box.
func (m *Manager) holdAfter(id string) {
	meta, err := m.cfg.Store.Get(id)
	if err != nil || meta.Queued == "" {
		return
	}
	_ = m.Unqueue(id)
}

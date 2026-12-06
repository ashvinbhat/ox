package drover

import (
	"errors"
	"fmt"
	"regexp"
)

// FlyRef is an engine run he takes the controls of: its id, a title, its
// worktree, its Claude session (empty for a Codex run) and its brief.
type FlyRef struct {
	Run, Title, Dir, Session, Brief string
}

var runRef = regexp.MustCompile(`^g[0-9]{1,9}-[0-9]{1,6}$`)

// FlyNote leads his first message in a chat flying a run: the run's brief
// asked for ox's blocks, and a chat with him wants plain words.
const FlyNote = "He flies this run himself now, in this chat: talk to him in plain words. Until he hands it back, write no <ox-step>, <ox-ask> or <ox-report> blocks; ask him here instead."

// Fly opens his own chat with a run: in its worktree, resuming the run's
// Claude session, which is ox's own (no desktop thread to fork). A run with
// no session gets a fresh chat that sends its brief with his first
// message. A chat already open for the run is reused.
func (m *Manager) Fly(r FlyRef) (Meta, error) {
	if !runRef.MatchString(r.Run) {
		return Meta{}, fmt.Errorf("%q isn't a run", r.Run)
	}
	if !isDir(r.Dir) {
		return Meta{}, fmt.Errorf("run %s has no worktree to fly in", r.Run)
	}
	if r.Session != "" && !sessionID.MatchString(r.Session) {
		return Meta{}, fmt.Errorf("run %s's session %q isn't Claude's", r.Run, r.Session)
	}
	m.forkMu.Lock()
	defer m.forkMu.Unlock()
	if meta, ok := m.forRun(r.Run); ok {
		if meta.State == StateClosed {
			if err := m.Reopen(meta.ID); err != nil {
				return Meta{}, err
			}
		}
		return m.cfg.Store.Get(meta.ID)
	}
	meta, err := m.cfg.Store.Create(clipRunes(firstLine(r.Title), 70), nil, "", m.cfg.Now())
	if err != nil {
		return Meta{}, err
	}
	meta, err = m.cfg.Store.Update(meta.ID, m.cfg.Now(), func(c *Meta) {
		c.Run, c.Dir = r.Run, r.Dir
		if r.Session != "" {
			c.Session, c.Started = r.Session, true
		} else {
			c.Brief = r.Brief
		}
	})
	m.changed(meta.ID)
	return meta, err
}

// Land closes his chat with a run and says the Claude session it ended on,
// for the run to carry on.
func (m *Manager) Land(id string) (string, error) {
	meta, err := m.cfg.Store.Get(id)
	if err != nil {
		return "", err
	}
	if meta.Run == "" {
		return "", errors.New("that chat isn't flying a run")
	}
	if meta.State == StateWorking || meta.State == StatePermit {
		return "", errors.New("the chat is mid-turn: stop it or let it finish first")
	}
	if err := m.Close(id); err != nil {
		return "", err
	}
	if !meta.Started {
		return "", nil
	}
	return meta.Session, nil
}

// forRun is the chat he flies a run in, if there is one.
func (m *Manager) forRun(run string) (Meta, bool) {
	chats, _ := m.cfg.Store.List()
	for _, c := range chats {
		if c.Run == run {
			return c, true
		}
	}
	return Meta{}, false
}

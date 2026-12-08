package drover

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// A chat that continues a desktop thread is a copy of the thread as it was
// when the chat forked it. When he carries on in the app after that, the
// copy no longer knows the thread: his next reply in ox makes a fresh copy
// from the thread's session as it is now, and tells it what the old copy
// did. The old chat is closed, kept, and linked from the new one.

// lastEntryStep and lastEntryMost bound how far back LastEntry reads: a
// transcript's last lines can be large, but never this large.
const (
	lastEntryStep = 256 << 10
	lastEntryMost = 32 << 20
)

// LastEntry is a transcript's last entry with a uuid and a time: where a
// fork made now copies the thread up to.
func LastEntry(path string) (string, time.Time, error) {
	return lastWhere(path, func(string) bool { return true })
}

// LastReply is when a transcript's thread last replied: its last
// assistant entry.
func LastReply(path string) (time.Time, error) {
	_, at, err := lastWhere(path, func(typ string) bool { return typ == "assistant" })
	return at, err
}

// lastWhere is a transcript's last entry of a type want takes, read from
// the end.
func lastWhere(path string, want func(typ string) bool) (string, time.Time, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", time.Time{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", time.Time{}, err
	}
	size := fi.Size()
	for n := int64(lastEntryStep); ; n *= 2 {
		n = min(n, size)
		buf := make([]byte, n)
		if _, err := f.ReadAt(buf, size-n); err != nil && !errors.Is(err, io.EOF) {
			return "", time.Time{}, err
		}
		lines := bytes.Split(buf, []byte{'\n'})
		first := 0
		if n < size {
			first = 1 // the read starts mid-line
		}
		for i := len(lines) - 1; i >= first; i-- {
			var e struct {
				Type string    `json:"type"`
				UUID string    `json:"uuid"`
				At   time.Time `json:"timestamp"`
			}
			if json.Unmarshal(bytes.TrimSpace(lines[i]), &e) == nil && e.UUID != "" && !e.At.IsZero() && want(e.Type) {
				return e.UUID, e.At, nil
			}
		}
		if n == size || n >= lastEntryMost {
			return "", time.Time{}, fmt.Errorf("%s has no such entry with a uuid and a time", path)
		}
	}
}

// MovedOn says whether a desktop thread moved on in the app since the chat
// forked it: the thread now runs another session, or a turn began after
// the fork point. A chat forked before ox kept the point counts from when
// it was made.
func MovedOn(m Meta, session string, turns []HistoryTurn) bool {
	if m.Fork == "" || !m.Started {
		return false
	}
	if session != "" && session != m.Fork {
		return true
	}
	at := m.ForkAt
	if at.IsZero() {
		at = m.Created
	}
	for i := len(turns) - 1; i >= 0; i-- {
		if turns[i].Start.After(at) {
			return true
		}
	}
	return false
}

// Limits on what a fresh copy hears of the old one.
const (
	noteSaid    = 400  // each of his messages
	noteAnswer  = 800  // each of its last words
	noteItems   = 12   // the latest lines
	noteMaxText = 6000 // the whole note
)

// CopyNote is what a fresh copy hears of the old copy with his first
// message: his messages there and its last words in each turn, the latest
// ones, clipped. Empty when the old copy did nothing.
func CopyNote(evs []Event) string {
	var lines []string
	last := ""
	for _, ev := range evs {
		switch ev.Kind {
		case KindYou:
			if t := strings.TrimSpace(ev.Text); t != "" {
				lines = append(lines, fmt.Sprintf("- He wrote: %q", clipRunes(oneLine(t), noteSaid)))
			}
		case KindDrover:
			last = ev.Text
		case KindEnd:
			if t := strings.TrimSpace(last); t != "" {
				lines = append(lines, fmt.Sprintf("- It answered: %q", clipRunes(oneLine(t), noteAnswer)))
			}
			last = ""
		}
	}
	if len(lines) == 0 {
		return ""
	}
	skipped := 0
	if len(lines) > noteItems {
		skipped = len(lines) - noteItems
		lines = lines[skipped:]
	}
	var b strings.Builder
	b.WriteString("Before this message, Ashvin continued this thread in ox, in an earlier copy forked before the thread moved on in the app. That copy is closed. What happened there, oldest first")
	if skipped > 0 {
		fmt.Fprintf(&b, " (the last %d of %d lines)", noteItems, noteItems+skipped)
	}
	b.WriteString(":\n")
	b.WriteString(strings.Join(lines, "\n"))
	b.WriteString("\nIts commands and edits ran in this folder too: check the files before you redo anything.")
	return clipRunes(b.String(), noteMaxText)
}

// recordFork keeps where a fork starting now copies the thread up to. ox
// can't read it without the transcripts' folder; the chat then counts
// from when it was made (MovedOn).
func (m *Manager) recordFork(meta Meta) {
	if m.cfg.Projects == "" {
		return
	}
	path, err := FindTranscript(m.cfg.Projects, meta.Fork)
	if err != nil {
		return
	}
	id, at, err := LastEntry(path)
	if err != nil {
		return
	}
	_, _ = m.cfg.Store.Update(meta.ID, m.cfg.Now(), func(c *Meta) { c.ForkUUID, c.ForkAt = id, at })
}

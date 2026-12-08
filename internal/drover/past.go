package drover

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"

	"github.com/google/uuid"
)

// A chat starts fresh: its Claude session ends and a new one begins,
// seeded with what carries over. The chat keeps its id, so cards, acts
// and plans that name it still find it; the old session's log moves to
// chats/<id>/past/<stamp>.jsonl, with a record beside it, readable from
// Archive.

// Past is a session a chat started fresh from.
type Past struct {
	Chat    string    `json:"chat"`
	Stamp   string    `json:"stamp"` // 20261207-083012: its files' name
	Title   string    `json:"title"`
	Track   string    `json:"track,omitempty"`
	Main    bool      `json:"main,omitempty"`
	Session string    `json:"session"`
	From    time.Time `json:"from"`
	To      time.Time `json:"to"`
	Why     string    `json:"why"` // what started the next one: the morning, or New chat
}

// URL is the past session's page.
func (p Past) URL() string { return "/chats/" + p.Chat + "/past/" + p.Stamp }

// pastStamp is a past session's name.
var pastStamp = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}$`)

// ErrNothingYet is a chat with nothing of his in it to start fresh from.
var ErrNothingYet = errors.New("this chat has nothing in it yet, so there's nothing to start fresh from")

// rotate ends a chat's session: its log goes to past/, a new log starts
// with the fresh line (numbered after the old log, so the page's block
// ids never repeat), and the chat gets a new Claude session. The caller
// closes the chat's process first.
func (s *Store) rotate(id string, now time.Time, why, line, seed string) (Meta, Past, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.Get(id)
	if err != nil {
		return Meta{}, Past{}, err
	}
	evs, err := s.Events(id)
	if err != nil {
		return Meta{}, Past{}, err
	}
	his := false
	last := 0
	for _, ev := range evs {
		if ev.Kind == KindYou {
			his = true
		}
		last = ev.Seq
	}
	if !his {
		return m, Past{}, ErrNothingYet
	}
	from := m.Fresh
	if from.IsZero() {
		from = m.Created
	}
	p := Past{Chat: id, Stamp: now.UTC().Format("20060102-150405"), Title: m.Title, Track: m.OnTrack(), Main: m.Main, Session: m.Session, From: from, To: now, Why: why}
	dir := filepath.Join(s.dir(id), "past")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Meta{}, Past{}, err
	}
	logPath := filepath.Join(dir, p.Stamp+".jsonl")
	if _, err := os.Stat(logPath); err == nil {
		return Meta{}, Past{}, errors.New("it just started fresh")
	}
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return Meta{}, Past{}, err
	}
	if err := os.WriteFile(filepath.Join(dir, p.Stamp+".json"), append(b, '\n'), 0o600); err != nil {
		return Meta{}, Past{}, err
	}
	if err := os.Rename(filepath.Join(s.dir(id), "events.jsonl"), logPath); err != nil {
		return Meta{}, Past{}, err
	}
	fresh := Event{Seq: last + 1, Time: now, Kind: KindFresh, Text: line, ID: p.Stamp, Context: p.URL()}
	fb, err := json.Marshal(fresh)
	if err != nil {
		return Meta{}, Past{}, err
	}
	if err := os.WriteFile(filepath.Join(s.dir(id), "events.jsonl"), append(fb, '\n'), 0o600); err != nil {
		return Meta{}, Past{}, err
	}
	if s.seq == nil {
		s.seq = map[string]int{}
	}
	s.seq[id] = fresh.Seq
	m.Session, m.Started, m.Fresh, m.Seed = uuid.NewString(), false, now, seed
	m.Handed, m.Draft = nil, ""
	if m.State != StateWorking && m.State != StatePermit {
		m.State, m.Closed = StateYours, time.Time{}
	}
	m.Updated = now
	return m, p, s.writeMeta(m)
}

// Pasts are a chat's past sessions, newest first.
func (s *Store) Pasts(id string) []Past {
	if !validID(id) {
		return nil
	}
	ents, _ := os.ReadDir(filepath.Join(s.dir(id), "past"))
	var out []Past
	for _, e := range ents {
		name, ok := cutSuffix(e.Name(), ".json")
		if !ok || !pastStamp.MatchString(name) {
			continue
		}
		if p, err := s.Past(id, name); err == nil {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].To.After(out[j].To) })
	return out
}

// Past reads one past session's record.
func (s *Store) Past(id, stamp string) (Past, error) {
	if !validID(id) || !pastStamp.MatchString(stamp) {
		return Past{}, os.ErrNotExist
	}
	b, err := os.ReadFile(filepath.Join(s.dir(id), "past", stamp+".json"))
	if err != nil {
		return Past{}, err
	}
	var p Past
	if err := json.Unmarshal(b, &p); err != nil {
		return Past{}, fmt.Errorf("chat %s's past session %s: %w", id, stamp, err)
	}
	p.Chat, p.Stamp = id, stamp
	return p, nil
}

// PastEvents reads a past session's log.
func (s *Store) PastEvents(id, stamp string) ([]Event, error) {
	if !validID(id) || !pastStamp.MatchString(stamp) {
		return nil, os.ErrNotExist
	}
	f, err := os.Open(filepath.Join(s.dir(id), "past", stamp+".jsonl"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<16), 16<<20)
	for sc.Scan() {
		var ev Event
		if json.Unmarshal(sc.Bytes(), &ev) == nil {
			out = append(out, ev)
		}
	}
	return out, sc.Err()
}

func cutSuffix(s, suffix string) (string, bool) {
	if len(s) > len(suffix) && s[len(s)-len(suffix):] == suffix {
		return s[:len(s)-len(suffix)], true
	}
	return s, false
}

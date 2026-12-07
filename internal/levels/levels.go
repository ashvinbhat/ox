// Package levels keeps how much ox asks him: his hours, his "Didn't need
// to ask me" rules, what earned trust has suggested, and the day's own
// cards (the morning top 3, the evening note, Friday's parked goals). One
// file, ~/.ox/levels/levels.json, changed under filelock.With. A track's
// level itself lives on the track, in tracks.yaml.
package levels

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/filelock"
	"github.com/ashvinbhat/ox/internal/tracks"
)

// Ahead is how long a card on a "Goes ahead" track waits for his Stop.
const Ahead = 15 * time.Minute

// RemindAfter is how long a card waits before a reminder, inside his
// hours and only with news.
const RemindAfter = 3 * time.Hour

// Hours are his hours: pings, reminders and the day's cards happen only
// between Start and End, every day, in Zone. Both ends count.
type Hours struct {
	Start string `json:"start"` // 08:30
	End   string `json:"end"`   // 22:30
	Zone  string `json:"zone"`  // Asia/Kolkata
}

// DefaultHours are 8:30 to 22:30 IST, every day.
var DefaultHours = Hours{Start: "08:30", End: "22:30", Zone: "Asia/Kolkata"}

var clockRe = regexp.MustCompile(`^([01]?[0-9]|2[0-3]):([0-5][0-9])$`)

func minutes(s string) (int, bool) {
	m := clockRe.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, false
	}
	h, _ := strconv.Atoi(m[1])
	mi, _ := strconv.Atoi(m[2])
	return h*60 + mi, true
}

// Check tidies hours he set and says what's wrong with them.
func (h *Hours) Check() error {
	s, ok1 := minutes(h.Start)
	e, ok2 := minutes(h.End)
	if !ok1 || !ok2 {
		return errors.New("give each time as HH:MM, like 08:30")
	}
	if e-s < 60 {
		return errors.New("your hours end at least an hour after they start, the same day")
	}
	if h.Zone == "" {
		h.Zone = DefaultHours.Zone
	}
	if _, err := time.LoadLocation(h.Zone); err != nil {
		return fmt.Errorf("%q isn't a time zone ox knows", h.Zone)
	}
	h.Start, h.End = fmt.Sprintf("%02d:%02d", s/60, s%60), fmt.Sprintf("%02d:%02d", e/60, e%60)
	return nil
}

func (h Hours) loc() *time.Location {
	if l, err := time.LoadLocation(h.Zone); err == nil {
		return l
	}
	l, err := time.LoadLocation(DefaultHours.Zone)
	if err != nil {
		return time.UTC
	}
	return l
}

func (h Hours) span() (int, int) {
	s, ok1 := minutes(h.Start)
	e, ok2 := minutes(h.End)
	if !ok1 || !ok2 || e <= s {
		s, _ = minutes(DefaultHours.Start)
		e, _ = minutes(DefaultHours.End)
	}
	return s, e
}

// In says whether t is inside his hours, both ends counted to the minute.
func (h Hours) In(t time.Time) bool {
	t = t.In(h.loc())
	m := t.Hour()*60 + t.Minute()
	s, e := h.span()
	return m >= s && m <= e
}

// StartOn and EndOn are his hours' ends on t's day, in his zone.
func (h Hours) StartOn(t time.Time) time.Time { s, _ := h.span(); return h.at(t, s) }
func (h Hours) EndOn(t time.Time) time.Time   { _, e := h.span(); return h.at(t, e) }

// At is a clock time on t's day in his zone; outside his hours it's
// pulled in to their nearer end.
func (h Hours) At(t time.Time, clock string) time.Time {
	m, ok := minutes(clock)
	s, e := h.span()
	if !ok || m < s {
		m = s
	}
	if m > e {
		m = e
	}
	return h.at(t, m)
}

func (h Hours) at(t time.Time, m int) time.Time {
	t = t.In(h.loc())
	return time.Date(t.Year(), t.Month(), t.Day(), m/60, m%60, 0, 0, t.Location())
}

// Day is t's date in his zone: 2026-12-07.
func (h Hours) Day(t time.Time) string { return t.In(h.loc()).Format("2006-01-02") }

// Week is t's week in his zone: 2026-w49.
func (h Hours) Week(t time.Time) string {
	y, w := t.In(h.loc()).ISOWeek()
	return fmt.Sprintf("%d-w%02d", y, w)
}

// Local is t in his zone.
func (h Hours) Local(t time.Time) time.Time { return t.In(h.loc()) }

// Words are his hours as the Levels page says them: 8:30 to 22:30 IST,
// every day.
func (h Hours) Words() string {
	s, e := h.span()
	return fmt.Sprintf("%d:%02d to %d:%02d %s, every day", s/60, s%60, e/60, e%60, h.ZoneWords())
}

// ZoneWords is his hours' zone as people say it: IST, else its name.
func (h Hours) ZoneWords() string {
	s, _ := h.span()
	zone := h.at(time.Now(), s).Format("MST")
	if strings.HasPrefix(zone, "+") || strings.HasPrefix(zone, "-") {
		return h.Zone
	}
	return zone
}

// Rule is his "Didn't need to ask me": that kind of card stops on that
// track. ox goes with Drover's pick instead and lists it in the evening
// note.
type Rule struct {
	ID       string     `json:"id"` // r3
	Track    string     `json:"track"`
	Topic    string     `json:"topic"`
	Kind     cards.Kind `json:"kind"`
	Question string     `json:"question"` // the card he said it on
	Card     string     `json:"card"`
	Now      string     `json:"now"` // what ox does now, in words
	Made     time.Time  `json:"made"`
	// Skipped counts the cards it answered since: the engine's count of
	// the cards he didn't need.
	Skipped int       `json:"skipped"`
	Last    time.Time `json:"last,omitzero"`
}

// Suggestion is earned trust asking to lower a track's level.
type Suggestion struct {
	Card   string       `json:"card"`
	Level  tracks.Level `json:"level"`
	At     time.Time    `json:"at"`
	Answer string       `json:"answer,omitempty"`
	// Since is when the count starts over: his Not yet.
	Since time.Time `json:"since,omitzero"`
}

// DayCards are one day's cards and what he made of them.
type DayCards struct {
	Morning string    `json:"morning,omitempty"` // its card
	Top     []string  `json:"top,omitempty"`     // the goals he made his top 3 (goal:g3)
	Evening time.Time `json:"evening,omitzero"`  // when the evening note was made
	Pinged  bool      `json:"pinged,omitempty"`  // and pinged
	Seen    time.Time `json:"seen,omitzero"`     // his Got it
}

// State is the file.
type State struct {
	Hours    *Hours                `json:"hours,omitempty"`
	NextRule int                   `json:"nextRule"`
	Rules    []Rule                `json:"rules,omitempty"`
	Trust    map[string]Suggestion `json:"trust,omitempty"`
	Days     map[string]DayCards   `json:"days,omitempty"`
	Fridays  map[string]string     `json:"fridays,omitempty"` // week → its card
}

// HoursOr is his hours: what he set, else the default.
func (s State) HoursOr() Hours {
	if s.Hours != nil {
		return *s.Hours
	}
	return DefaultHours
}

// Dir is where the file lives under OX_HOME.
func Dir(oxHome string) string      { return filepath.Join(oxHome, "levels") }
func path(oxHome string) string     { return filepath.Join(Dir(oxHome), "levels.json") }
func lockPath(oxHome string) string { return filepath.Join(Dir(oxHome), "lock") }

// Load reads the file; a missing one is the defaults.
func Load(oxHome string) (State, error) {
	var s State
	b, err := os.ReadFile(path(oxHome))
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return s, fmt.Errorf("read %s: %w", path(oxHome), err)
	}
	return s, nil
}

// ErrUnchanged, from a Change's fn, writes nothing.
var ErrUnchanged = errors.New("nothing changed")

// daysKept is how many days of day cards the file keeps.
const daysKept = 21

// Change reads the file, applies fn and writes it back under the lock.
func Change(oxHome string, now time.Time, fn func(s *State) error) error {
	if err := os.MkdirAll(Dir(oxHome), 0o755); err != nil {
		return err
	}
	return filelock.With(lockPath(oxHome), func() error {
		s, err := Load(oxHome)
		if err != nil {
			return err
		}
		if err := fn(&s); errors.Is(err, ErrUnchanged) {
			return nil
		} else if err != nil {
			return err
		}
		cut := s.HoursOr().Day(now.Add(-daysKept * 24 * time.Hour))
		for d := range s.Days {
			if d < cut {
				delete(s.Days, d)
			}
		}
		b, err := json.MarshalIndent(s, "", "  ")
		if err != nil {
			return err
		}
		tmp := path(oxHome) + ".tmp"
		if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
			return err
		}
		return os.Rename(tmp, path(oxHome))
	})
}

// SetHours sets his hours.
func SetHours(oxHome string, h Hours, now time.Time) (Hours, error) {
	if err := h.Check(); err != nil {
		return Hours{}, err
	}
	return h, Change(oxHome, now, func(s *State) error {
		s.Hours = &h
		return nil
	})
}

// Day is one day's cards.
func (s State) Day(day string) DayCards { return s.Days[day] }

// SetDay changes one day's cards.
func (s *State) SetDay(day string, fn func(d *DayCards)) {
	if s.Days == nil {
		s.Days = map[string]DayCards{}
	}
	d := s.Days[day]
	fn(&d)
	s.Days[day] = d
}

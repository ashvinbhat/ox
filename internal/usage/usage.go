// Package usage keeps what the agent CLIs print about his plans: how much
// of each capacity window is used (Claude's rate_limit_event lines) and
// what each turn cost (the total_cost_usd on Claude's result lines). It
// reads only what the CLIs print: no API, no key, no stored login.
//
// One file, ~/.ox/usage/usage.json, changed under filelock.With: the
// latest reading of each window, what each run and chat cost each day
// (kept for keepDays), and where each Claude session's running cost stood.
// It never raises a card or sends a ping: Today shows it as one quiet line.
package usage

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/ashvinbhat/ox/internal/filelock"
)

// Plans as Today names them.
const (
	Claude = "claude"
	Codex  = "codex"
)

// What a cost belongs to: a crew run or a Drover chat.
const (
	KindRun  = "run"
	KindChat = "chat"
)

// keepDays is how long a day's costs and a session's running total stay.
const keepDays = 30

// Window is the latest reading of one capacity window of a plan.
type Window struct {
	Plan   string    `json:"plan"`
	Name   string    `json:"name"` // as the CLI names it: five_hour, seven_day, overage
	Used   float64   `json:"used"` // 0 to 1
	Resets time.Time `json:"resets,omitzero"`
	Seen   time.Time `json:"seen"`
}

// Spend is what one run or chat cost on one day.
type Spend struct {
	Day  string  `json:"day"` // 2006-01-02 in local time
	Kind string  `json:"kind"`
	ID   string  `json:"id"`
	USD  float64 `json:"usd"`
}

// Session is where a Claude session's running cost stood at its last
// result line: the total and the output tokens Claude counted in it.
type Session struct {
	Total float64   `json:"total"`
	Out   int       `json:"out"`
	Seen  time.Time `json:"seen"`
}

// File is usage.json.
type File struct {
	Windows  []Window           `json:"windows,omitempty"`
	Spends   []Spend            `json:"spends,omitempty"`
	Sessions map[string]Session `json:"sessions,omitempty"`
}

// Store is the usage folder, ~/.ox/usage.
type Store struct{ Dir string }

// New is the store under ox's home.
func New(oxHome string) Store { return Store{Dir: filepath.Join(oxHome, "usage")} }

func (s Store) path() string { return filepath.Join(s.Dir, "usage.json") }

// Load reads the store; a store not there yet is empty.
func (s Store) Load() (File, error) {
	var f File
	b, err := os.ReadFile(s.path())
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	return f, json.Unmarshal(b, &f)
}

// change reads, changes and writes the store under its lock, dropping
// what's older than keepDays.
func (s Store) change(now time.Time, fn func(f *File)) error {
	if s.Dir == "" {
		return nil
	}
	return filelock.With(filepath.Join(s.Dir, ".lock"), func() error {
		f, err := s.Load()
		if err != nil {
			f = File{} // a torn file is rebuilt from the next readings
		}
		fn(&f)
		f.prune(now)
		b, err := json.MarshalIndent(f, "", "  ")
		if err != nil {
			return err
		}
		tmp := s.path() + ".tmp"
		if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
			return err
		}
		return os.Rename(tmp, s.path())
	})
}

func (f *File) prune(now time.Time) {
	cut := now.AddDate(0, 0, -keepDays)
	day := Day(cut)
	spends := f.Spends[:0]
	for _, sp := range f.Spends {
		if sp.Day >= day {
			spends = append(spends, sp)
		}
	}
	f.Spends = spends
	for id, s := range f.Sessions {
		if s.Seen.Before(cut) {
			delete(f.Sessions, id)
		}
	}
}

// Day is the day a time falls on, in local time.
func Day(t time.Time) string { return t.Local().Format("2006-01-02") }

// Seen keeps each window's reading unless the store has a later one.
func (s Store) Seen(ws []Window, now time.Time) error {
	if len(ws) == 0 {
		return nil
	}
	return s.change(now, func(f *File) {
		for _, w := range ws {
			i := f.window(w.Plan, w.Name)
			switch {
			case i < 0:
				f.Windows = append(f.Windows, w)
			case !w.Seen.Before(f.Windows[i].Seen):
				f.Windows[i] = w
			}
		}
		sort.Slice(f.Windows, func(i, j int) bool {
			if f.Windows[i].Plan != f.Windows[j].Plan {
				return f.Windows[i].Plan < f.Windows[j].Plan
			}
			return f.Windows[i].Name < f.Windows[j].Name
		})
	})
}

func (f *File) window(plan, name string) int {
	for i, w := range f.Windows {
		if w.Plan == plan && w.Name == name {
			return i
		}
	}
	return -1
}

// Window finds a plan's window by name.
func (f File) Window(plan, name string) (Window, bool) {
	if i := f.window(plan, name); i >= 0 {
		return f.Windows[i], true
	}
	return Window{}, false
}

// On is what each run and chat cost on day, most first.
func (f File) On(day string) []Spend {
	var out []Spend
	for _, sp := range f.Spends {
		if sp.Day == day && sp.USD > 0 {
			out = append(out, sp)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].USD > out[j].USD })
	return out
}

// ClaudeWindows reads a rate_limit_event's rate_limit_info: each window it
// gives a utilization for, by Claude's own name. unifiedWindows holds the
// five_hour and seven_day windows; the event's own rateLimitType names the
// window it's about, which carries its own utilization when it isn't one
// of those (overage).
func ClaudeWindows(info json.RawMessage, now time.Time) []Window {
	var in struct {
		ResetsAt    int64    `json:"resetsAt"`
		Type        string   `json:"rateLimitType"`
		Utilization *float64 `json:"utilization"`
		Unified     map[string]struct {
			Utilization *float64 `json:"utilization"`
			ResetsAt    int64    `json:"resetsAt"`
		} `json:"unifiedWindows"`
	}
	if json.Unmarshal(info, &in) != nil {
		return nil
	}
	var out []Window
	for name, w := range in.Unified {
		if w.Utilization != nil && name != "" {
			out = append(out, Window{Plan: Claude, Name: name, Used: *w.Utilization, Resets: unix(w.ResetsAt), Seen: now})
		}
	}
	if _, inUnified := in.Unified[in.Type]; in.Type != "" && !inUnified && in.Utilization != nil {
		out = append(out, Window{Plan: Claude, Name: in.Type, Used: *in.Utilization, Resets: unix(in.ResetsAt), Seen: now})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func unix(s int64) time.Time {
	if s <= 0 {
		return time.Time{}
	}
	return time.Unix(s, 0)
}

package crew

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

// Store is the runs folder, ~/.ox/runs.
type Store struct{ Dir string }

// NewStore is the store under ox's home.
func NewStore(oxHome string) Store { return Store{Dir: filepath.Join(oxHome, "runs")} }

// Info is run.json: where a run works and who runs it.
type Info struct {
	ID       string    `json:"id"`
	Agent    string    `json:"agent"`
	Repo     string    `json:"repo"`
	Base     string    `json:"base"`
	BaseSHA  string    `json:"base_sha"`
	Branch   string    `json:"branch"`
	Worktree string    `json:"worktree"`
	PID      int       `json:"pid"`
	Started  time.Time `json:"started"`
}

// Entry is one run as the store holds it. Report is nil until it ends.
type Entry struct {
	Info
	Dir    string  `json:"dir"`
	Brief  Brief   `json:"brief"`
	Report *Report `json:"report,omitempty"`
}

// State is the run's status, "running" while its ox process lives, or
// "lost" when that process died without a report.
func (e Entry) State() string {
	switch {
	case e.Report != nil:
		return string(e.Report.Status)
	case e.PID > 0 && syscall.Kill(e.PID, 0) == nil:
		return "running"
	}
	return "lost"
}

// List returns every run, newest first.
func (s Store) List() ([]Entry, error) {
	dirs, err := os.ReadDir(s.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var list []Entry
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		if e, err := s.load(d.Name()); err == nil {
			list = append(list, e)
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Started.After(list[j].Started) })
	return list, nil
}

// Get returns the run with this id, or the one run whose id starts with it.
func (s Store) Get(id string) (Entry, error) {
	if e, err := s.load(id); err == nil {
		return e, nil
	}
	list, err := s.List()
	if err != nil {
		return Entry{}, err
	}
	var found []Entry
	for _, e := range list {
		if strings.HasPrefix(e.ID, id) {
			found = append(found, e)
		}
	}
	switch len(found) {
	case 0:
		return Entry{}, fmt.Errorf("no run %q in %s", id, s.Dir)
	case 1:
		return found[0], nil
	}
	return Entry{}, fmt.Errorf("%d runs start with %q", len(found), id)
}

func (s Store) load(id string) (Entry, error) {
	if id == "" || strings.ContainsAny(id, `/\`) || id == "." || id == ".." {
		return Entry{}, fmt.Errorf("bad run id %q", id)
	}
	e := Entry{Dir: filepath.Join(s.Dir, id)}
	if err := readJSON(filepath.Join(e.Dir, "run.json"), &e.Info); err != nil {
		return Entry{}, err
	}
	_ = readJSON(filepath.Join(e.Dir, "brief.json"), &e.Brief)
	var r Report
	if readJSON(filepath.Join(e.Dir, "report.json"), &r) == nil {
		e.Report = &r
	}
	return e, nil
}

// Events reads a run's events.jsonl.
func (e Entry) Events() ([]Event, error) {
	data, err := os.ReadFile(filepath.Join(e.Dir, "events.jsonl"))
	if err != nil {
		return nil, err
	}
	var evs []Event
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var ev Event
		if json.Unmarshal([]byte(line), &ev) == nil {
			evs = append(evs, ev)
		}
	}
	return evs, nil
}

// newID is sortable by start time and unique enough for one person's runs.
func newID(now time.Time) string {
	b := make([]byte, 2)
	_, _ = rand.Read(b)
	return now.Format("20060102-150405") + "-" + hex.EncodeToString(b)
}

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

// writeJSON writes v whole or not at all.
func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

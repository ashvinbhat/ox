// Package tracks maps work onto the user's workstreams, kept in
// ~/.ox/tracks.yaml. Order in the file is priority: the first track whose
// match terms fit a thread wins.
package tracks

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Track is one workstream.
type Track struct {
	Name  string   `yaml:"name"`
	Short string   `yaml:"short,omitempty"`
	Goal  string   `yaml:"goal,omitempty"`
	Match []string `yaml:"match"`
	// Own marks a workstream Ashvin wants to understand deeply: threads on it
	// offer own-it rounds.
	Own bool `yaml:"own,omitempty"`
	// Level is how much the track asks him: asks (the default), ahead or
	// after.
	Level Level `yaml:"level,omitempty"`
}

// Level is how much a track asks him before ox acts.
type Level string

const (
	// Asks: every call and every start is a card.
	Asks Level = "asks"
	// Ahead: the card shows with a 15-minute countdown, then goes with
	// Drover's pick unless he stops it.
	Ahead Level = "ahead"
	// After: ox goes with Drover's pick and lists it in the evening note,
	// with Undo.
	After Level = "after"
)

// Levels is every level, most asking first.
var Levels = []Level{Asks, Ahead, After}

// Words is a level as the Levels page says it.
func (l Level) Words() string {
	switch l {
	case Ahead:
		return "Goes ahead unless you stop it"
	case After:
		return "Tells you after"
	}
	return "Asks you"
}

// ParseLevel reads a level; anything else is false.
func ParseLevel(s string) (Level, bool) {
	for _, l := range Levels {
		if string(l) == strings.TrimSpace(s) {
			return l, true
		}
	}
	return "", false
}

// LevelOf is the track's level: Asks unless the file says another.
func (t Track) LevelOf() Level {
	if l, ok := ParseLevel(string(t.Level)); ok {
		return l
	}
	return Asks
}

type file struct {
	Tracks []Track `yaml:"tracks"`
}

// Path is where tracks.yaml lives under OX_HOME.
func Path(oxHome string) string {
	return filepath.Join(oxHome, "tracks.yaml")
}

// Load reads tracks.yaml. A missing file means no tracks yet.
func Load(oxHome string) ([]Track, error) {
	b, err := os.ReadFile(Path(oxHome))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var f file
	if err := yaml.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("parse %s: %w", Path(oxHome), err)
	}
	return f.Tracks, nil
}

// Label is the short column name ox shows for the track.
func (t Track) Label() string {
	if t.Short != "" {
		return t.Short
	}
	if fields := strings.Fields(t.Name); len(fields) > 0 {
		return strings.ToLower(fields[0])
	}
	return ""
}

// ByLabel is the track whose Label is label, or nil.
func ByLabel(tracks []Track, label string) *Track {
	if label == "" {
		return nil
	}
	for i := range tracks {
		if tracks[i].Label() == label {
			return &tracks[i]
		}
	}
	return nil
}

// Pick is the track one thing belongs to: the one he filed it under, else
// the track named like its sidebar group in the desktop app, else the first
// whose match term starts a word in texts. filed is a track's label and
// group a group's name; either may be empty.
func Pick(tracks []Track, filed, group string, texts ...string) *Track {
	if t := ByLabel(tracks, filed); t != nil {
		return t
	}
	if group = strings.TrimSpace(group); group != "" {
		for i := range tracks {
			if strings.EqualFold(tracks[i].Name, group) {
				return &tracks[i]
			}
		}
		if t := Of(tracks, group); t != nil {
			return t
		}
	}
	return Of(tracks, texts...)
}

// All returns every track with a match term starting a word in texts, in
// the file's order.
func All(tracks []Track, texts ...string) []*Track {
	hay := strings.ToLower(strings.Join(texts, "\n"))
	var out []*Track
	for i := range tracks {
		for _, term := range tracks[i].Match {
			if term != "" && startsWord(hay, strings.ToLower(term)) {
				out = append(out, &tracks[i])
				break
			}
		}
	}
	return out
}

// Of returns the first track with a match term starting a word,
// case-insensitively, in any of texts, or nil when none fits. Anchoring at a
// word start keeps a short term like "ox" from matching "inbox".
func Of(tracks []Track, texts ...string) *Track {
	hay := strings.ToLower(strings.Join(texts, "\n"))
	for i := range tracks {
		for _, term := range tracks[i].Match {
			if term != "" && startsWord(hay, strings.ToLower(term)) {
				return &tracks[i]
			}
		}
	}
	return nil
}

func startsWord(hay, term string) bool {
	for from := 0; from < len(hay); {
		i := strings.Index(hay[from:], term)
		if i < 0 {
			return false
		}
		at := from + i
		if at == 0 || !isWordByte(hay[at-1]) {
			return true
		}
		from = at + 1
	}
	return false
}

func isWordByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c >= 0x80
}

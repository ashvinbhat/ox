package asks

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// What Ashvin can do to an ask from ox asks or home.
const (
	DoSnooze   = "snooze"   // hide for a day
	DoDrop     = "drop"     // hide until it changes
	DoUnsnooze = "unsnooze" // undo a snooze
	DoUndrop   = "undrop"   // undo a drop
)

// idPattern is every ask id Build makes.
var idPattern = regexp.MustCompile(`^(question:local_[A-Za-z0-9-]{1,64}|(review|merge|fix):[A-Za-z0-9_.-]{1,100}#[0-9]{1,9}|stuck:local_[A-Za-z0-9-]{1,64}|memory|recap)$`)

// ValidID says whether id has the shape of an ask id.
func ValidID(id string) bool { return idPattern.MatchString(id) }

// reasonMax keeps a drop's reason to a line.
const reasonMax = 300

// Act applies one action to asks by id and logs it with the reason, if any.
// Undo removes the entry its action added: the ask was showing before, so
// whatever entry was there didn't hide it.
func Act(oxHome, do string, ids []string, reason string, now time.Time) error {
	var (
		load func(string) (map[string]time.Time, error)
		save func(string, map[string]time.Time) error
	)
	switch do {
	case DoSnooze, DoUnsnooze:
		load, save = LoadSnoozed, SaveSnoozed
	case DoDrop, DoUndrop:
		load, save = LoadDropped, SaveDropped
	default:
		return fmt.Errorf("unknown action %q", do)
	}
	m, err := load(oxHome)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if do == DoUnsnooze || do == DoUndrop {
			delete(m, id)
		} else {
			m[id] = now.UTC()
		}
	}
	if err := save(oxHome, m); err != nil {
		return err
	}
	for _, id := range ids {
		logAction(oxHome, Action{At: now.UTC(), ID: id, Do: do, Reason: cleanReason(reason)})
	}
	return nil
}

// Action is one line of ~/.ox/logs/asks.jsonl.
type Action struct {
	At     time.Time `json:"at"`
	ID     string    `json:"id"`
	Do     string    `json:"do"`
	Reason string    `json:"reason,omitempty"`
}

// logAction keeps a record of what was dropped or snoozed and why. A failed
// write loses the record, never the action.
func logAction(oxHome string, a Action) {
	path := filepath.Join(oxHome, "logs", "asks.jsonl")
	if os.MkdirAll(filepath.Dir(path), 0o755) != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	b, _ := json.Marshal(a)
	_, _ = f.Write(append(b, '\n'))
}

// cleanReason is the reason on one line, without control characters, cut
// to reasonMax.
func cleanReason(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > reasonMax {
		s = string(r[:reasonMax])
	}
	return s
}

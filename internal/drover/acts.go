package drover

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ashvinbhat/ox/internal/filelock"
)

// Acts are what Drover did through ox's tools, or will do on his OK: one
// record each in ~/.ox/drover/acts.json. A change on this machine keeps
// every file as it was before and as ox wrote it, so Undo puts back
// exactly what was there, and only if nobody changed the file since. A
// Send or Delete keeps the one call his Go lets through. Slice 3's evening
// note reads this log.

// ActKind is what an act does.
type ActKind string

const (
	ActChange    ActKind = "change"     // files on this machine, on his OK
	ActMemory    ActKind = "memory"     // a memory saved
	ActSnooze    ActKind = "snooze"     // an ask or card snoozed
	ActDrop      ActKind = "drop"       // an ask dropped, or a card withdrawn
	ActTask      ActKind = "task"       // a yoke task added
	ActDecision  ActKind = "decision"   // a decision logged in the journal
	ActSend      ActKind = "send"       // a Send card's exact call
	ActDelete    ActKind = "delete"     // a Delete card's exact call
	ActStatus    ActKind = "status"     // a yoke task's status changed (yoke done)
	ActNote      ActKind = "note"       // a note on a yoke task: no Undo, yoke keeps notes
	ActLedger    ActKind = "ledger"     // ox's review ledger written (ox review record or ask)
	ActAllow     ActKind = "allow"      // a part he always allows: Undo forgets it
	ActReview    ActKind = "review"     // ox review start: a checkout and diff, no Undo
	ActTrackNote ActKind = "track-note" // a track chat kept its track note
	ActMove      ActKind = "move"       // Drover moved a goal to another track
)

// ActState is where an act stands.
type ActState string

const (
	ActPending  ActState = "pending"  // its card waits on him
	ActDone     ActState = "done"     // done; Undo puts it back
	ActUndone   ActState = "undone"   // he undid it
	ActDeclined ActState = "declined" // he said no, or the card went away
	ActFailed   ActState = "failed"   // ox couldn't do it
	ActGo       ActState = "go"       // a stop's Go: its call may run once
	ActUsed     ActState = "used"     // the call ran
)

// FileOp is one file a change writes: what was there (nil: nothing) and
// what ox writes (nil: the file goes).
type FileOp struct {
	Path   string  `json:"path"`
	Before *string `json:"before,omitempty"`
	After  *string `json:"after,omitempty"`
}

// ExactCall is the one tool call a Send or Delete card's Go lets through.
type ExactCall struct {
	Tool  string          `json:"tool"`
	Input json.RawMessage `json:"input"`
	// TextKey is the input field that holds a Send's text, so an edit of
	// the text on the card carries into the call.
	TextKey string `json:"textKey,omitempty"`
}

// Act is one thing Drover did, or asked to do.
type Act struct {
	ID    string   `json:"id"`
	Chat  string   `json:"chat"`
	Kind  ActKind  `json:"kind"`
	Line  string   `json:"line"` // the ✓ line in the chat
	Card  string   `json:"card,omitempty"`
	State ActState `json:"state"`
	Area  Area     `json:"area,omitempty"`
	Files []FileOp `json:"files,omitempty"`
	// Snooze and drop: the ask's id, or the card's (c12).
	Ask    string `json:"ask,omitempty"`
	CardID string `json:"cardId,omitempty"`
	Why    string `json:"why,omitempty"` // the withdraw's reason, so Undo restores only that
	Task   int    `json:"task,omitempty"`
	Was    string `json:"was,omitempty"` // a status change: the status before, for Undo
	// Allowed is the part an Always allow remembered: gh run watch, or an
	// MCP tool's full name.
	Allowed string `json:"allowed,omitempty"`
	// A decision: the day file and the exact block ox appended.
	Journal string     `json:"journal,omitempty"`
	Block   string     `json:"block,omitempty"`
	Fresh   bool       `json:"fresh,omitempty"` // the day file was new
	Call    *ExactCall `json:"call,omitempty"`
	// A goal moved between tracks: from where, to where.
	Goal      string `json:"goal,omitempty"`
	FromTrack string `json:"fromTrack,omitempty"`
	ToTrack   string `json:"toTrack,omitempty"`
	Err       string `json:"err,omitempty"`
	// A send's check: how many looks found nothing, the last look, and
	// when it was found where it went.
	Checks    int       `json:"checks,omitempty"`
	CheckedAt time.Time `json:"checkedAt,omitzero"`
	Landed    time.Time `json:"landed,omitzero"`
	Created   time.Time `json:"created"`
	Done      time.Time `json:"done,omitzero"`
	Undone    time.Time `json:"undone,omitzero"`
}

// Undoable says whether Undo applies to the act now.
func (a Act) Undoable() bool {
	if a.State != ActDone {
		return false
	}
	switch a.Kind {
	case ActChange, ActMemory, ActSnooze, ActDrop, ActTask, ActDecision, ActLedger, ActTrackNote, ActMove:
		return true
	case ActAllow:
		return a.Allowed != ""
	case ActStatus:
		return a.Was != "" && a.Task > 0
	}
	return false
}

type actsFile struct {
	Next int   `json:"next"`
	Acts []Act `json:"acts"`
}

// actsKeep is how long a finished act stays in the log.
const actsKeep = 30 * 24 * time.Hour

func actsPath(oxHome string) string { return filepath.Join(oxHome, "drover", "acts.json") }

// ErrNoAct is an act that isn't in the log.
var ErrNoAct = errors.New("there's no such act")

// LoadActs reads the log.
func LoadActs(oxHome string) ([]Act, error) {
	f, err := readActs(oxHome)
	return f.Acts, err
}

// GetAct reads one act.
func GetAct(oxHome, id string) (Act, error) {
	acts, err := LoadActs(oxHome)
	if err != nil {
		return Act{}, err
	}
	for _, a := range acts {
		if a.ID == id {
			return a, nil
		}
	}
	return Act{}, ErrNoAct
}

// ActForCard is the act a card carries out, if any.
func ActForCard(oxHome, card string) (Act, bool) {
	if card == "" {
		return Act{}, false
	}
	acts, _ := LoadActs(oxHome)
	for _, a := range acts {
		if a.Card == card {
			return a, true
		}
	}
	return Act{}, false
}

func readActs(oxHome string) (actsFile, error) {
	var f actsFile
	b, err := os.ReadFile(actsPath(oxHome))
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return f, fmt.Errorf("read %s: %w", actsPath(oxHome), err)
	}
	return f, nil
}

// changeActs reads the log, applies fn and writes it back under the lock.
func changeActs(oxHome string, now time.Time, fn func(f *actsFile) error) error {
	if err := os.MkdirAll(filepath.Dir(actsPath(oxHome)), 0o700); err != nil {
		return err
	}
	return filelock.With(actsPath(oxHome)+".lock", func() error {
		f, err := readActs(oxHome)
		if err != nil {
			return err
		}
		if err := fn(&f); err != nil {
			return err
		}
		kept := f.Acts[:0]
		for _, a := range f.Acts {
			if a.State != ActPending && a.State != ActGo && now.Sub(a.Created) > actsKeep {
				continue
			}
			kept = append(kept, a)
		}
		f.Acts = kept
		b, err := json.MarshalIndent(f, "", "  ")
		if err != nil {
			return err
		}
		tmp := actsPath(oxHome) + ".tmp"
		if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
			return err
		}
		return os.Rename(tmp, actsPath(oxHome))
	})
}

// addAct records a new act and gives its id.
func addAct(oxHome string, a Act, now time.Time) (Act, error) {
	err := changeActs(oxHome, now, func(f *actsFile) error {
		f.Next++
		a.ID = "a" + strconv.Itoa(f.Next)
		a.Created = now.UTC()
		f.Acts = append(f.Acts, a)
		return nil
	})
	return a, err
}

// updateAct changes one act under the lock. fn sees the act as it stands.
func updateAct(oxHome, id string, now time.Time, fn func(a *Act) error) (Act, error) {
	var out Act
	err := changeActs(oxHome, now, func(f *actsFile) error {
		for i := range f.Acts {
			if f.Acts[i].ID == id {
				if err := fn(&f.Acts[i]); err != nil {
					return err
				}
				out = f.Acts[i]
				return nil
			}
		}
		return ErrNoAct
	})
	return out, err
}

// readOp is a file as it is now: its text, or nil when it isn't there.
func readOp(path string) (*string, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s := string(b)
	return &s, nil
}

func same(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// applyFiles moves every file from one state to the other: from must be
// what each file holds now, or nothing is written. A failed write puts
// back the files already written.
func applyFiles(r Roots, area Area, ops []FileOp, forward bool) error {
	from := func(o FileOp) *string {
		if forward {
			return o.Before
		}
		return o.After
	}
	to := func(o FileOp) *string {
		if forward {
			return o.After
		}
		return o.Before
	}
	for _, o := range ops {
		if _, err := r.resolve(area, o.Path); err != nil {
			return err
		}
		if t := to(o); t != nil {
			if err := checkContent(area, o.Path, *t); err != nil {
				return err
			}
		}
		now, err := readOp(o.Path)
		if err != nil {
			return err
		}
		if !same(now, from(o)) {
			what := "changed"
			switch {
			case now == nil:
				what = "is gone"
			case from(o) == nil:
				what = "is there now"
			}
			return fmt.Errorf("%s %s since: ox leaves it alone", tilde(o.Path), what)
		}
	}
	for i, o := range ops {
		if err := writeOp(o.Path, to(o)); err != nil {
			for j := i - 1; j >= 0; j-- {
				_ = writeOp(ops[j].Path, from(ops[j]))
			}
			return err
		}
	}
	return nil
}

// writeOp makes a file hold text, or removes it for nil.
func writeOp(path string, text *string) error {
	if text == nil {
		err := os.Remove(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	mode := fs.FileMode(0o644)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".ox-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.WriteString(*text)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp, mode)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// tilde writes a path under home with ~.
func tilde(p string) string {
	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		if rest, ok := strings.CutPrefix(p, home+string(filepath.Separator)); ok {
			return "~/" + rest
		}
	}
	return p
}

// removeBlock takes the exact block ox appended back out of a day file,
// and the file itself if ox made it and nothing else is in it now.
func removeBlock(path, block string, fresh bool) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	needle := []byte("\n" + block)
	i := bytes.LastIndex(b, needle)
	if i < 0 {
		return fmt.Errorf("the entry isn't in %s any more", tilde(path))
	}
	out := append(append([]byte{}, b[:i]...), b[i+len(needle):]...)
	if fresh && bytes.Count(out, []byte("\n### ")) == 0 && !bytes.Contains(out, []byte("\n- ")) {
		return os.Remove(path)
	}
	return os.WriteFile(path, out, 0o644)
}

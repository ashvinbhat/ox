package drover

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ashvinbhat/ox/internal/crew"
)

// look reads something long for Drover without filling its context: ox
// runs a fixed read with typed arguments, keeps the whole output in a file
// in the chat's folder, and gives Drover the last lines and the path. The
// file sits under ~/.ox/chats, which Drover may read and grep.

// lookTail is how many lines of a long output Drover gets back.
const (
	lookTail  = 40
	lookShort = 60 // up to this many lines come back whole
	lookMax   = 8 << 20
	lookTime  = 2 * time.Minute
)

type lookIn struct {
	What   string `json:"what" jsonschema:"now, asks, journal, cards, goal, tracks, note, pr, pr_checks, pr_diff or ci_log"`
	Track  string `json:"track,omitempty" jsonschema:"for note: the track's label or name"`
	Repo   string `json:"repo,omitempty" jsonschema:"for pr, pr_checks, pr_diff and ci_log: owner/name"`
	Number int    `json:"number,omitempty" jsonschema:"the PR's number"`
	RunID  int64  `json:"run_id,omitempty" jsonschema:"for ci_log: the Actions run's id"`
	Goal   string `json:"goal,omitempty" jsonschema:"for goal: the goal's id (g3); leave out for every goal"`
	Days   int    `json:"days,omitempty" jsonschema:"for journal: how many days back (1 to 30)"`
	Full   bool   `json:"full,omitempty" jsonschema:"for ci_log: the whole log, not only the failed steps"`
}

var ghRepo = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}/[A-Za-z0-9_.-]{1,100}$`)

// lookArgs is the exact command a look runs: a binary and its arguments,
// never a shell.
func (m *Manager) lookArgs(in lookIn) (string, []string, error) {
	needPR := func() error {
		if !ghRepo.MatchString(in.Repo) || strings.Contains(in.Repo, "..") {
			return errors.New("repo is owner/name")
		}
		if in.Number < 1 || in.Number > 999_999_999 {
			return errors.New("give the PR's number")
		}
		return nil
	}
	switch in.What {
	case "now":
		return m.cfg.Ox, []string{"now"}, nil
	case "asks":
		return m.cfg.Ox, []string{"asks", "--json", "--offline"}, nil
	case "cards":
		return m.cfg.Ox, []string{"card", "list", "--json"}, nil
	case "journal":
		d := in.Days
		if d == 0 {
			d = 1
		}
		if d < 1 || d > 30 {
			return "", nil, errors.New("days is 1 to 30")
		}
		return m.cfg.Ox, []string{"journal", "--days", strconv.Itoa(d)}, nil
	case "goal":
		if in.Goal == "" {
			return m.cfg.Ox, []string{"goal", "list"}, nil
		}
		if !validGoal(in.Goal) {
			return "", nil, fmt.Errorf("%q isn't a goal's id", in.Goal)
		}
		return m.cfg.Ox, []string{"goal", "show", in.Goal}, nil
	case "pr":
		if err := needPR(); err != nil {
			return "", nil, err
		}
		return "gh", []string{"pr", "view", strconv.Itoa(in.Number), "--repo", in.Repo, "--comments"}, nil
	case "pr_checks":
		if err := needPR(); err != nil {
			return "", nil, err
		}
		return "gh", []string{"pr", "checks", strconv.Itoa(in.Number), "--repo", in.Repo}, nil
	case "pr_diff":
		if err := needPR(); err != nil {
			return "", nil, err
		}
		return "gh", []string{"pr", "diff", strconv.Itoa(in.Number), "--repo", in.Repo}, nil
	case "ci_log":
		if !ghRepo.MatchString(in.Repo) || strings.Contains(in.Repo, "..") {
			return "", nil, errors.New("repo is owner/name")
		}
		if in.RunID < 1 {
			return "", nil, errors.New("give the Actions run's id")
		}
		flag := "--log-failed"
		if in.Full {
			flag = "--log"
		}
		return "gh", []string{"run", "view", strconv.FormatInt(in.RunID, 10), "--repo", in.Repo, flag}, nil
	}
	return "", nil, errors.New("what is now, asks, journal, cards, goal, pr, pr_checks, pr_diff or ci_log")
}

var goalShape = regexp.MustCompile(`^g[0-9]{1,9}$`)

func validGoal(id string) bool { return goalShape.MatchString(id) }

func (m *Manager) toolLook(ctx context.Context, chat Meta, in lookIn) (string, error) {
	switch in.What {
	case "tracks":
		return m.spill(chat.ID, in.What, m.trackLines())
	case "note":
		label := chat.OnTrack()
		if strings.TrimSpace(in.Track) != "" {
			tr, err := m.findTrack(in.Track)
			if err != nil {
				return "", err
			}
			label = tr.Label
		}
		if label == "" {
			return "", errors.New("name the track whose note to read")
		}
		if chat.OnTrack() != "" && label != chat.OnTrack() {
			return "", errors.New("a track's chat reads its own note; Drover reads every track's")
		}
		note, at := ReadNote(m.Home(), label)
		if strings.TrimSpace(note) == "" {
			return "The " + label + " track has no note yet.", nil
		}
		return m.spill(chat.ID, in.What, "The "+label+" track's note, kept "+at.Format("2 Jan 15:04")+":\n\n"+note)
	}
	bin, args, err := m.lookArgs(in)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, lookTime)
	defer cancel()
	out, err := m.cfg.Run(ctx, bin, args...)
	if len(out) > lookMax {
		out = out[len(out)-lookMax:]
	}
	text := strings.TrimRight(string(out), "\n")
	if err != nil && text == "" {
		return "", fmt.Errorf("%s %s failed: %v", filepath.Base(bin), strings.Join(args, " "), err)
	}
	return m.spill(chat.ID, in.What, text)
}

// spill gives back a short output whole, and a long one as its last lines
// and the file that holds all of it.
func (m *Manager) spill(chat, what, text string) (string, error) {
	lines := strings.Split(text, "\n")
	if len(lines) <= lookShort && len(text) <= 12000 {
		return text, nil
	}
	dir := m.cfg.Store.Path(chat, "out")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	name := fmt.Sprintf("%s-%s.txt", m.cfg.Now().UTC().Format("20060102-150405"), what)
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(text+"\n"), 0o600); err != nil {
		return "", err
	}
	tail := lines[max(0, len(lines)-lookTail):]
	return fmt.Sprintf("%d lines; the whole output is in %s (read or grep it). The last %d:\n\n%s", len(lines), path, len(tail), clipBytes(strings.Join(tail, "\n"), 12000)), nil
}

func lookWords(in lookIn) string {
	switch in.What {
	case "now":
		return "ox now"
	case "asks":
		return "your asks"
	case "cards":
		return "the cards"
	case "journal":
		return "the journal"
	case "goal":
		if in.Goal != "" {
			return "goal " + in.Goal
		}
		return "the goals"
	case "pr":
		return fmt.Sprintf("%s#%d", in.Repo, in.Number)
	case "pr_checks":
		return fmt.Sprintf("%s#%d's checks", in.Repo, in.Number)
	case "pr_diff":
		return fmt.Sprintf("%s#%d's diff", in.Repo, in.Number)
	case "ci_log":
		return fmt.Sprintf("CI run %d's log", in.RunID)
	}
	return in.What
}

// runOut runs a look's command with no shell and Drover's clean
// environment, and gives its output, errors included.
func runOut(ctx context.Context, bin string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = crew.CleanEnv(os.Environ(), nil)
	return cmd.CombinedOutput()
}

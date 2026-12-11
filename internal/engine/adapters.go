package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/ashvinbhat/ox/internal/readygate"
	"github.com/ashvinbhat/ox/internal/yokecli"
)

// Yoke is the engine's Tasks on the yoke CLI.
type Yoke struct{}

// Add makes a goal's task with its key, or takes the task the key finds.
func (Yoke) Add(key, title, track string) (int, error) {
	args := []string{"add", title, "-k", key, "-t", "work"}
	if track != "" {
		args = append(args, "-t", track)
	}
	if _, err := yokecli.Exec(args...); err != nil {
		return 0, err
	}
	t, err := yokecli.Get(key)
	if err != nil {
		return 0, err
	}
	return t.Seq, nil
}

// Status is a task's status and keys.
func (Yoke) Status(n int) (string, []string, error) {
	t, err := yokecli.Get(strconv.Itoa(n))
	if err != nil {
		return "", nil, err
	}
	return t.Status, t.Keys, nil
}

// Done marks a task done.
func (Yoke) Done(n int, outcome string) error { return yokecli.Done(strconv.Itoa(n), outcome) }

// GH puts a run's PR up with git and the gh CLI, on his own sign-in. It
// pushes the run's branch and opens the PR; it never merges.
type GH struct {
	// Bin is the gh binary; empty means gh on PATH.
	Bin string
}

// ErrNeverMerges is what GH says to any gh command that would merge.
var ErrNeverMerges = errors.New("ox never merges a PR: he merges on GitHub")

// Publish pushes the branch and opens its PR, or finds the one open. A PR
// api-automation can call opens as a draft: it goes ready only once its
// api-automation test is linked (readygate). A command that fails says so as
// a *CmdError.
func (g GH) Publish(ctx context.Context, p PR) (string, error) {
	if p.Branch == "" || p.Worktree == "" {
		return "", fmt.Errorf("the run has no branch to push")
	}
	if _, err := command(ctx, p.Worktree, "git", "git push", "push", "--set-upstream", "origin", p.Branch); err != nil {
		return "", err
	}
	if url, err := g.gh(ctx, p.Worktree, "pr", "view", p.Branch, "--json", "url", "--jq", ".url"); err == nil && strings.HasPrefix(url, "https://") {
		return url, nil
	}
	args := []string{"pr", "create", "--head", p.Branch, "--title", p.Title, "--body", p.Body}
	if p.Base != "" {
		args = append(args, "--base", p.Base)
	}
	if readygate.MayOpenReady(ctx, p.Worktree, readygate.RepoOf(ctx, p.Worktree), p.Base, p.Branch, p.Body) != nil {
		args = append(args, "--draft")
	}
	out, err := g.gh(ctx, p.Worktree, args...)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "https://") {
			return line, nil
		}
	}
	return "", &CmdError{What: "gh pr create", Line: cmdLine("gh", args), Out: "it said no URL:\n" + out}
}

// State is the PR's state: OPEN, MERGED or CLOSED.
func (g GH) State(ctx context.Context, url string) (string, error) {
	out, err := g.gh(ctx, "", "pr", "view", url, "--json", "state")
	if err != nil {
		return "", err
	}
	var v struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		return "", fmt.Errorf("gh pr view: %w", err)
	}
	return v.State, nil
}

// gh runs one gh command. Every one goes through neverMerges first.
func (g GH) gh(ctx context.Context, dir string, args ...string) (string, error) {
	if err := neverMerges(args); err != nil {
		return "", err
	}
	bin := g.Bin
	if bin == "" {
		bin = "gh"
	}
	return command(ctx, dir, bin, "gh "+strings.Join(args[:min(2, len(args))], " "), args...)
}

// CmdError is a command the engine ran that failed: what it was, the whole
// line with long values clipped, and all it said. A card shows a plain
// headline and folds the line and the output under Details.
type CmdError struct {
	What string // the command in short: gh pr create, git push
	Line string
	Out  string
}

func (e *CmdError) Error() string { return e.What + ": " + firstLine(e.Out) }

// command runs bin with args in dir and returns its output; what names it
// in short, its first word the name the line shows (gh, never a path). A
// failure is a *CmdError carrying what it said.
func command(ctx context.Context, dir, bin, what string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		said := strings.TrimSpace(errb.String() + "\n" + out.String())
		if said == "" {
			said = err.Error()
		}
		name, _, _ := strings.Cut(what, " ")
		return "", &CmdError{What: what, Line: cmdLine(name, args), Out: said}
	}
	return strings.TrimSpace(out.String()), nil
}

// cmdLine is a command as a shell would take it, each value clipped so a
// PR's body doesn't fill the card.
func cmdLine(name string, args []string) string {
	parts := []string{name}
	for _, a := range args {
		if r := []rune(a); len(r) > 80 {
			a = string(r[:79]) + "…"
		}
		if a == "" || strings.ContainsAny(a, " \t\n\"'$`\\|&;<>()*?#~{}[]!") {
			a = strconv.Quote(a)
		}
		parts = append(parts, a)
	}
	return strings.Join(parts, " ")
}

// neverMerges lets through only the two gh commands the engine needs, pr
// view and pr create, and never auto-merge: nothing else can merge.
func neverMerges(args []string) error {
	if len(args) < 2 || args[0] != "pr" || args[1] != "view" && args[1] != "create" || slices.Contains(args, "--auto") {
		return ErrNeverMerges
	}
	return nil
}

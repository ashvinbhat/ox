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

	"github.com/ashvinbhat/ox/internal/gitutil"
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

// Publish pushes the branch and opens its PR, or finds the one open.
func (g GH) Publish(ctx context.Context, p PR) (string, error) {
	if p.Branch == "" || p.Worktree == "" {
		return "", fmt.Errorf("the run has no branch to push")
	}
	if err := gitutil.Run(p.Worktree, "push", "--set-upstream", "origin", p.Branch); err != nil {
		return "", fmt.Errorf("push %s: %w", p.Branch, err)
	}
	if url, err := g.gh(ctx, p.Worktree, "pr", "view", p.Branch, "--json", "url", "--jq", ".url"); err == nil && strings.HasPrefix(url, "https://") {
		return url, nil
	}
	args := []string{"pr", "create", "--head", p.Branch, "--title", p.Title, "--body", p.Body}
	if p.Base != "" {
		args = append(args, "--base", p.Base)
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
	return "", fmt.Errorf("gh pr create said no URL: %s", firstLine(out))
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
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("gh %s: %s", strings.Join(args[:min(2, len(args))], " "), firstLine(msg))
	}
	return strings.TrimSpace(out.String()), nil
}

// neverMerges lets through only the two gh commands the engine needs, pr
// view and pr create, and never auto-merge: nothing else can merge.
func neverMerges(args []string) error {
	if len(args) < 2 || args[0] != "pr" || args[1] != "view" && args[1] != "create" || slices.Contains(args, "--auto") {
		return ErrNeverMerges
	}
	return nil
}

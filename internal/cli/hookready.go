package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/ashvinbhat/ox/internal/livepath"
	"github.com/ashvinbhat/ox/internal/readygate"
)

var hookReadyCmd = &cobra.Command{
	Use:   "ready",
	Short: "The PreToolUse hook: no PR goes ready for review without its tests",
	Long: `Claude Code runs this before every Bash call. A command that marks a PR ready
for review (gh pr ready, gh pr edit --add-label ready-for-review, or gh pr create
without --draft) passes only once the PR's tests are in:
- CBX1/backend: the body links its api-automation PR (a
  github.com/CBX1/api-automation/pull/<n> URL or CBX1/api-automation#<n>);
  no exception line.
- CBX1/python-backend and hermes: that link, or the line
  "API automation: not needed. Covered by …".
- CBX1/frontend: the PR's own diff adds or changes a Playwright spec under
  tests/; typescript-backend code (app/api/, agentic/, instrumentation.ts)
  also needs the link or the line.
A backend or frontend PR whose every file is docs, config, CI or tests skips
the test. A draft never carries the ready-for-review label on a CBX1 repo:
adding it to a draft, or opening a draft with it, is sent back. Anything else
is sent back saying what to add.

The repo comes from -R/--repo, GH_REPO, a PR URL, or the git remote where the
command runs. gh failing on an in-scope repo sends the command back; an
unknown repo passes. Every other command passes, read with no network.`,
	Args: cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		os.Exit(readyHook(os.Stdin, os.Stderr))
	},
}

// readyGH is the gh the hook asks about a PR; tests swap it.
var readyGH = readygate.GH("")

// readyBudget leaves room under the hook's timeout for two gh calls.
var readyBudget = 25 * time.Second

func readyHook(stdin io.Reader, stderr io.Writer) (code int) {
	defer func() {
		if recover() != nil {
			code = 0
		}
	}()
	var in struct {
		Tool  string `json:"tool_name"`
		Cwd   string `json:"cwd"`
		Input struct {
			Command string `json:"command"`
		} `json:"tool_input"`
	}
	if json.NewDecoder(io.LimitReader(stdin, 4<<20)).Decode(&in) != nil || in.Tool != "Bash" {
		return 0
	}
	home, _ := livepath.Home()
	moves, err := readygate.Moves(in.Input.Command, in.Cwd, home)
	if err != nil {
		fmt.Fprintf(stderr, "Sent back: %v.\n%s", err, readygate.HowTo)
		return 2
	}
	if len(moves) == 0 {
		return 0
	}
	_ = os.Setenv("PATH", toolPath(os.Getenv("PATH"), home))
	ctx, cancel := context.WithTimeout(context.Background(), readyBudget)
	defer cancel()
	seen := map[readygate.Move]bool{}
	for _, m := range moves {
		if m.Repo == "" {
			m.Repo = os.Getenv("GH_REPO")
		}
		key := m // gh pr ready N && gh pr edit N --add-label …: one check
		if key.Verb == "edit" && key.Readied {
			key.Verb, key.Readied = "ready", false
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		if err := readygate.Judge(ctx, readyGH, m); err != nil {
			fmt.Fprint(stderr, "Sent back: "+readygate.Explain(err))
			return 2
		}
	}
	return 0
}

func init() {
	hookCmd.AddCommand(hookReadyCmd)
}

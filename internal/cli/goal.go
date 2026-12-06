package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ashvinbhat/ox/internal/goals"
)

var (
	goalIn        goals.Goal
	goalBriefFile string
	goalRuns      []string
	goalJSON      bool
)

var goalCmd = &cobra.Command{
	Use:   "goal",
	Short: "Goals: one end state each, reached by runs ox serve's engine moves along",
	Long: `A goal is one end state: its title, what's true when it's done, how he'll
know, and the brief its runs work from. Each run works in its own worktree of
the goal's repo, on Claude or Codex, and ends at a fresh check and a PR.

A goal starts as a Start card holding its brief. He can change the brief on
the card; his Go approves it and starts the first run. ox serve's engine
moves the runs along: it restarts a quiet run twice, then asks; every wait
is a card; it never merges. A goal's page is /goals/<id>, a run's
/runs/<id>.

Stop everything (on Today, a goal's page or a run's, or "stop everything"
to Drover, or ` + "`ox goal stop-everything`" + `) pauses every run at its next step
and starts nothing new. Only his click on a page turns it back on. Goals
live in ~/.ox/goals.`,
}

var goalAddCmd = &cobra.Command{
	Use:   "add",
	Short: "Write a goal: its Start card asks him for Go",
	Long: `Write a goal. ox serve raises its Start card, which holds the brief; his Go
approves the brief and starts its first run. Each --run is a run's title,
in order; with none, the goal is one run.

  ox goal add --track ox --title "Crew runs on Codex" \
    --end-state "A crew run can work on Codex." \
    --done-when "A Codex run opens a PR whose tests pass." \
    --brief-file brief.md --repo ~/.ox/repos/ox --agent codex`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg := requireConfig()
		g := goalIn
		if goalBriefFile != "" {
			if g.Brief != "" {
				return errors.New("give --brief or --brief-file, not both")
			}
			b, err := os.ReadFile(goalBriefFile)
			if err != nil {
				return err
			}
			g.Brief = string(b)
		}
		if g.Repo != "" {
			abs, err := filepath.Abs(g.Repo)
			if err != nil {
				return err
			}
			g.Repo = abs
		}
		var runs []goals.RunSpec
		for _, r := range goalRuns {
			runs = append(runs, goals.RunSpec{Title: r})
		}
		out, err := goals.New(cfg.Home, g, runs, time.Now())
		if err != nil {
			return err
		}
		if goalJSON {
			return goalPrint(cmd, out)
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Goal %s: %s. Its Start card shows on Today once ox serve sees it; his Go starts it. Its page: /goals/%s\n", out.ID, out.Title, out.ID)
		return nil
	},
}

var goalListCmd = &cobra.Command{
	Use:   "list",
	Short: "Every goal, with its runs' states",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg := requireConfig()
		f, err := goals.Load(cfg.Home)
		if err != nil {
			return err
		}
		if goalJSON {
			return goalPrint(cmd, f)
		}
		out := cmd.OutOrStdout()
		if f.Off.On {
			fmt.Fprintf(out, "Everything is stopped (since %s, from %s). Only his click on a page turns it back on.\n", f.Off.Since.Local().Format("2 Jan 15:04"), f.Off.By)
		}
		if len(f.Goals) == 0 {
			fmt.Fprintln(out, "No goals yet.")
			return nil
		}
		for _, g := range f.Goals {
			var states []string
			for _, r := range g.Runs {
				states = append(states, fmt.Sprintf("%d %s", r.N, r.State))
			}
			fmt.Fprintf(out, "%-5s %-8s %s  [%s]\n", g.ID, g.State, g.Title, strings.Join(states, ", "))
		}
		return nil
	},
}

var goalShowCmd = &cobra.Command{
	Use:   "show <id>",
	Short: "A goal: its end state, brief and runs",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg := requireConfig()
		g, err := goals.Get(cfg.Home, args[0])
		if err != nil {
			return err
		}
		if goalJSON {
			return goalPrint(cmd, g)
		}
		out := cmd.OutOrStdout()
		fmt.Fprintf(out, "%s · %s · %s\nEnd state: %s\nDone when: %s\nRepo: %s\n", g.ID, g.State, g.Title, g.EndState, g.DoneWhen, g.Repo)
		if g.Approved.IsZero() {
			fmt.Fprintln(out, "Waiting on his Go on its Start card.")
		}
		fmt.Fprintf(out, "\n%s\n\n", g.Brief)
		for _, r := range g.Runs {
			fmt.Fprintf(out, "Run %s · %s · %s on %s", r.ID, r.State, r.Title, r.Agent)
			if r.PR != "" {
				fmt.Fprintf(out, " · %s", r.PR)
			}
			fmt.Fprintln(out)
		}
		return nil
	},
}

var goalStopCmd = &cobra.Command{
	Use:   "stop-everything",
	Short: "The off switch: every run pauses at its next step and nothing new starts",
	Long: `Turn the off switch on: every run pauses at its next step, nothing new
starts, and his cards stay. Only his click on a page in ox serve turns it
back on; there is no command for that.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg := requireConfig()
		already := false
		err := goals.Change(cfg.Home, func(f *goals.File) error {
			if already = f.Off.On; already {
				return goals.ErrUnchanged
			}
			f.Off = goals.Off{On: true, Since: time.Now().UTC(), By: "cli"}
			return nil
		})
		switch {
		case err != nil:
			return err
		case already:
			fmt.Fprintln(cmd.OutOrStdout(), "Everything was already stopped.")
		default:
			fmt.Fprintln(cmd.OutOrStdout(), "Everything is stopped: runs pause at their next step and nothing new starts. Only his click on a page turns it back on.")
		}
		return nil
	},
}

func goalPrint(cmd *cobra.Command, v any) error {
	enc := json.NewEncoder(cmd.OutOrStdout())
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func init() {
	f := goalAddCmd.Flags()
	f.StringVar(&goalIn.Title, "title", "", "the goal, in a line")
	f.StringVar(&goalIn.Track, "track", "", "its track's label in tracks.yaml")
	f.StringVar(&goalIn.EndState, "end-state", "", "what's true when it's done")
	f.StringVar(&goalIn.DoneWhen, "done-when", "", "how he'll know")
	f.StringVar(&goalIn.Brief, "brief", "", "the brief its runs work from")
	f.StringVar(&goalBriefFile, "brief-file", "", "read the brief from a file")
	f.StringVar(&goalIn.Repo, "repo", "", "the repo its runs work in")
	f.StringVar(&goalIn.Base, "base", "", "the branch runs start from (default: the repo's current one)")
	f.StringVar(&goalIn.Agent, "agent", "claude", "claude or codex")
	f.StringArrayVar(&goalRuns, "run", nil, "a run's title, in order (repeat)")
	for _, c := range []*cobra.Command{goalAddCmd, goalListCmd, goalShowCmd} {
		c.Flags().BoolVar(&goalJSON, "json", false, "print JSON")
	}
	goalCmd.AddCommand(goalAddCmd, goalListCmd, goalShowCmd, goalStopCmd)
	rootCmd.AddCommand(goalCmd)
}

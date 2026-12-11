package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/ashvinbhat/ox/internal/crew"
)

var (
	crewAgent  string
	crewRepo   string
	crewBrief  string
	crewJSON   bool
	crewEvents bool
)

var crewCmd = &cobra.Command{
	Use:   "crew",
	Short: "Run a crew member: a headless agent working from a brief in its own worktree",
	Long: `A crew member is one headless agent run (Claude Code, Gemini CLI or
opencode) that works from a typed brief in a git worktree of its own and ends
with a typed report. Each run lives in ~/.ox/runs/<id>/: brief.json,
run.json, events.jsonl, report.json and worktree/ (branch crew/<id>).

Policy: claude always runs; gemini only on repos whose every remote is on
GitHub under crew.gemini_orgs (default CBX1); opencode once crew.opencode.model
is set in ox.yaml.`,
}

var crewRunCmd = &cobra.Command{
	Use:   "run",
	Short: "Run one crew member in the foreground, a line per event",
	Long: `Runs the agent on the brief until it reports, printing each event.
The brief is JSON: {"goal": "…", "done_when": […], "stay_inside": […],
"report_back": […], "repo": "…", "base_branch": "…"}. --repo overrides its
repo. Ctrl-C stops the agent and writes a stopped report.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg := requireConfig()
		b, err := crew.LoadBrief(crewBrief)
		if err != nil {
			return err
		}
		if crewRepo != "" {
			b.Repo = crewRepo
		}
		if b.Profile == nil {
			if p, ok := crew.ProfileFor(cfg, b.Repo); ok {
				b.Profile = &p
			}
		}
		secrets, err := crew.ReadSecrets(filepath.Join(cfg.Home, "secrets.env"))
		if err != nil {
			return err
		}
		agent, err := crew.FromConfig(crewAgent, cfg.Crew, secrets)
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		out := cmd.OutOrStdout()
		e, err := crew.Execute(ctx, crew.Job{
			Store:   crew.NewStore(cfg.Home),
			Agent:   agent,
			Policy:  crew.PolicyFrom(cfg.Crew),
			Brief:   b,
			OnEvent: func(ev crew.Event) { printCrewEvent(out, ev) },
		})
		if err != nil {
			return err
		}
		fmt.Fprintln(out)
		printCrewReport(out, e)
		if e.Report.Status != crew.StatusDone {
			return fmt.Errorf("run %s %s", e.ID, e.Report.Status)
		}
		return nil
	},
}

var crewListCmd = &cobra.Command{
	Use:   "list",
	Short: "Every crew run, newest first",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg := requireConfig()
		list, err := crew.NewStore(cfg.Home).List()
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		if crewJSON {
			return writeCrewJSON(out, list)
		}
		if len(list) == 0 {
			fmt.Fprintln(out, "No crew runs yet.")
			return nil
		}
		w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tAGENT\tSTATE\tFILES\tGOAL")
		for _, e := range list {
			files := "-"
			if e.Report != nil {
				files = fmt.Sprint(len(e.Report.Changed))
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", e.ID, e.Agent, e.State(), files, clipLine(e.Brief.Goal, 70))
		}
		return w.Flush()
	},
}

var crewShowCmd = &cobra.Command{
	Use:   "show <id>",
	Short: "A crew run's brief, report and where its work is",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg := requireConfig()
		e, err := crew.NewStore(cfg.Home).Get(args[0])
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		if crewJSON {
			return writeCrewJSON(out, e)
		}
		printCrewReport(out, e)
		if crewEvents {
			evs, err := e.Events()
			if err != nil {
				return err
			}
			fmt.Fprintln(out, "\nEvents:")
			for _, ev := range evs {
				printCrewEvent(out, ev)
			}
		}
		return nil
	},
}

func printCrewEvent(w io.Writer, ev crew.Event) {
	fmt.Fprintf(w, "%s %-7s %s\n", ev.Time.Local().Format("15:04:05"), ev.Kind, clipLine(ev.Text, 110))
}

func printCrewReport(w io.Writer, e crew.Entry) {
	fmt.Fprintf(w, "%s · %s · %s\n", e.ID, e.Agent, e.State())
	fmt.Fprintf(w, "Goal: %s\n", e.Brief.Goal)
	fmt.Fprintf(w, "Repo: %s (%s from %s at %.7s)\n", e.Repo, e.Branch, e.Base, e.BaseSHA)
	fmt.Fprintf(w, "Worktree: %s\n", e.Worktree)
	r := e.Report
	if r == nil {
		return
	}
	if r.Commit != "" {
		fmt.Fprintf(w, "Commit: %.7s\n", r.Commit)
	}
	if r.Summary != "" {
		fmt.Fprintf(w, "Summary: %s\n", r.Summary)
	}
	if r.Error != "" {
		fmt.Fprintf(w, "Error: %s\n", r.Error)
	}
	printCrewList(w, "Changed", r.Changed)
	printCrewList(w, "Unsure", r.Unsure)
	if r.TestTail != "" {
		fmt.Fprintln(w, "Tests (last lines):")
		for _, l := range strings.Split(r.TestTail, "\n") {
			fmt.Fprintf(w, "  %s\n", l)
		}
	}
}

func printCrewList(w io.Writer, title string, items []string) {
	if len(items) == 0 {
		return
	}
	fmt.Fprintf(w, "%s:\n", title)
	for _, it := range items {
		fmt.Fprintf(w, "  - %s\n", it)
	}
}

func writeCrewJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// clipLine is the first line of s, cut to n runes.
func clipLine(s string, n int) string {
	line, rest, _ := strings.Cut(strings.TrimSpace(s), "\n")
	r := []rune(line)
	if len(r) > n {
		return string(r[:n-1]) + "…"
	}
	if rest != "" {
		return line + " …"
	}
	return line
}

func init() {
	crewRunCmd.Flags().StringVar(&crewAgent, "agent", "claude", "claude, gemini or opencode")
	crewRunCmd.Flags().StringVar(&crewRepo, "repo", "", "the repo to work in (overrides the brief's)")
	crewRunCmd.Flags().StringVar(&crewBrief, "brief", "", "the brief, a JSON file (required)")
	_ = crewRunCmd.MarkFlagRequired("brief")
	crewListCmd.Flags().BoolVar(&crewJSON, "json", false, "print JSON")
	crewShowCmd.Flags().BoolVar(&crewJSON, "json", false, "print JSON")
	crewShowCmd.Flags().BoolVar(&crewEvents, "events", false, "print every event too")
	for _, c := range []*cobra.Command{crewRunCmd, crewListCmd, crewShowCmd} {
		c.SilenceUsage = true
		crewCmd.AddCommand(c)
	}
	rootCmd.AddCommand(crewCmd)
}

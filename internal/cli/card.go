package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/desktop"
	"github.com/ashvinbhat/ox/internal/drover"
)

var (
	cardIn       cards.Card
	cardTextFile string
	cardJSON     bool
	cardAll      bool
	cardHash     string
	cardReason   string
)

var cardCmd = &cobra.Command{
	Use:   "card",
	Short: "Cards: the one record for each thing that needs Ashvin",
	Long: `A card is one thing that needs Ashvin: the question, Drover's pick, what Go
does, how to undo it, and for a Send the exact text that goes out. It shows
on Today in ox serve, in the Drover chat and in ` + "`ox asks`" + `; the first answer
wins wherever it's given.

Kinds: Start, Call, Send, Fact, Merge, Delete, Do. One card per goal is open at a
time: a second question on the same goal (a goal, a yoke task, a PR, a thread) waits
behind the first. Go on a Send covers the exact text: an edit after the
answer takes it back. A Merge card's Go opens the PR on GitHub; ox never
merges.

Everything ` + "`ox asks`" + ` lists is a card already. Threads and Drover raise their
own stops with ` + "`ox card add`" + `, so Ashvin sees the pick, Go and undo, not just a
question. Cards live in ~/.ox/cards.`,
}

var cardAddCmd = &cobra.Command{
	Use:   "add",
	Short: "Raise a card for Ashvin",
	Long: `Raise a card. In a desktop thread it's that thread's card, and his answer
comes back to the thread as a reply; in a Drover chat it's the chat's. Its
goal is the thread unless --goal names a goal, a task or a PR.

  ox card add --kind Send --question "Post this in #on-call?" \
    --text "The QA loop is on in prod from today." \
    --go "Posts exactly this text, once." --undo "Delete the post within 10 minutes."

  ox card add --kind Call --question "Each page's role, or only the highest?" \
    --pick "Each page: exact, and the screen already lists pages." \
    --option "Each page" --option "Highest only" \
    --go "Writes the fix for each page and opens the PR." --undo "Answer again before the PR is up."

  ox card add --kind Do --question "Log in to AWS SSO on the default profile?" \
    --app Terminal --go "The thread runs the migration once you're in."

The first --option is the main button: Drover's pick. A Call or Fact with no
--option takes an answer in words. Start, Send and Delete get one button
named for their kind. A Do card is a step only Ashvin can do with his own
hands: its button opens the place (--link, or --app for a Mac app), then
Done or Not needed. Ask the question in 20 words or fewer.`,
	Args:         cobra.NoArgs,
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		c := requireConfig()
		in := cardIn
		if cardTextFile != "" {
			text, err := cardText(cardTextFile)
			if err != nil {
				return err
			}
			in.Text = text
		}
		if err := tooLong(cards.Unkind(in.Kind, in.Question)); err != nil {
			return err
		}
		in.Source = ""
		switch chat := os.Getenv(drover.ChatEnv); {
		case in.Thread != "":
		case chat != "":
			in.Source = cards.SourceDrover + chat
		default:
			if id := os.Getenv(desktop.HostEnv); strings.HasPrefix(id, "local_") {
				in.Thread = id
			}
		}
		if in.Thread != "" && in.Where == "" {
			if s, err := desktop.Get(desktop.DefaultDir(), in.Thread); err == nil {
				in.Where = s.Title
			}
		}
		out, err := cards.Add(c.Home, in, time.Now())
		if err != nil {
			return err
		}
		if cardJSON {
			return writeCardJSON(cmd.OutOrStdout(), out)
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Card %s is up: %s\nIt waits on Ashvin on Today and in `ox asks`.", out.ID, out.Question)
		if all, err := cards.Load(c.Home); err == nil {
			if b := cards.Behind(all, out); b != "" {
				fmt.Fprintf(cmd.OutOrStdout(), " It waits behind %s, open on the same goal.", b)
			}
		}
		fmt.Fprintln(cmd.OutOrStdout())
		return nil
	},
}

var cardListCmd = &cobra.Command{
	Use:          "list",
	Short:        "The open cards, in the order they wait on Ashvin (--all for every card)",
	Args:         cobra.NoArgs,
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		c := requireConfig()
		all, err := cards.Load(c.Home)
		if err != nil {
			return err
		}
		now := time.Now()
		list := cards.Active(all, now)
		if cardAll {
			list = all
		}
		if cardJSON {
			if list == nil {
				list = []cards.Card{}
			}
			return writeCardJSON(cmd.OutOrStdout(), list)
		}
		renderCards(cmd.OutOrStdout(), list, all, now)
		return nil
	},
}

var cardShowCmd = &cobra.Command{
	Use:          "show <id>",
	Short:        "One card in full: its answer, where it was given, or why it was withdrawn",
	Args:         cobra.ExactArgs(1),
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		c := requireConfig()
		card, err := cards.Get(c.Home, args[0])
		if err != nil {
			return err
		}
		if cardJSON {
			return writeCardJSON(cmd.OutOrStdout(), card)
		}
		all, _ := cards.Load(c.Home)
		showCard(cmd.OutOrStdout(), card, all)
		return nil
	},
}

// cardText reads --text-file. A Drover chat may raise cards without a
// permission card, so there it's refused: ox would read a file Drover's
// rules keep from it, and the card would show it back.
func cardText(path string) (string, error) {
	if os.Getenv(drover.ChatEnv) != "" {
		return "", errors.New("in a Drover chat, give the text with --text: --text-file could read a file Drover may not")
	}
	b, err := os.ReadFile(path)
	return string(b), err
}

// heardBy says whether the asker already has an answer given where this
// command runs: in the Drover chat that raised the card or isn't waiting
// on another asker, or in the desktop thread it goes back to. Any other
// answer ox serve passes on to its asker.
func heardBy(c cards.Card, chat, thread string) bool {
	switch {
	case c.Thread != "":
		return c.Thread == thread && chat == ""
	case chat != "":
		other, ok := strings.CutPrefix(c.Source, cards.SourceDrover)
		return !ok || other == chat
	}
	return !strings.HasPrefix(c.Source, cards.SourceDrover)
}

var cardAnswerCmd = &cobra.Command{
	Use:   "answer <id> <answer>",
	Short: "Record Ashvin's answer to a card (first answer wins)",
	Long: `Records his answer: one of the card's buttons, or his words on a Call or Fact
with none. A Send needs --hash, the hash of the text he saw (ox card show
prints it): Go covers only that text. A card already answered elsewhere, or
withdrawn, says so and changes nothing. Only his answer goes here: never
answer a card for him.

It's recorded as answered from the command line: it never carries out a
change, send or plan Drover raised the card for; only his click does. ox
serve passes it on to whoever asked: the thread that raised the card, or
another Drover chat. One this chat or this thread raised is already heard.`,
	Args:         cobra.ExactArgs(2),
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		c := requireConfig()
		now := time.Now()
		chat, thread := os.Getenv(drover.ChatEnv), os.Getenv(desktop.HostEnv)
		// Always from the command line, wherever it runs: only his click
		// on a page counts as his, and carries out what a card asked for.
		out, err := cards.Answer(c.Home, args[0], args[1], cardHash, cards.InCLI, now)
		var taken *cards.Taken
		if errors.As(err, &taken) {
			return fmt.Errorf("%s: %w", args[0], err)
		}
		if err != nil {
			return err
		}
		if heardBy(out, chat, thread) {
			if err := cards.Delivered(c.Home, out.ID, now); err != nil {
				return err
			}
		}
		fmt.Fprintf(cmd.OutOrStdout(), "%s answered: %s\n", out.ID, out.Answer)
		return nil
	},
}

var cardEditCmd = &cobra.Command{
	Use:          "edit <id>",
	Short:        "Change a Send card's text; an answer already given is taken back",
	Args:         cobra.ExactArgs(1),
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		c := requireConfig()
		text := cardIn.Text
		if cardTextFile != "" {
			var err error
			if text, err = cardText(cardTextFile); err != nil {
				return err
			}
		}
		out, err := cards.Edit(c.Home, args[0], text, time.Now())
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "%s now sends the new text (sha256 %s).", out.ID, cards.Short(out.Hash))
		if out.TakenBack != "" {
			fmt.Fprint(cmd.OutOrStdout(), " "+out.TakenBack)
		}
		fmt.Fprintln(cmd.OutOrStdout())
		return nil
	},
}

var cardWithdrawCmd = &cobra.Command{
	Use:          "withdraw <id>",
	Short:        "Take an open card back: it no longer needs Ashvin",
	Args:         cobra.ExactArgs(1),
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		c := requireConfig()
		why := cardReason
		if why == "" {
			why = "the asker took it back"
		}
		out, err := cards.Withdraw(c.Home, args[0], why, time.Now())
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "%s withdrawn: %s\n", out.ID, out.Why)
		return nil
	},
}

var cardSnoozeCmd = &cobra.Command{
	Use:          "snooze <id>",
	Short:        "Hide an open card for a day",
	Args:         cobra.ExactArgs(1),
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		c := requireConfig()
		now := time.Now()
		out, err := cards.Snooze(c.Home, args[0], now.Add(cards.SnoozeFor), now)
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "%s snoozed until %s.\n", out.ID, out.Snoozed.Local().Format("Mon 15:04"))
		return nil
	},
}

func writeCardJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func renderCards(w io.Writer, list, all []cards.Card, now time.Time) {
	if len(list) == 0 {
		fmt.Fprintln(w, "No cards wait on Ashvin.")
		return
	}
	for _, c := range list {
		line := fmt.Sprintf("%-5s %-6s %-9s %4s  %s", c.ID, c.Kind, c.State, shortAge(now.Sub(c.Created)), clip(c.Question, 80))
		if b := cards.Behind(all, c); b != "" {
			line += " (behind " + b + ")"
		}
		fmt.Fprintln(w, line)
	}
}

// tooLong refuses a question over cards.QuestionWords words: a card names
// its subject and asks in that many, its background in --pick.
func tooLong(q string) error {
	if n := len(strings.Fields(q)); n > cards.QuestionWords {
		return fmt.Errorf("the question has %d words: ask it in %d or fewer, naming its subject; put the background in --pick", n, cards.QuestionWords)
	}
	return nil
}

func showCard(w io.Writer, c cards.Card, all []cards.Card) {
	fmt.Fprintf(w, "%s · %s · %s\n%s\n", c.ID, c.Kind, c.State, c.Question)
	field := func(name, v string) {
		if v != "" {
			fmt.Fprintf(w, "  %-14s %s\n", name, v)
		}
	}
	field("Drover's pick", c.Pick)
	field("Go does", c.Go)
	field("Undo", c.Undo)
	field("Options", strings.Join(c.Options, " · "))
	field("Track", c.Track)
	field("Goal", c.Goal)
	field("Thread", c.Thread)
	field("Link", c.Link)
	field("App", c.App)
	field("Note", c.Note)
	if c.Full != "" {
		fmt.Fprintf(w, "  In full:\n%s\n", indent(c.Full))
	}
	if c.Text != "" {
		fmt.Fprintf(w, "  Text (sha256 %s, pass it as --hash):\n%s\n  hash %s\n", cards.Short(c.Hash), indent(c.Text), c.Hash)
	}
	if b := cards.Behind(all, c); b != "" {
		field("Waits behind", b)
	}
	switch c.State {
	case cards.Answered:
		field("Answer", fmt.Sprintf("%s, %s at %s", c.Answer, c.WhereWords(), c.AnsweredAt.Local().Format("Mon 15:04")))
	case cards.Withdrawn:
		field("Withdrawn", c.Why)
	}
	field("Taken back", c.TakenBack)
	if !c.Unneeded.IsZero() {
		field("Didn't need", "Ashvin said ox didn't need to ask this")
	}
}

func indent(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = "    " + l
	}
	return strings.Join(lines, "\n")
}

func init() {
	f := cardAddCmd.Flags()
	f.Var(kindFlag{&cardIn.Kind}, "kind", "Start, Call, Send, Fact, Merge, Delete or Do (required)")
	f.StringVar(&cardIn.Question, "question", "", "What he's asked, in 20 words or fewer (required)")
	f.StringVar(&cardIn.Pick, "pick", "", "Drover's pick, and why")
	f.StringVar(&cardIn.Go, "go", "", "What Go does")
	f.StringVar(&cardIn.Undo, "undo", "", "How to undo it, or why it can't be")
	f.StringVar(&cardIn.Text, "text", "", "A Send's exact text")
	f.StringVar(&cardTextFile, "text-file", "", "Read a Send's exact text from a file")
	f.StringArrayVar(&cardIn.Options, "option", nil, "A button; the first is the main one (repeat)")
	f.StringVar(&cardIn.Track, "track", "", "The track it belongs to (its short label)")
	f.StringVar(&cardIn.Goal, "goal", "", "goal:g<n>, task:<n>, pr:<repo>#<n> or thread:<local id>; the thread by default")
	f.StringVar(&cardIn.Thread, "thread", "", "The desktop thread his answer goes back to (this thread by default)")
	f.StringVar(&cardIn.Link, "link", "", "Its PR on GitHub (a Merge card needs it), or the page a Do card's step is done on")
	f.StringVar(&cardIn.App, "app", "", "The Mac app a Do card's step is done in, when no page is: Terminal")
	f.StringVar(&cardIn.Where, "where", "", "Who or what it comes from (the thread's title by default)")
	f.StringVar(&cardIn.Always, "always", "", "prod or money: it asks him at every level, whatever the track's level")
	f.StringVar(&cardIn.Topic, "topic", "", "The kind of question, for \"Didn't need to ask me\" (a-z, 0-9, -)")
	f.BoolVar(&cardJSON, "json", false, "Print the card as JSON")
	_ = cardAddCmd.MarkFlagRequired("kind")
	_ = cardAddCmd.MarkFlagRequired("question")

	cardListCmd.Flags().BoolVar(&cardJSON, "json", false, "Machine-readable output")
	cardListCmd.Flags().BoolVar(&cardAll, "all", false, "Every card: answered and withdrawn too")
	cardShowCmd.Flags().BoolVar(&cardJSON, "json", false, "Machine-readable output")
	cardAnswerCmd.Flags().StringVar(&cardHash, "hash", "", "A Send's text hash, as ox card show prints it")
	cardEditCmd.Flags().StringVar(&cardIn.Text, "text", "", "The new text")
	cardEditCmd.Flags().StringVar(&cardTextFile, "text-file", "", "Read the new text from a file")
	cardWithdrawCmd.Flags().StringVar(&cardReason, "reason", "", "Why it no longer needs him")
	cardCmd.AddCommand(cardAddCmd, cardListCmd, cardShowCmd, cardAnswerCmd, cardEditCmd, cardWithdrawCmd, cardSnoozeCmd)
	rootCmd.AddCommand(cardCmd)
}

// kindFlag reads --kind as one of the seven kinds.
type kindFlag struct{ k *cards.Kind }

func (f kindFlag) String() string {
	if f.k == nil {
		return ""
	}
	return string(*f.k)
}

func (f kindFlag) Set(s string) error {
	k, ok := cards.ParseKind(s)
	if !ok {
		return fmt.Errorf("%q isn't one of Start, Call, Send, Fact, Merge, Delete, Do", s)
	}
	*f.k = k
	return nil
}

func (kindFlag) Type() string { return "kind" }

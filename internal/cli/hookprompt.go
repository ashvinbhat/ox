package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/crew"
	"github.com/ashvinbhat/ox/internal/desktop"
	"github.com/ashvinbhat/ox/internal/drover"
	"github.com/ashvinbhat/ox/internal/web"
)

var hookPromptCmd = &cobra.Command{
	Use:   "prompt",
	Short: "The UserPromptSubmit hook: tell a thread what happened in ox since",
	Long: `Claude Code runs this when Ashvin sends a message in a desktop thread. When
he answered or dismissed one of the thread's cards in ox, or wrote to ox's
copy of the thread, it adds one short block of context before his message:
what he did there, what that copy last said, and the link. Each item is told
once (~/.ox/heard/<thread>.json). With nothing to tell it prints nothing.

The first time ox tells a thread anything, what happened before the thread's
last reply is marked heard and left out: the thread already moved on past it.

Anything it can't read prints nothing: ox never blocks a message.`,
	Args: cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		os.Exit(promptHook(os.Stdin, os.Stdout, time.Now()))
	},
}

// promptInput is the part of Claude Code's UserPromptSubmit payload the
// hook reads.
type promptInput struct {
	SessionID  string `json:"session_id"`
	Transcript string `json:"transcript_path"`
}

// localThread is a desktop thread's id as the app names it.
var localThread = regexp.MustCompile(`^local_[A-Za-z0-9-]{1,64}$`)

// promptSelf finds the desktop thread a prompt was sent in: the id the app
// sets in every process a thread runs, else the thread whose Claude session
// it is. It never waits: a thread that can't be found hears nothing.
var promptSelf = func(cliID string) string {
	if id := os.Getenv(desktop.HostEnv); localThread.MatchString(id) {
		return id
	}
	sessions, _ := desktop.List(desktop.DefaultDir(), true)
	return desktop.ByCLISession(sessions, cliID)
}

func promptHook(stdin io.Reader, stdout io.Writer, now time.Time) (code int) {
	defer func() {
		if recover() != nil {
			code = 0
		}
	}()
	// ox's own chats and crew runs run his hooks too: they aren't threads.
	if os.Getenv(drover.ChatEnv) != "" || os.Getenv(crew.RunEnv) != "" {
		return 0
	}
	var in promptInput
	if json.NewDecoder(io.LimitReader(stdin, 1<<20)).Decode(&in) != nil || cfgErr != nil || cfg == nil {
		return 0
	}
	thread := promptSelf(in.SessionID)
	if thread == "" {
		return 0
	}
	text := tellThread(cfg.Home, thread, in.Transcript, oxLink(thread), now)
	if text == "" {
		return 0
	}
	_ = json.NewEncoder(stdout).Encode(map[string]any{
		"hookSpecificOutput": map[string]any{
			"hookEventName":     "UserPromptSubmit",
			"additionalContext": text,
		},
	})
	return 0
}

// oxLink is the thread's page in ox serve.
func oxLink(thread string) string {
	addr := os.Getenv(AddrEnv)
	if addr == "" {
		addr = web.DefaultAddr
	}
	return "http://" + addr + "/thread/" + thread
}

// heard is what a thread was already told of ox: the cards by id, and each
// chat's events up to a number.
type heard struct {
	Cards map[string]time.Time `json:"cards,omitempty"`
	Chats map[string]int       `json:"chats,omitempty"`
}

func heardPath(oxHome, thread string) string {
	return filepath.Join(oxHome, "heard", thread+".json")
}

// loadHeard reads a thread's heard file; ok is false when there's none yet.
func loadHeard(oxHome, thread string) (heard, bool) {
	h := heard{Cards: map[string]time.Time{}, Chats: map[string]int{}}
	b, err := os.ReadFile(heardPath(oxHome, thread))
	if err != nil {
		return h, false
	}
	_ = json.Unmarshal(b, &h)
	if h.Cards == nil {
		h.Cards = map[string]time.Time{}
	}
	if h.Chats == nil {
		h.Chats = map[string]int{}
	}
	return h, true
}

func saveHeard(oxHome, thread string, h heard) error {
	p := heardPath(oxHome, thread)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(h, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// Limits keep the block short.
const (
	tellSaid   = 300 // each of his messages
	tellLast   = 600 // the copy's last words
	tellWrote  = 4   // his latest messages
	tellAnswer = 200 // a card's answer
)

// news is one thing that happened in ox, with when.
type news struct {
	at   time.Time
	line string
}

// tellThread is the block a thread hears before his message: what he did
// for it in ox since it last heard, and what ox's copy of it last said.
// It marks all of it heard. Empty when there's nothing new.
func tellThread(oxHome, thread, transcript, link string, now time.Time) string {
	all, _ := cards.Load(oxHome)
	var mine []cards.Card
	for _, c := range all {
		if c.Thread == thread && (inOx(c) || dismissedBy(c)) {
			mine = append(mine, c)
		}
	}
	metas, _ := drover.NewStore(oxHome).List()
	var chats []drover.Meta
	for _, m := range metas {
		if m.Thread == thread {
			chats = append(chats, m)
		}
	}
	if len(mine) == 0 && len(chats) == 0 {
		return ""
	}
	h, known := loadHeard(oxHome, thread)
	// The first time ox tells this thread anything, what came before its
	// last reply is old: the thread moved on past it without ox's word.
	var since time.Time
	if !known && transcript != "" {
		since, _ = drover.LastReply(transcript)
	}
	var said, wrote []news
	replies := map[string]bool{}
	changed := false
	for _, c := range mine {
		replies[strings.TrimSpace(c.Reply())] = true
		if _, ok := h.Cards[c.ID]; ok {
			continue
		}
		at := c.AnsweredAt
		if dismissedBy(c) {
			at = c.Updated
		}
		h.Cards[c.ID], changed = at.UTC(), true
		if !at.After(since) {
			continue
		}
		q := clip(c.Question, 120)
		if dismissedBy(c) {
			said = append(said, news{at, fmt.Sprintf("dismissed your card %s (%q): don't wait on it", c.ID, q)})
		} else {
			said = append(said, news{at, fmt.Sprintf("answered your card %s (%q) %s: %s", c.ID, q, c.WhereWords(), clip(c.Answer, tellAnswer))})
		}
	}
	var last news
	for _, m := range chats {
		evs, err := drover.NewStore(oxHome).Events(m.ID)
		if err != nil {
			continue
		}
		upTo := h.Chats[m.ID]
		final := ""
		for _, ev := range evs {
			if ev.Seq <= upTo {
				continue
			}
			h.Chats[m.ID], changed = ev.Seq, true
			switch ev.Kind {
			case drover.KindYou:
				t := strings.TrimSpace(ev.Text)
				if t != "" && !replies[t] && ev.Time.After(since) {
					wrote = append(wrote, news{ev.Time, clip(t, tellSaid)})
				}
			case drover.KindDrover:
				final = ev.Text
			case drover.KindEnd:
				if t := strings.TrimSpace(final); t != "" && ev.Time.After(since) && ev.Time.After(last.at) {
					last = news{ev.Time, clip(t, tellLast)}
				}
				final = ""
			}
		}
	}
	if changed {
		_ = saveHeard(oxHome, thread, h)
	}
	if len(said) == 0 && len(wrote) == 0 && last.line == "" {
		return ""
	}
	byTime := func(n []news) { sort.SliceStable(n, func(i, j int) bool { return n[i].at.Before(n[j].at) }) }
	byTime(said)
	byTime(wrote)
	if len(wrote) > tellWrote {
		wrote = wrote[len(wrote)-tellWrote:]
	}
	var b strings.Builder
	fmt.Fprintf(&b, "From ox: since this thread last heard, Ashvin did this for it in ox (%s):\n", link)
	for _, n := range said {
		fmt.Fprintf(&b, "- He %s.\n", n.line)
	}
	for _, n := range wrote {
		fmt.Fprintf(&b, "- He wrote to ox's copy of this thread: %q\n", n.line)
	}
	if last.line != "" {
		fmt.Fprintf(&b, "- ox's copy last said: %q\n", last.line)
	}
	if len(wrote) > 0 || last.line != "" {
		b.WriteString("That copy is a separate session in this folder: check the files before you redo anything it did.\n")
	}
	b.WriteString("This is told once. His message follows.")
	return b.String()
}

// inOx says whether he answered a card in ox serve, or ox did for him: not
// one a thread answered with ox card answer.
func inOx(c cards.Card) bool {
	return c.State == cards.Answered && c.AnsweredIn != "" && c.AnsweredIn != cards.InCLI
}

// dismissedBy says whether he dismissed a card in ox.
func dismissedBy(c cards.Card) bool {
	return c.State == cards.Withdrawn && c.Why == cards.Dismissed
}

func init() {
	hookCmd.AddCommand(hookPromptCmd)
}

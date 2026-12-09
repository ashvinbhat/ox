package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/config"
	"github.com/ashvinbhat/ox/internal/crew"
	"github.com/ashvinbhat/ox/internal/desktop"
	"github.com/ashvinbhat/ox/internal/drover"
)

// promptRig is an ox home with a thread's card answered on Today, one he
// dismissed, and ox's copy of the thread with a turn in it.
type promptRig struct {
	t          *testing.T
	home       string
	transcript string
	store      *drover.Store
	chat       string
	at         time.Time
}

func newPromptRig(t *testing.T, thread string, at time.Time) *promptRig {
	t.Helper()
	r := &promptRig{t: t, home: t.TempDir(), at: at}
	r.store = drover.NewStore(r.home)
	r.transcript = filepath.Join(t.TempDir(), "thread.jsonl")
	r.reply(at.Add(-time.Hour))
	ask, err := cards.Add(r.home, cards.Card{Kind: cards.Call, Question: "Ship the flag now?", Options: []string{"Ship it", "Not yet"}, Thread: thread}, at)
	if err != nil {
		t.Fatal(err)
	}
	ask, err = cards.Answer(r.home, ask.ID, "Ship it", "", cards.InToday, at.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	name, _ := cards.Add(r.home, cards.Card{Kind: cards.Call, Question: "Which name?", Thread: thread}, at)
	if _, err := cards.Dismiss(r.home, name.ID, cards.Dismissed, at.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	other, _ := cards.Add(r.home, cards.Card{Kind: cards.Call, Question: "Not this thread's", Options: []string{"Yes"}, Thread: "local_other"}, at)
	_, _ = cards.Answer(r.home, other.ID, "Yes", "", cards.InToday, at.Add(time.Minute))
	m, err := r.store.Create("Journal since flag", nil, "", at)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.Update(m.ID, at, func(c *drover.Meta) { c.Thread = thread }); err != nil {
		t.Fatal(err)
	}
	r.chat = m.ID
	r.turn(ask.Reply(), "Shipping it now.", at.Add(time.Minute))
	r.turn("also add a test", "Added a test for --since.", at.Add(3*time.Minute))
	return r
}

// reply writes the app thread's last reply, at.
func (r *promptRig) reply(at time.Time) {
	line, _ := json.Marshal(map[string]any{"type": "assistant", "uuid": "a-" + at.Format("150405"), "timestamp": at.UTC().Format(time.RFC3339Nano),
		"message": map[string]any{"role": "assistant", "content": []map[string]string{{"type": "text", "text": "Done."}}}})
	f, _ := os.OpenFile(r.transcript, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	_, _ = f.Write(append(line, '\n'))
	f.Close()
}

// turn is one turn in ox's copy: his words, its last words.
func (r *promptRig) turn(you, said string, at time.Time) {
	r.t.Helper()
	if _, err := r.store.Append(r.chat,
		drover.Event{Time: at, Kind: drover.KindYou, Text: you},
		drover.Event{Time: at, Kind: drover.KindDrover, Text: "Looking."},
		drover.Event{Time: at, Kind: drover.KindDrover, Text: said},
		drover.Event{Time: at, Kind: drover.KindEnd}); err != nil {
		r.t.Fatal(err)
	}
}

// hook runs the prompt hook as Claude Code would and returns the context
// it added, "" for none.
func (r *promptRig) hook(now time.Time) string {
	r.t.Helper()
	in, _ := json.Marshal(map[string]string{"session_id": "11111111-2222-4333-8444-555555555555", "transcript_path": r.transcript, "prompt": "carry on"})
	var out bytes.Buffer
	if code := promptHook(bytes.NewReader(in), &out, now); code != 0 {
		r.t.Fatalf("the hook exited %d", code)
	}
	if out.Len() == 0 {
		return ""
	}
	var got struct {
		Out struct {
			Event   string `json:"hookEventName"`
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Out.Event != "UserPromptSubmit" {
		r.t.Fatalf("the hook printed %q (%v)", out.String(), err)
	}
	return got.Out.Context
}

// His next message in the app thread carries what he did for it in ox:
// his answer to its card, the card he dismissed, what he wrote to ox's
// copy and what that copy last said, with the link. Each is told once.
func TestPromptHookTellsTheThreadWhatHappenedInOx(t *testing.T) {
	defer func(c *config.Config, e error) { cfg, cfgErr = c, e }(cfg, cfgErr)
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	r := newPromptRig(t, "local_t1", at)
	cfg, cfgErr = &config.Config{Home: r.home}, nil
	t.Setenv(desktop.HostEnv, "local_t1")
	t.Setenv(drover.ChatEnv, "")
	t.Setenv(crew.RunEnv, "")
	t.Setenv(AddrEnv, "")

	got := r.hook(at.Add(time.Hour))
	for _, want := range []string{
		"http://127.0.0.1:7400/thread/local_t1",
		`He answered your card c1 ("Ship the flag now?") on Today: Ship it.`,
		`He dismissed your card c2 ("Which name?"): don't wait on it.`,
		`He wrote to ox's copy of this thread: "also add a test"`,
		`ox's copy last said: "Added a test for --since."`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the block is missing %q:\n%s", want, got)
		}
	}
	for _, not := range []string{"Not this thread's", "Ashvin answered card c1", "Looking.", "Shipping it now."} {
		if strings.Contains(got, not) {
			t.Errorf("the block says %q:\n%s", not, got)
		}
	}
	if again := r.hook(at.Add(time.Hour)); again != "" {
		t.Errorf("told twice:\n%s", again)
	}
	r.turn("and the docs?", "Docs updated.", at.Add(2*time.Hour))
	got = r.hook(at.Add(3 * time.Hour))
	if !strings.Contains(got, `"and the docs?"`) || !strings.Contains(got, `"Docs updated."`) || strings.Contains(got, "also add a test") || strings.Contains(got, "c1") {
		t.Errorf("after one more turn in ox, the block =\n%s\nwant only the new turn", got)
	}

	// ox's own chats run his hooks too, and say nothing there.
	r.turn("one more", "More.", at.Add(4*time.Hour))
	t.Setenv(drover.ChatEnv, "20261208-100000-abcdef")
	if got := r.hook(at.Add(5 * time.Hour)); got != "" {
		t.Errorf("the hook spoke in ox's own chat:\n%s", got)
	}
}

// The first time ox tells a thread anything, what came before the
// thread's last reply is old news: marked heard, left out.
func TestPromptHookLeavesOutWhatTheThreadMovedPast(t *testing.T) {
	defer func(c *config.Config, e error) { cfg, cfgErr = c, e }(cfg, cfgErr)
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	r := newPromptRig(t, "local_t2", at)
	cfg, cfgErr = &config.Config{Home: r.home}, nil
	t.Setenv(desktop.HostEnv, "local_t2")
	t.Setenv(drover.ChatEnv, "")
	t.Setenv(crew.RunEnv, "")
	r.reply(at.Add(time.Hour)) // he carried on in the app before ox's hook existed
	if got := r.hook(at.Add(2 * time.Hour)); got != "" {
		t.Errorf("old news told:\n%s", got)
	}
	r.turn("now this", "Did this.", at.Add(3*time.Hour))
	if got := r.hook(at.Add(4 * time.Hour)); !strings.Contains(got, `"now this"`) || strings.Contains(got, "also add a test") {
		t.Errorf("after the first time, the block =\n%s\nwant only the new turn", got)
	}

	t.Setenv(desktop.HostEnv, "local_quiet")
	if got := r.hook(at.Add(4 * time.Hour)); got != "" {
		t.Errorf("a thread with nothing in ox heard:\n%s", got)
	}
	if _, err := os.Stat(heardPath(r.home, "local_quiet")); !os.IsNotExist(err) {
		t.Errorf("a quiet thread got a heard file: %v", err)
	}
}

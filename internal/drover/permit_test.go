package drover

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeYoke is yoke's event log: a test writes what a command would leave
// in it, and Undo's status changes are kept.
type fakeYoke struct {
	mu     sync.Mutex
	events []YokeEvent
	seqs   map[string]int
	set    []string
}

func (f *fakeYoke) add(task string, seq int, typ, old, new string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.seqs == nil {
		f.seqs = map[string]int{}
	}
	f.seqs[task] = seq
	f.events = append([]YokeEvent{{Task: task, Type: typ, Old: old, New: new, At: time.Now()}}, f.events...)
}

func (f *fakeYoke) Events(n int) ([]YokeEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]YokeEvent(nil), f.events...), nil
}

func (f *fakeYoke) Find(ref string) (string, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if n, err := strconv.Atoi(strings.TrimPrefix(ref, "#")); err == nil {
		for h, s := range f.seqs {
			if s == n {
				return h, s, nil
			}
		}
	}
	if s, ok := f.seqs[ref]; ok {
		return ref, s, nil
	}
	return "", 0, fmt.Errorf("no task %s", ref)
}

func (f *fakeYoke) SetStatus(seq int, status string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.set = append(f.set, fmt.Sprintf("%d:%s", seq, status))
	return nil
}

// workRig is a thread's chat in a review checkout under a made-up home, its
// claude up, so its permit tool answers over HTTP as the real one does.
type workRig struct {
	*rig
	home  string
	chat  string
	yoke  *fakeYoke
	tasks *fakeTasks
	// ran is the command the last allowed Bash call runs.
	ran string
}

func newWorkRig(t *testing.T) *workRig {
	t.Helper()
	home, p := shellHome(t)
	w := &workRig{home: home, yoke: &fakeYoke{}, tasks: &fakeTasks{}}
	w.rig = newRigWith(t, func(c *Config) {
		c.Store = &Store{Dir: filepath.Join(home, ".ox", "chats")}
		c.Home, c.Yoke, c.Tasks = home, w.yoke, w.tasks
	})
	meta, err := w.store.Create("review", nil, "", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.store.Update(meta.ID, time.Now(), func(c *Meta) { c.Run, c.Dir = "g1-1", p.Dir }); err != nil {
		t.Fatal(err)
	}
	if err := w.m.Send(meta.ID, "hello"); err != nil {
		t.Fatal(err)
	}
	w.waitState(meta.ID, StateYours)
	w.chat = meta.ID
	return w
}

// permit is Claude asking ox's permit tool to run a command. It returns
// Claude's answer and the card it raised, if any; a card is answered with
// decide.
func (w *workRig) permit(id, tool string, input map[string]any, decide string) (behavior, message string, card bool) {
	w.t.Helper()
	got := make(chan string, 1)
	go func() {
		text, _ := callAs(w.t, w.store.TokenPath(w.chat), "permit", map[string]any{"tool_name": tool, "input": input, "tool_use_id": id})
		got <- text
	}()
	var text string
	deadline := time.After(10 * time.Second)
	for text == "" {
		select {
		case text = <-got:
		case <-deadline:
			w.t.Fatalf("%s: no answer", id)
		case <-time.After(20 * time.Millisecond):
			evs, _ := w.store.Events(w.chat)
			for _, ev := range evs {
				if ev.Kind == KindPermit && ev.Text == id && !card {
					card = true
					if err := w.m.Decide(w.chat, ev.ID, decide); err != nil {
						w.t.Fatal(err)
					}
				}
			}
		}
	}
	var out struct {
		Behavior string         `json:"behavior"`
		Message  string         `json:"message"`
		Input    map[string]any `json:"updatedInput"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		w.t.Fatalf("%s: permit answered %q", id, text)
	}
	w.ran, _ = out.Input["command"].(string)
	return out.Behavior, out.Message, card
}

func (w *workRig) bash(id, cmd, decide string) (string, string, bool) {
	w.t.Helper()
	return w.permit(id, "Bash", map[string]any{"command": strings.ReplaceAll(cmd, "HOME", w.home), "description": "x"}, decide)
}

func (w *workRig) has(kind Kind, text string) bool {
	evs, _ := w.store.Events(w.chat)
	for _, ev := range evs {
		if ev.Kind == kind && strings.Contains(ev.Text, text) {
			return true
		}
	}
	return false
}

// hasAct says the chat shows an act's ✓ line with its Undo.
func (w *workRig) hasAct(a Act) bool {
	evs, _ := w.store.Events(w.chat)
	for _, ev := range evs {
		if ev.Kind == KindAct && ev.ID == a.ID && ev.Text == a.Line {
			return true
		}
	}
	return false
}

// The eight commands the 7 Dec review chat asked about, replayed through
// the permit tool: reads run with no card, the send asks once and its
// retry goes through, python asks, bookkeeping runs.
func TestPermitReplaysTheEvidence(t *testing.T) {
	w := newWorkRig(t)
	for _, seq := range []int{5, 15, 30} {
		id := fmt.Sprintf("t%d", seq)
		b, msg, card := w.bash(id, evidence[seq], Deny)
		if b != "allow" || card {
			t.Errorf("seq %d: %s %q, card %v; want a read with no card", seq, b, msg, card)
		}
		if !w.has(KindLooked, id) {
			t.Errorf("seq %d isn't in the Looked at line", seq)
		}
		if !strings.Contains(w.ran, "command gh ") || strings.Contains(w.ran, "command command") {
			t.Errorf("seq %d runs as %q, not past aliases", seq, w.ran)
		}
	}
	for _, seq := range []int{35, 42, 46} {
		if _, _, card := w.bash(fmt.Sprintf("t%d", seq), evidence[seq], Deny); !card {
			t.Errorf("seq %d ran with no card", seq)
		}
	}
	if b, _, card := w.bash("t10", evidence[10], Allow); b != "allow" || !card {
		t.Fatalf("seq 10: %s, card %v; want one card he allows", b, card)
	}
	if strings.Contains(w.ran, "command ") {
		t.Errorf("a call he allowed on a card runs rewritten: %q", w.ran)
	}
	if b, _, card := w.bash("t25", evidence[25], Deny); b != "allow" || card {
		t.Errorf("seq 25: %s, card %v; want the retry to go through", b, card)
	}
	if !strings.HasPrefix(w.ran, "command ox review post") || !strings.Contains(w.ran, "| command head -40") {
		t.Errorf("the retry runs as %q", w.ran)
	}
	if !w.has(KindAct, "Ran again under your Allow this hour") {
		t.Error("the retry left no line in the chat")
	}
	other := strings.ReplaceAll(evidence[25], "pull/7514", "pull/7515")
	if _, _, card := w.bash("t25b", other, Deny); !card {
		t.Error("his Allow covered another PR")
	}
	round := filepath.Join(w.home, ".ox/reviews/work/CBX1-backend-7514/round.json")
	if err := os.WriteFile(round, []byte(`{"event":"APPROVE","body":"changed"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, card := w.bash("t25c", evidence[25], Deny); !card {
		t.Error("his Allow covered a changed file")
	}

	// Bookkeeping runs with no card; its result back, it shows as ✓ lines.
	if b, _, card := w.bash("t51", evidence[51], Deny); b != "allow" || card {
		t.Fatalf("seq 51: %s, card %v; want it to run", b, card)
	}
	w.yoke.add("h1", 701, "created", "", "Review backend#7514 (six campaign aggregates into store + facade)")
	w.yoke.add("h1", 701, "status_changed", "todo", "done")
	w.yoke.add("h2", 702, "created", "", "ox review post: a failed post prints cobra usage after the error")
	w.m.landed(w.chat, []string{"t51"}, false)
	acts, _ := LoadActs(w.m.Home())
	var lines []string
	byKind := map[ActKind]Act{}
	for _, a := range acts {
		if a.Chat == w.chat {
			lines = append(lines, a.Line)
			byKind[a.Kind] = a
		}
	}
	want := []string{
		"Added task #701: Review backend#7514 (six campaign aggregates into store + facade). Undo marks it dropped: yoke can't delete a task",
		"Marked task #701 done (it was todo)",
		"Added task #702: ox review post: a failed post prints cobra usage after the error. Undo marks it dropped: yoke can't delete a task",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Fatalf("✓ lines:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	for _, a := range acts {
		if a.Chat == w.chat && !a.Undoable() {
			t.Errorf("%q has no Undo", a.Line)
		}
		if a.Chat == w.chat && !w.hasAct(a) {
			t.Errorf("%q isn't in the chat with its Undo", a.Line)
		}
	}
	if _, err := w.m.Undo(byKind[ActStatus].ID); err != nil {
		t.Fatal(err)
	}
	if strings.Join(w.yoke.set, ",") != "701:todo" {
		t.Errorf("Undo of done set %v, want 701:todo", w.yoke.set)
	}
	if _, err := w.m.Undo(byKind[ActTask].ID); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(w.tasks.dropped) != "[702]" {
		t.Errorf("Undo of an add dropped %v, want [702]", w.tasks.dropped)
	}

	// A secret read is refused with no card, Bash or Read.
	for _, c := range []struct{ tool, path string }{{"Bash", "cat HOME/.ox/secrets.env"}, {"Read", "HOME/.ox/secrets.env"}, {"Bash", "cd HOME/.ox && grep -r TOKEN ."}} {
		in := map[string]any{"command": strings.ReplaceAll(c.path, "HOME", w.home)}
		if c.tool == "Read" {
			in = map[string]any{"file_path": strings.ReplaceAll(c.path, "HOME", w.home)}
		}
		b, msg, card := w.permit("secret", c.tool, in, Allow)
		if b != "deny" || card || !strings.HasPrefix(msg, secretRefusal) {
			t.Errorf("%s %s: %s %q, card %v; want refused with no card", c.tool, c.path, b, msg, card)
		}
	}
}

// A call that carries more than ox reads (run_in_background) asks.
func TestPermitAsksAboutABackgroundCall(t *testing.T) {
	w := newWorkRig(t)
	_, _, card := w.permit("bg", "Bash", map[string]any{"command": "git status", "run_in_background": true}, Deny)
	if !card {
		t.Error("a background call ran with no card")
	}
}

// ox journal add and ox review record run with no card, and Undo takes
// each back, the ledger only while it holds what the command wrote.
func TestBookkeepingJournalAndLedger(t *testing.T) {
	w := newWorkRig(t)
	day := filepath.Join(w.home, ".ox/journal", time.Now().Format("2006-01-02")+".md")
	before := "# Journal\n"
	if err := os.WriteFile(day, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := `ox journal add --decided "Parse Bash with a real parser" --over "regex rules" --why "rules match text"`
	if b, _, card := w.bash("j1", cmd, Deny); b != "allow" || card {
		t.Fatalf("journal add: %s, card %v", b, card)
	}
	block := "### 10:00 · ox · drover\n- Decided: Parse Bash with a real parser\n- Over: regex rules\n"
	if err := os.WriteFile(day, []byte(before+"\n"+block), 0o600); err != nil {
		t.Fatal(err)
	}
	ledger := filepath.Join(w.home, ".ox/reviews/CBX1-backend-7514.json")
	rec := `ox review record https://github.com/CBX1/backend/pull/7514 --verdict approve`
	if b, _, card := w.bash("r1", rec, Deny); b != "allow" || card {
		t.Fatalf("review record: %s, card %v", b, card)
	}
	if err := os.WriteFile(ledger, []byte(`{"rounds":[{"n":1}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	w.m.landed(w.chat, nil, true)
	acts, _ := LoadActs(w.m.Home())
	byKind := map[ActKind]Act{}
	for _, a := range acts {
		if a.Chat == w.chat {
			byKind[a.Kind] = a
		}
	}
	d, l := byKind[ActDecision], byKind[ActLedger]
	if d.Line != "Logged a decision in today's journal: Parse Bash with a real parser" || !d.Undoable() || !w.hasAct(d) {
		t.Errorf("decision act = %+v", d)
	}
	if l.Line != "Saved CBX1-backend-7514 in ox's review ledger" || !l.Undoable() || !w.hasAct(l) {
		t.Errorf("ledger act = %+v", l)
	}
	if _, err := w.m.Undo(d.ID); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(day); string(b) != before {
		t.Errorf("journal after Undo = %q", b)
	}
	if err := os.WriteFile(ledger, []byte(`{"rounds":[{"n":1},{"n":2}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := w.m.Undo(l.ID); err == nil {
		t.Error("Undo overwrote a ledger that changed since")
	}
	if err := os.WriteFile(ledger, []byte(`{"rounds":[{"n":1}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := w.m.Undo(l.ID); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(ledger); string(b) != `{"rounds":[]}` {
		t.Errorf("ledger after Undo = %q", b)
	}
}

// Drover's Go on a Bash send covers that send for the hour: a retry with a
// different pipe tail goes through, another body or PR doesn't.
func TestDroverSendGoCoversTheSameSend(t *testing.T) {
	clock := time.Now()
	tr := newToolRig(t, func(c *Config) { c.Now = func() time.Time { return clock } })
	cmd := "gh pr comment 7 --repo a/b --body 'LGTM'"
	if text, isErr := tr.call(toolSend, map[string]any{"to": "a/b#7", "text": "LGTM", "call": map[string]any{"tool": "Bash", "input": map[string]any{"command": cmd}}}); isErr {
		t.Fatal(text)
	}
	c := lastCard(t, tr.home())
	tr.answer(c.ID, "Send")
	run := func(cmd string) bool {
		ok, _ := tr.m.gate(tr.chat, "Bash", map[string]any{"command": cmd})
		return ok
	}
	if !run(cmd + " 2>&1 | tail -3") {
		t.Fatal("the send with a pipe tail didn't go after Go")
	}
	if !run(cmd) {
		t.Error("a retry within the hour didn't go")
	}
	evs, _ := tr.store.Events(tr.chat)
	shown := false
	for _, ev := range evs {
		shown = shown || (ev.Kind == KindAct && ev.Text == "Ran again under your Go this hour: gh pr comment 7 --repo a/b --body LGTM")
	}
	if !shown {
		t.Error("the retry's line doesn't show the send as he'd read it")
	}
	if run("gh pr comment 7 --repo a/b --body 'LGTM, merging'") {
		t.Error("Go covered another body")
	}
	if run("gh pr comment 8 --repo a/b --body 'LGTM'") {
		t.Error("Go covered another PR")
	}
	if run(cmd + "; gh pr comment 8 --repo a/b --body 'LGTM'") {
		t.Error("Go covered a second send riding along")
	}
	if run(cmd + " && rm -rf x") {
		t.Error("Go covered a write riding along")
	}
	clock = clock.Add(goFor + time.Minute)
	if run(cmd) {
		t.Error("Go covered a retry after the hour")
	}
}

// The chat page folds every read ox let through into the turn's one tool
// line, as "looked at": no card, nothing he allowed.
func TestLookedReadsFoldIntoOneLine(t *testing.T) {
	evs := []Event{ev(1, KindYou, text("where's the PR?"))}
	for i, cmd := range []string{"git status --short", "gh pr view 1 --repo a/b"} {
		call := fmt.Sprintf("t%d", i)
		in, _ := json.Marshal(map[string]any{"command": cmd})
		evs = append(evs,
			ev(10+i*3, KindTool, tool("Bash"), id(call), input(string(in))),
			ev(11+i*3, KindLooked, text(call)),
			ev(12+i*3, KindResult, id(call), text("ok")))
	}
	evs = append(evs, ev(30, KindDrover, text("Open.")), ev(31, KindEnd, text("done")))
	turn := Blocks(evs, StateYours)[1].Turn
	if len(turn.Parts) != 2 || turn.Parts[0].Tools == nil {
		t.Fatalf("parts = %+v, want one tool line then the text", turn.Parts)
	}
	if got := turn.Parts[0].Tools.Line(); got != "Looked at 2 things" {
		t.Errorf("line = %q, want Looked at 2 things", got)
	}
}

package drover

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// rig is a Manager over testdata/fakeclaude, with the permit tool served
// over HTTP the way ox serve serves it.
type rig struct {
	t     *testing.T
	m     *Manager
	store *Store
	out   string // where the fake records its args and env
	cfg   Config
	srv   *httptest.Server
}

func newRig(t *testing.T, env ...string) *rig {
	t.Helper()
	return newRigWith(t, nil, env...)
}

// newRigWith is newRig with its Config changed first.
func newRigWith(t *testing.T, edit func(*Config), env ...string) *rig {
	t.Helper()
	bin, err := filepath.Abs("testdata/fakeclaude")
	if err != nil {
		t.Fatal(err)
	}
	hello, _ := filepath.Abs("testdata/claude-hello.jsonl")
	auth, _ := filepath.Abs("../crew/testdata/claude-auth-failed.jsonl")
	r := &rig{t: t, out: t.TempDir(), store: &Store{Dir: filepath.Join(t.TempDir(), "chats")}}
	base := append(os.Environ(), "FAKE_OUT="+r.out, "FAKE_HELLO="+hello, "FAKE_AUTH="+auth)
	r.cfg = Config{Store: r.store, Bin: bin, Dir: t.TempDir(), Env: append(base, env...), Home: t.TempDir()}
	if edit != nil {
		edit(&r.cfg)
	}
	r.store = r.cfg.Store
	r.start()
	t.Cleanup(func() {
		r.m.Shutdown(5 * time.Second)
		r.srv.Close()
	})
	return r
}

// start makes the Manager, as ox serve does when it starts.
func (r *rig) start() {
	var m *Manager
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { m.PermitHandler().ServeHTTP(w, req) }))
	cfg := r.cfg
	cfg.PermitURL = r.srv.URL + "/drover/mcp"
	m = NewManager(cfg)
	m.Recover()
	r.m = m
}

// startWork starts a chat that works on code, as a flown run's does: it
// asks with permission cards, where Drover itself has ox's tools.
func (r *rig) startWork(text string) (Meta, error) {
	meta, err := r.store.Create("work", nil, "", time.Now())
	if err != nil {
		return Meta{}, err
	}
	meta, err = r.store.Update(meta.ID, time.Now(), func(c *Meta) { c.Run = "g1-1" })
	if err != nil {
		return Meta{}, err
	}
	return meta, r.m.Send(meta.ID, text)
}

// restart is ox serve stopping and starting again.
func (r *rig) restart() {
	r.m.Shutdown(5 * time.Second)
	r.srv.Close()
	r.start()
}

// waitState waits for the chat to reach state.
func (r *rig) waitState(id string, want State) Meta {
	r.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		meta, err := r.store.Get(id)
		if err == nil && meta.State == want {
			return meta
		}
		if time.Now().After(deadline) {
			evs, _ := r.store.Events(id)
			r.t.Fatalf("chat %s is %q, want %q; events: %+v", id, meta.State, want, evs)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// waitFor waits until the chat's log has an event matching ok.
func (r *rig) waitFor(id string, ok func(Event) bool) Event {
	r.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		evs, _ := r.store.Events(id)
		for _, ev := range evs {
			if ok(ev) {
				return ev
			}
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("no such event in %+v", evs)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// spawns is the argument list of each process the fake was started as.
func (r *rig) spawns() [][]string {
	r.t.Helper()
	files, _ := filepath.Glob(filepath.Join(r.out, "args-*"))
	var out [][]string
	for _, f := range files {
		b, _ := os.ReadFile(f)
		out = append(out, strings.Split(strings.TrimSpace(string(b)), "\n"))
	}
	return out
}

func (r *rig) envs() []string {
	r.t.Helper()
	files, _ := filepath.Glob(filepath.Join(r.out, "env-*"))
	var out []string
	for _, f := range files {
		b, _ := os.ReadFile(f)
		out = append(out, string(b))
	}
	return out
}

// kinds is the events' kinds in order, the process lines left out. A
// call's tool line and its permission card race (Claude's stream and the
// permit tool's HTTP call reach ox side by side), so a card logged just
// before its tool line reads as tool, then card.
func kinds(evs []Event) []Kind {
	var ks []Kind
	for _, ev := range evs {
		if ev.Kind != KindProc {
			ks = append(ks, ev.Kind)
		}
	}
	for i := 1; i < len(ks); i++ {
		if ks[i-1] == KindPermit && ks[i] == KindTool {
			ks[i-1], ks[i] = KindTool, KindPermit
		}
	}
	return ks
}

func flagValue(args []string, flag string) string {
	if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

func TestChatTurnLogsMessagesAndResumesAfterARestart(t *testing.T) {
	r := newRig(t)
	meta, err := r.m.Start("hello there", nil)
	if err != nil {
		t.Fatal(err)
	}
	meta = r.waitState(meta.ID, StateYours)
	if !meta.Started || meta.Title != "hello there" {
		t.Errorf("meta after the first turn = %+v, want started with the message as title", meta)
	}
	evs := slices.DeleteFunc(mustEvents(t, r.store, meta.ID), func(ev Event) bool { return ev.Kind == KindProc })
	if got := kinds(evs); !slices.Equal(got, []Kind{KindYou, KindDrover, KindEnd}) {
		t.Fatalf("events = %v, want you, drover, end", got)
	}
	if !strings.HasPrefix(evs[1].Text, "Oxen are cattle trained as draft animals") {
		t.Errorf("Drover's text = %q, want the captured reply whole", evs[1].Text)
	}
	if !r.m.Live(meta.ID) {
		t.Error("the chat's process closed after one turn; it should stay up for the next message")
	}
	first := r.spawns()
	if len(first) != 1 || flagValue(first[0], "--session-id") != meta.Session || slices.Contains(first[0], "--resume") {
		t.Fatalf("first start args = %v, want --session-id %s", first, meta.Session)
	}

	r.restart()
	if r.m.Live(meta.ID) {
		t.Fatal("a chat process outlived the server that started it")
	}
	if err := r.m.Send(meta.ID, "hello again"); err != nil {
		t.Fatal(err)
	}
	r.waitState(meta.ID, StateYours)
	all := r.spawns()
	if len(all) != 2 {
		t.Fatalf("%d starts, want 2", len(all))
	}
	var resumed bool
	for _, args := range all {
		if flagValue(args, "--resume") == meta.Session {
			resumed = true
		}
	}
	if !resumed {
		t.Errorf("after a restart the chat didn't resume session %s: %v", meta.Session, all)
	}
	evs, _ = r.store.Events(meta.ID)
	if got := kinds(evs); !slices.Equal(got, []Kind{KindYou, KindDrover, KindEnd, KindYou, KindDrover, KindEnd}) {
		t.Errorf("events after the second turn = %v", got)
	}
}

func TestChatRunsWithTheSafeFlagsInItsFolder(t *testing.T) {
	r := newRig(t)
	meta, _ := r.m.Start("hi", nil)
	r.waitState(meta.ID, StateYours)
	args := r.spawns()[0]
	if flagValue(args, "--permission-prompt-tool") != PermitTool {
		t.Errorf("claude started without --permission-prompt-tool %s: %v", PermitTool, args)
	}
	if flagValue(args, "--permission-mode") != "manual" {
		t.Errorf("permission mode = %q, want manual", flagValue(args, "--permission-mode"))
	}
	if got, want := flagValue(args, "--settings"), r.store.Path(meta.ID, "settings.json"); got != want {
		t.Errorf("--settings = %q, want the chat's own %s", got, want)
	}
	if _, err := os.Stat(r.m.SettingsPath()); err != nil {
		t.Errorf("Drover's settings file wasn't written: %v", err)
	}
	for _, bad := range []string{"--dangerously-skip-permissions", "--allow-dangerously-skip-permissions", "bypassPermissions", "--bare", "--strict-mcp-config"} {
		if slices.Contains(args, bad) {
			t.Errorf("claude got %s: %v", bad, args)
		}
	}
	// Drover loads only his user settings (TestDroverRefusesARawWrite);
	// nothing else picks which settings load.
	if i := slices.Index(args, "--setting-sources"); i >= 0 && args[i+1] != "user" {
		t.Errorf("--setting-sources %s: %v", args[i+1], args)
	}
	pwd, _ := os.ReadFile(filepath.Join(r.out, "pwd"))
	if got, _ := filepath.EvalSymlinks(strings.TrimSpace(string(pwd))); got != mustReal(t, r.cfg.Dir) {
		t.Errorf("claude ran in %s, want %s", got, r.cfg.Dir)
	}
}

func mustReal(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestCheckArgsRefusesSkippedPermissions(t *testing.T) {
	ok := Args(Meta{Session: "s"}, "/x/mcp.json", "/x/settings.json")
	if err := checkArgs(ok); err != nil {
		t.Fatalf("checkArgs(Args) = %v", err)
	}
	for _, bad := range [][]string{
		append(slices.Clone(ok), "--dangerously-skip-permissions"),
		append(slices.Clone(ok), "--permission-mode", "bypassPermissions"),
		append(slices.Clone(ok), "--allow-dangerously-skip-permissions"),
		{"-p", "--input-format", "stream-json"},
		{"-p", "--settings", "/x/settings.json"},
		{"-p", "--settings", "/x/settings.json", "--permission-prompt-tool", "mcp__other__permit"},
		{"-p", "--permission-prompt-tool", PermitTool},
		{"-p", "--permission-prompt-tool", PermitTool, "--settings", "--verbose"},
	} {
		if checkArgs(bad) == nil {
			t.Errorf("checkArgs(%v) passed", bad)
		}
	}
}

func TestChatEnvironmentCarriesNoKeys(t *testing.T) {
	r := newRig(t, "ANTHROPIC_API_KEY=sk-ant-test", "ANTHROPIC_AUTH_TOKEN=tok", "CLAUDE_CODE_OAUTH_TOKEN=oauth", "CLAUDECODE=1", "CLAUDE_CODE_SESSION_ID=desk")
	meta, _ := r.m.Start("hi", nil)
	r.waitState(meta.ID, StateYours)
	envs := r.envs()
	if len(envs) != 1 {
		t.Fatalf("%d env records, want 1", len(envs))
	}
	for _, line := range strings.Split(envs[0], "\n") {
		name, _, _ := strings.Cut(line, "=")
		if strings.HasPrefix(name, "ANTHROPIC_") || strings.HasPrefix(name, "CLAUDE") {
			t.Errorf("Drover's claude got %s", name)
		}
	}
	if !strings.Contains(envs[0], "FAKE_OUT=") {
		t.Error("the rest of the environment didn't reach claude")
	}
}

func TestPermitCardAllowOnce(t *testing.T) {
	r := newRig(t)
	meta, _ := r.startWork("permit please")
	r.waitState(meta.ID, StatePermit)
	card := r.waitFor(meta.ID, func(ev Event) bool { return ev.Kind == KindPermit })
	if card.Tool != "Bash" || !strings.Contains(string(card.Input), `"command":"touch probe"`) {
		t.Errorf("card = %+v, want Bash with the exact input", card)
	}
	if err := r.m.Decide(meta.ID, card.ID, Allow); err != nil {
		t.Fatal(err)
	}
	r.waitState(meta.ID, StateYours)
	evs, _ := r.store.Events(meta.ID)
	want := []Kind{KindYou, KindTool, KindPermit, KindDecided, KindResult, KindDrover, KindEnd}
	if got := kinds(evs); !slices.Equal(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	if evs[len(evs)-2].Text != "allowed" {
		t.Errorf("Claude heard %q, want allowed", evs[len(evs)-2].Text)
	}
	if err := r.m.Decide(meta.ID, card.ID, Deny); err != ErrGone {
		t.Errorf("answering a card twice = %v, want ErrGone", err)
	}
}

func TestPermitCardDeny(t *testing.T) {
	r := newRig(t)
	meta, _ := r.startWork("permit please")
	r.waitState(meta.ID, StatePermit)
	card := r.waitFor(meta.ID, func(ev Event) bool { return ev.Kind == KindPermit })
	if err := r.m.Decide(meta.ID, card.ID, Deny); err != nil {
		t.Fatal(err)
	}
	r.waitState(meta.ID, StateYours)
	r.waitFor(meta.ID, func(ev Event) bool { return ev.Kind == KindDrover && ev.Text == "denied" })
	r.waitFor(meta.ID, func(ev Event) bool { return ev.Kind == KindDecided && ev.Decision == Deny })
}

func TestPermitToolRefusesAnUnknownToken(t *testing.T) {
	r := newRig(t)
	for _, auth := range []string{"", "Bearer nope"} {
		req, _ := http.NewRequest(http.MethodPost, r.srv.URL+"/drover/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized {
			t.Errorf("permit tool with %q = %d, want 401", auth, res.StatusCode)
		}
	}
}

func TestStopInterruptsTheTurnAndKeepsTheProcess(t *testing.T) {
	r := newRig(t)
	meta, _ := r.m.Start("slow one", nil)
	r.waitState(meta.ID, StateWorking)
	deadline := time.Now().Add(5 * time.Second)
	for r.m.Draft(meta.ID) == "" && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if got := r.m.Draft(meta.ID); got != "Oxen walk " {
		t.Errorf("draft while writing = %q, want the streamed text", got)
	}
	if blocks := View(mustEvents(t, r.store, meta.ID), StateWorking, r.m.Draft(meta.ID)); !strings.Contains(lastTurnText(blocks), "Oxen walk") {
		t.Errorf("the running turn doesn't show the text so far: %+v", blocks)
	}
	if err := r.m.Stop(meta.ID); err != nil {
		t.Fatal(err)
	}
	r.waitState(meta.ID, StateYours)
	r.waitFor(meta.ID, func(ev Event) bool { return ev.Kind == KindEnd && ev.Text == "stopped" })
	evs, _ := r.store.Events(meta.ID)
	for _, ev := range evs {
		if ev.Kind == KindError {
			t.Errorf("a stopped turn showed an error: %+v", ev)
		}
	}
	if !r.m.Live(meta.ID) {
		t.Error("Stop ended the process; Claude's interrupt keeps it")
	}
	if err := r.m.Send(meta.ID, "hi"); err != nil {
		t.Fatal(err)
	}
	r.waitState(meta.ID, StateYours)
	if n := len(r.spawns()); n != 1 {
		t.Errorf("%d processes, want the one that was interrupted", n)
	}
}

func TestStopEndsAProcessThatIgnoresTheInterrupt(t *testing.T) {
	old := stopGrace
	stopGrace = 200 * time.Millisecond
	t.Cleanup(func() { stopGrace = old })
	r := newRig(t)
	meta, _ := r.m.Start("stuck", nil)
	r.waitState(meta.ID, StateWorking)
	time.Sleep(100 * time.Millisecond)
	if err := r.m.Stop(meta.ID); err != nil {
		t.Fatal(err)
	}
	r.waitState(meta.ID, StateYours)
	r.waitFor(meta.ID, func(ev Event) bool { return ev.Kind == KindEnd && ev.Text == "stopped" })
	if r.m.Live(meta.ID) {
		t.Error("the process that ignored the interrupt is still up")
	}
}

func TestStopWithdrawsAnOpenCard(t *testing.T) {
	r := newRig(t)
	meta, _ := r.startWork("permit please")
	r.waitState(meta.ID, StatePermit)
	card := r.waitFor(meta.ID, func(ev Event) bool { return ev.Kind == KindPermit })
	if err := r.m.Stop(meta.ID); err != nil {
		t.Fatal(err)
	}
	r.waitFor(meta.ID, func(ev Event) bool { return ev.Kind == KindDecided && ev.ID == card.ID && ev.Decision == Ended })
	r.waitState(meta.ID, StateYours)
}

func TestIdleProcessCloses(t *testing.T) {
	r := newRig(t)
	meta, _ := r.m.Start("hi", nil)
	r.waitState(meta.ID, StateYours)
	r.m.Sweep(time.Now())
	if !r.m.Live(meta.ID) {
		t.Fatal("Sweep closed a process that just answered")
	}
	r.m.Sweep(time.Now().Add(IdleAfter + time.Second))
	deadline := time.Now().Add(5 * time.Second)
	for r.m.Live(meta.ID) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if r.m.Live(meta.ID) {
		t.Fatal("a process idle past IdleAfter is still up")
	}
	if got := r.waitState(meta.ID, StateYours); got.State != StateYours {
		t.Fatalf("an idle close changed the chat to %s", got.State)
	}
	if err := r.m.Send(meta.ID, "hi again"); err != nil {
		t.Fatal(err)
	}
	r.waitState(meta.ID, StateYours)
	spawns := r.spawns()
	if len(spawns) != 2 {
		t.Fatalf("%d starts, want a second after the idle close", len(spawns))
	}
	var resumed bool
	for _, a := range spawns {
		resumed = resumed || flagValue(a, "--resume") == meta.Session
	}
	if !resumed {
		t.Errorf("the next message after an idle close didn't resume the session: %v", spawns)
	}
}

func TestSweepLeavesAWaitingCard(t *testing.T) {
	r := newRig(t)
	meta, _ := r.startWork("permit please")
	r.waitState(meta.ID, StatePermit)
	r.m.Sweep(time.Now().Add(IdleAfter + time.Hour))
	time.Sleep(100 * time.Millisecond)
	if !r.m.Live(meta.ID) {
		t.Fatal("Sweep closed a chat whose card waits on him")
	}
}

func TestRestartMidTurnEndsTheTurnAndItsCard(t *testing.T) {
	r := newRig(t)
	meta, _ := r.startWork("permit please")
	r.waitState(meta.ID, StatePermit)
	card := r.waitFor(meta.ID, func(ev Event) bool { return ev.Kind == KindPermit })

	r.restart()
	got := r.waitState(meta.ID, StateYours)
	if got.State != StateYours {
		t.Fatalf("state after restart = %s", got.State)
	}
	r.waitFor(meta.ID, func(ev Event) bool { return ev.Kind == KindDecided && ev.ID == card.ID && ev.Decision == Ended })
	r.waitFor(meta.ID, func(ev Event) bool { return ev.Kind == KindEnd && ev.Text == "restarted" })
	blocks := Blocks(mustEvents(t, r.store, meta.ID), StateYours)
	last := blocks[len(blocks)-1].Turn
	if last == nil || last.Parts[len(last.Parts)-1].End != "restarted" || !last.Parts[len(last.Parts)-1].Latest {
		t.Errorf("the chat doesn't end on the restart note with its Continue button: %+v", last)
	}
}

func TestSignedOutOffersSignIn(t *testing.T) {
	r := newRig(t)
	meta, _ := r.m.Start("authfail", nil)
	r.waitState(meta.ID, StateYours)
	ev := r.waitFor(meta.ID, func(ev Event) bool { return ev.Kind == KindError })
	if ev.Fix != FixSignIn || !strings.Contains(ev.Text, "OAuth session expired") {
		t.Errorf("error = %+v, want the sign-in fix", ev)
	}
	sum := Summarize(mustMeta(t, r.store, meta.ID), mustEvents(t, r.store, meta.ID))
	if !sum.Failed {
		t.Error("home doesn't see the chat's turn failed")
	}
}

func TestMissingClaudeOffersInstall(t *testing.T) {
	r := newRig(t)
	r.m.cfg.Bin = filepath.Join(t.TempDir(), "no-claude-here")
	meta, _ := r.m.Start("hi", nil)
	r.waitState(meta.ID, StateYours)
	ev := r.waitFor(meta.ID, func(ev Event) bool { return ev.Kind == KindError })
	if ev.Fix != FixInstall {
		t.Errorf("error = %+v, want the install fix", ev)
	}
	r.m.cfg.Bin = r.cfg.Bin
	if err := r.m.Retry(meta.ID); err != nil {
		t.Fatal(err)
	}
	r.waitFor(meta.ID, func(ev Event) bool { return ev.Kind == KindDrover && ev.Text == "ok" })
	evs, _ := r.store.Events(meta.ID)
	if n := len(slices.DeleteFunc(slices.Clone(evs), func(ev Event) bool { return ev.Kind != KindYou })); n != 1 {
		t.Errorf("Try again added a message: %d of his messages", n)
	}
}

func TestLostSessionStartsFresh(t *testing.T) {
	r := newRig(t, "FAKE_LOST=1")
	meta, _ := r.m.Start("hi", nil)
	meta = r.waitState(meta.ID, StateYours)
	r.restart()
	if err := r.m.Send(meta.ID, "hi again"); err != nil {
		t.Fatal(err)
	}
	r.waitState(meta.ID, StateYours)
	ev := r.waitFor(meta.ID, func(ev Event) bool { return ev.Kind == KindError })
	if !strings.Contains(ev.Text, "fresh one") {
		t.Errorf("error = %q", ev.Text)
	}
	after := mustMeta(t, r.store, meta.ID)
	if after.Started || after.Session == meta.Session {
		t.Errorf("after a lost session the chat still points at it: %+v", after)
	}
}

func TestAskChatSendsTheAskOnce(t *testing.T) {
	r := newRig(t)
	meta, err := r.m.Open(Ask{ID: "review:backend#7090", Kind: "Review", Text: "Stop lead capture skipping windows", Where: "backend", Facts: []string{"Waiting 5 days"}}, "Help me with this.")
	if err != nil {
		t.Fatal(err)
	}
	if meta.Draft != "Help me with this." || meta.Title != "Stop lead capture skipping windows" {
		t.Errorf("ask chat = %+v", meta)
	}
	if err := r.m.Send(meta.ID, "Help me with this."); err != nil {
		t.Fatal(err)
	}
	r.waitState(meta.ID, StateYours)
	if err := r.m.Send(meta.ID, "and then?"); err != nil {
		t.Fatal(err)
	}
	r.waitState(meta.ID, StateYours)
	var withAsk int
	for _, ev := range mustEvents(t, r.store, meta.ID) {
		if ev.Kind == KindYou && strings.Contains(ev.Context, "- Ask: Stop lead capture skipping windows") {
			withAsk++
		}
	}
	if withAsk != 1 {
		t.Errorf("%d messages carried the ask, want the first only", withAsk)
	}
	if got := mustMeta(t, r.store, meta.ID).Draft; got != "" {
		t.Errorf("draft after sending = %q", got)
	}
}

func TestBackgroundTurnShowsAsWorking(t *testing.T) {
	r := newRig(t)
	meta, _ := r.m.Start("wake", nil)
	r.waitFor(meta.ID, func(ev Event) bool { return ev.Kind == KindDrover && ev.Text == "the background task finished" })
	r.waitState(meta.ID, StateYours)
	ends := 0
	for _, ev := range mustEvents(t, r.store, meta.ID) {
		if ev.Kind == KindEnd {
			ends++
		}
	}
	if ends != 2 {
		t.Errorf("%d turn ends, want Claude's own second turn logged too", ends)
	}
}

func TestBusyChatRefusesASecondMessage(t *testing.T) {
	r := newRig(t)
	meta, _ := r.m.Start("slow", nil)
	r.waitState(meta.ID, StateWorking)
	if err := r.m.Send(meta.ID, "and another"); err != ErrBusy {
		t.Errorf("Send while working = %v, want ErrBusy", err)
	}
	_ = r.m.Stop(meta.ID)
	r.waitState(meta.ID, StateYours)
}

func TestCloseAndReopen(t *testing.T) {
	r := newRig(t)
	meta, _ := r.m.Start("hi", nil)
	r.waitState(meta.ID, StateYours)
	if err := r.m.Close(meta.ID); err != nil {
		t.Fatal(err)
	}
	closed := mustMeta(t, r.store, meta.ID)
	if closed.State != StateClosed || closed.Closed.IsZero() {
		t.Fatalf("after Close: %+v", closed)
	}
	deadline := time.Now().Add(5 * time.Second)
	for r.m.Live(meta.ID) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if r.m.Live(meta.ID) {
		t.Error("a closed chat's process is still up")
	}
	if got := mustMeta(t, r.store, meta.ID).State; got != StateClosed {
		t.Errorf("the process closing reopened the chat: %s", got)
	}
	if err := r.m.Reopen(meta.ID); err != nil {
		t.Fatal(err)
	}
	if got := mustMeta(t, r.store, meta.ID); got.State != StateYours || !got.Closed.IsZero() {
		t.Errorf("after Reopen: %+v", got)
	}
}

func mustEvents(t *testing.T, s *Store, id string) []Event {
	t.Helper()
	evs, err := s.Events(id)
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

func mustMeta(t *testing.T, s *Store, id string) Meta {
	t.Helper()
	m, err := s.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func lastTurnText(blocks []Block) string {
	if len(blocks) == 0 || blocks[len(blocks)-1].Turn == nil {
		return ""
	}
	var b strings.Builder
	for _, p := range blocks[len(blocks)-1].Turn.Parts {
		b.WriteString(p.Text)
	}
	return b.String()
}

// sampleThread is a desktop thread for a chat to continue.
func sampleThread(t *testing.T) ThreadRef {
	return ThreadRef{ID: "local_t1", Title: "Journal since flag", Session: "11111111-2222-4333-8444-555555555555", Dir: t.TempDir(), Model: "claude-opus-5-5", Effort: "high"}
}

// The first reply forks the thread's session, in the thread's folder with
// its model; later turns resume the fork, never the thread's own session.
func TestContinueForksTheThread(t *testing.T) {
	r := newRig(t)
	ref := sampleThread(t)
	meta, err := r.m.Continue(ref, "hello", false)
	if err != nil {
		t.Fatal(err)
	}
	r.waitState(meta.ID, StateYours)
	args := r.spawns()[0]
	if flagValue(args, "--resume") != ref.Session || !slices.Contains(args, "--fork-session") || slices.Contains(args, "--session-id") {
		t.Fatalf("the first turn didn't fork the thread: %v", args)
	}
	if flagValue(args, "--model") != "claude-opus-5-5" || flagValue(args, "--effort") != "high" {
		t.Errorf("the fork runs without the thread's model and effort: %v", args)
	}
	// The fork runs under Drover's settings like any chat: the read-only
	// list and the secret denies hold in a thread continued in ox too.
	if err := checkArgs(args); err != nil {
		t.Errorf("the fork's flags: %v", err)
	}
	set, err := os.ReadFile(flagValue(args, "--settings"))
	if err != nil {
		t.Fatalf("the fork runs without Drover's settings: %v", err)
	}
	allow, _, secrets := Rules()
	for _, rule := range append(allow[:1], secrets...) {
		if !strings.Contains(string(set), rule) {
			t.Errorf("the fork's settings lack %s", rule)
		}
	}
	pwd, _ := os.ReadFile(filepath.Join(r.out, "pwd"))
	if got, _ := filepath.EvalSymlinks(strings.TrimSpace(string(pwd))); got != mustReal(t, ref.Dir) {
		t.Errorf("the fork ran in %s, want the thread's folder %s", got, ref.Dir)
	}
	got, _ := r.store.Get(meta.ID)
	if !got.Started || got.Session != "f0f0f0f0-2222-4333-8444-555555555555" || got.Thread != "local_t1" || got.Fork != ref.Session || got.Title != "Journal since flag" {
		t.Fatalf("after the fork, the chat = %+v", got)
	}

	// A second reply goes to the same chat; after a restart it resumes the
	// fork.
	again, err := r.m.Continue(ref, "hello", false)
	if err != nil || again.ID != meta.ID {
		t.Fatalf("a second reply made chat %s (%v), want %s", again.ID, err, meta.ID)
	}
	r.waitState(meta.ID, StateYours)
	r.restart()
	if _, err := r.m.Continue(ref, "hello", false); err != nil {
		t.Fatal(err)
	}
	r.waitState(meta.ID, StateYours)
	spawns := r.spawns()
	if len(spawns) != 2 {
		t.Fatalf("spawns = %d, want 2", len(spawns))
	}
	for _, a := range spawns {
		if flagValue(a, "--resume") == ref.Session && !slices.Contains(a, "--fork-session") {
			t.Errorf("the thread's own session was resumed without a fork: %v", a)
		}
	}
	if chats, _ := r.store.List(); len(chats) != 1 {
		t.Errorf("chats = %d, want one per thread", len(chats))
	}
}

// Claude is never started on a thread's own session without the fork.
func TestCheckForkRefusesTheThreadsOwnSession(t *testing.T) {
	m := Meta{Session: "s", Fork: "11111111-2222-4333-8444-555555555555", Thread: "local_t1"}
	if err := checkFork(m, Args(m, "/x/mcp.json", "/x/settings.json")); err != nil {
		t.Fatalf("checkFork(Args) = %v", err)
	}
	started := m
	started.Started, started.Session = true, m.Fork
	if a := Args(started, "/x/mcp.json", "/x/settings.json"); !slices.Contains(a, "--fork-session") {
		t.Errorf("a chat that holds the thread's own session resumes it unforked: %v", a)
	}
	bad := []string{"-p", "--resume", m.Fork}
	if checkFork(m, bad) == nil {
		t.Errorf("checkFork(%v) passed", bad)
	}
	if checkFork(Meta{Session: "s"}, []string{"--resume", "s"}) != nil {
		t.Error("a chat of ox's own is held to the fork rule")
	}
}

// A reply held for a thread mid-turn starts nothing until it's sent.
func TestQueuedReplyWaitsUntilSent(t *testing.T) {
	r := newRig(t)
	ref := sampleThread(t)
	meta, err := r.m.Continue(ref, "first", true)
	if err != nil || meta.Queued != "first" {
		t.Fatalf("queue: %+v, %v", meta, err)
	}
	meta, _ = r.m.Continue(ref, "second", true)
	if meta.Queued != "first\n\nsecond" {
		t.Errorf("queued = %q", meta.Queued)
	}
	if len(r.spawns()) != 0 {
		t.Fatal("a held reply started claude")
	}
	if err := r.m.Unqueue(meta.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.store.Get(meta.ID); got.Queued != "" || got.Draft != "first\n\nsecond" {
		t.Errorf("taken back: %+v", got)
	}
	_, _ = r.m.Continue(ref, "hello", true)
	if err := r.m.SendQueued(meta.ID); err != nil {
		t.Fatal(err)
	}
	r.waitState(meta.ID, StateYours)
	if got, _ := r.store.Get(meta.ID); got.Queued != "" || !slices.Contains(r.spawns()[0], "--fork-session") {
		t.Errorf("sent: %+v %v", got, r.spawns())
	}
}

func TestPermitCardAskWhy(t *testing.T) {
	r := newRig(t)
	meta, _ := r.startWork("permit please")
	r.waitState(meta.ID, StatePermit)
	card := r.waitFor(meta.ID, func(ev Event) bool { return ev.Kind == KindPermit })
	if err := r.m.Decide(meta.ID, card.ID, Why); err != nil {
		t.Fatal(err)
	}
	r.waitState(meta.ID, StateYours)
	r.waitFor(meta.ID, func(ev Event) bool { return ev.Kind == KindDrover && ev.Text == "asked why" })
	evs, _ := r.store.Events(meta.ID)
	want := []Kind{KindYou, KindTool, KindPermit, KindDecided, KindYou, KindResult, KindDrover, KindEnd}
	if got := kinds(evs); !slices.Equal(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	if you := evs[len(evs)-4]; you.Kind != KindYou || you.Text != WhyText {
		t.Errorf("his question = %+v", you)
	}
}

// Ask Drover why never lets the call run: Claude hears his question as a
// refusal that says he hasn't said no.
func TestWhyNeverAllows(t *testing.T) {
	res := answer(Why, map[string]any{"command": "rm -rf /tmp/x"})
	var out struct{ Behavior, Message string }
	if err := json.Unmarshal([]byte(res.Content[0].(*mcp.TextContent).Text), &out); err != nil {
		t.Fatal(err)
	}
	if out.Behavior != "deny" || !strings.Contains(out.Message, WhyText) || !strings.Contains(out.Message, "hasn't said no") {
		t.Errorf("answer = %+v", out)
	}
	if err := (&Manager{permits: map[string]*permit{}}).Decide("c", "k", "maybe"); err != ErrGone {
		t.Errorf("an unknown decision = %v, want ErrGone", err)
	}
}

// A fork records where it copied the thread. Once the thread moved on in
// the app, his next reply makes a fresh copy from the thread's session as
// it is now: its first message carries what the old copy did, and the old
// copy is closed and kept, pointing at the new one.
func TestAFreshCopyTakesOverWhenTheThreadMovedOn(t *testing.T) {
	projects := t.TempDir()
	ref := sampleThread(t)
	path := filepath.Join(projects, "-Users-me-ox", ref.Session+".jsonl")
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	last := time.Date(2026, 12, 8, 9, 30, 0, 0, time.UTC)
	lines := []string{
		`{"type":"user","uuid":"u-1","timestamp":"2026-12-08T09:29:00Z","message":{"role":"user","content":"add a flag"}}`,
		`{"type":"assistant","uuid":"u-2","timestamp":"2026-12-08T09:30:00Z","message":{"role":"assistant","content":[{"type":"text","text":"Added."}]}}`,
		`{"type":"last-prompt","lastPrompt":"add a flag"}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := newRigWith(t, func(c *Config) { c.Projects = projects })
	old, err := r.m.Continue(ref, "hello", false)
	if err != nil {
		t.Fatal(err)
	}
	old = r.waitState(old.ID, StateYours)
	if old.ForkUUID != "u-2" || !old.ForkAt.Equal(last) {
		t.Fatalf("the fork point = %q at %v, want the transcript's last entry u-2 at %v", old.ForkUUID, old.ForkAt, last)
	}
	turns := []HistoryTurn{{From: FromYou, Start: last.Add(-time.Minute)}}
	if MovedOn(old, ref.Session, turns) {
		t.Fatal("a thread with no turn after the fork moved on")
	}
	if !MovedOn(old, ref.Session, append(turns, HistoryTurn{From: FromYou, Start: last.Add(time.Minute)})) || !MovedOn(old, "22222222-2222-4333-8444-555555555555", turns) {
		t.Fatal("a turn after the fork, or a new session, isn't moving on")
	}

	fresh := ref
	fresh.Fresh = true
	meta, err := r.m.Continue(fresh, "and now?", false)
	if err != nil {
		t.Fatal(err)
	}
	if meta.ID == old.ID || meta.Prev != old.ID || meta.Fork != ref.Session || meta.Thread != ref.ID {
		t.Fatalf("the fresh copy = %+v, want a new chat after %s", meta, old.ID)
	}
	r.waitState(meta.ID, StateYours)
	gone, _ := r.store.Get(old.ID)
	if gone.State != StateClosed || gone.Next != meta.ID {
		t.Errorf("the old copy = %s, next %q; want it closed, pointing at %s", gone.State, gone.Next, meta.ID)
	}
	if now, _ := r.store.ForThread(ref.ID); now.ID != meta.ID {
		t.Errorf("the thread's chat is %s, want the fresh copy %s", now.ID, meta.ID)
	}
	// Order doesn't decide it: a copy a fresh one took over from is never
	// the thread's chat, even when it sorts first.
	_, _ = r.store.Update(old.ID, gone.Updated, func(c *Meta) { c.Created = meta.Created.Add(time.Second) })
	if now, _ := r.store.ForThread(ref.ID); now.ID != meta.ID {
		t.Errorf("with the old copy sorted first, the thread's chat is %s, want %s", now.ID, meta.ID)
	}
	evs, _ := r.store.Events(meta.ID)
	var first Event
	for _, ev := range evs {
		if ev.Kind == KindYou {
			first = ev
			break
		}
	}
	if first.Text != "and now?" || !strings.Contains(first.Context, `He wrote: "hello"`) || !strings.Contains(first.Context, "It answered: ") {
		t.Errorf("the fresh copy's first message = %q with %q, want what the old copy did", first.Text, first.Context)
	}
	spawns := r.spawns()
	if a := spawns[len(spawns)-1]; flagValue(a, "--resume") != ref.Session || !slices.Contains(a, "--fork-session") {
		t.Errorf("the fresh copy didn't fork the thread's session: %v", a)
	}

	// Without Fresh, replies go on in the copy that took over.
	again, _ := r.m.Continue(ref, "more", false)
	if again.ID != meta.ID {
		t.Errorf("a later reply went to %s, want %s", again.ID, meta.ID)
	}
}

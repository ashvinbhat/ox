package crew

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ashvinbhat/ox/internal/config"
)

// signedIn is codex saying it runs on his ChatGPT sign-in.
func signedIn() (string, error) { return "Logged in using ChatGPT", nil }

// codex.jsonl is a live `codex exec --json` run (codex-cli 0.174, scrubbed):
// it read the files, fixed greet.sh with a heredoc and ran the test.
func TestCodexStream(t *testing.T) {
	repo := newRepo(t)
	bin, out := fake(t, "codex.jsonl", "README.md")
	t.Setenv("OPENAI_API_KEY", "sk-openai-test")
	t.Setenv("CODEX_API_KEY", "sk-codex-test")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test")
	a, _ := FromConfig("codex", config.CrewConfig{Codex: config.CrewAgentConfig{Model: "gpt-test"}}, nil)
	ca := a.(codexAgent)
	ca.Bin = bin
	p := Policy{CodexLogin: signedIn}

	e, evs := run(t, context.Background(), ca, p, Brief{Goal: "Make greet.sh say hello, ox", Repo: repo})

	want := []Kind{KindNote, KindStart, KindNote, KindRun, KindRun, KindRun, KindNote, KindDone, KindNote}
	if got := kinds(evs); !slices.Equal(got, want) {
		t.Fatalf("event kinds = %v, want %v", got, want)
	}
	if got := texts(evs, KindRun)[0]; got != "pwd && rg --files" {
		t.Errorf("a command shows without codex's shell wrapper: %q", got)
	}
	r := e.Report
	if r.Status != StatusDone || r.Session != "01a24c30-2898-7eb1-bd9d-8936c0d3ed20" || !strings.HasPrefix(r.Summary, "Updated greet.sh") || r.Commit == "" {
		t.Errorf("report = %+v", r)
	}
	args := recorded(t, out, "args")
	for _, a := range []string{"exec\n", "--json\n", "--ignore-user-config\n", "approval_policy=\"never\"\n", "sandbox_mode=\"workspace-write\"\n", "network_access=false\n", "-m\ngpt-test\n", "-C\n" + e.Worktree + "\n"} {
		if !strings.Contains(args, a) {
			t.Errorf("codex args lack %q:\n%s", a, args)
		}
	}
	if !strings.HasSuffix(args, "\n-\n") {
		t.Errorf("codex doesn't read its prompt from stdin:\n%s", args)
	}
	if got := recorded(t, out, "stdin"); !strings.Contains(got, "Goal: Make greet.sh say hello, ox") {
		t.Errorf("prompt = %q", got)
	}
	env := recorded(t, out, "env")
	for _, k := range []string{"OPENAI_API_KEY", "CODEX_API_KEY", "ANTHROPIC_API_KEY"} {
		if strings.Contains(env, k+"=") {
			t.Errorf("codex got %s: it runs on his sign-in only", k)
		}
	}
}

func TestCodexFileChangesAndAFailedTurn(t *testing.T) {
	repo := newRepo(t)
	bin, _ := fake(t, "codex-edit-failed.jsonl", "")
	a, _ := NewAgent("codex", Options{Bin: bin})

	e, evs := run(t, context.Background(), a, Policy{CodexLogin: signedIn}, Brief{Goal: "Keep a role per page", Repo: repo})

	if got := texts(evs, KindEdit); !slices.Equal(got, []string{"README.md", "/etc/hosts"}) {
		t.Errorf("edits = %q: one per file, a path outside the worktree kept whole", got)
	}
	if got := texts(evs, KindTests); !slices.Equal(got, []string{"go test ./...", "failed: FAIL"}) {
		t.Errorf("tests = %q", got)
	}
	if r := e.Report; r.Status != StatusFailed || r.Error != "stream disconnected before completion" || r.Commit != "" {
		t.Errorf("a failed turn = %+v", r)
	}
}

// Codex runs only on his own sign-in: a key or no sign-in refuses the run
// before anything is made.
func TestCodexOnlyOnHisSignIn(t *testing.T) {
	repo := newRepo(t)
	for name, login := range map[string]func() (string, error){
		"api key":    func() (string, error) { return "Logged in using an API key - sk-proj-***", nil },
		"signed out": func() (string, error) { return "Not logged in", errors.New("exit status 1") },
	} {
		a, _ := NewAgent("codex", Options{Bin: "/nonexistent"})
		store := Store{Dir: filepath.Join(t.TempDir(), "runs")}
		_, err := Execute(context.Background(), Job{Store: store, Agent: a, Policy: Policy{CodexLogin: login}, Brief: Brief{Goal: "x", Repo: repo}})
		if err == nil {
			t.Errorf("%s: codex ran", name)
		}
		if list, _ := store.List(); len(list) != 0 {
			t.Errorf("%s: a refused run left a folder", name)
		}
	}
	if err := (Policy{CodexLogin: signedIn}).AgentAllowed(repo, "codex"); err != nil {
		t.Errorf("codex on his ChatGPT sign-in refused: %v", err)
	}
}

// A goal's run asks him with an <ox-ask> block, commits nothing, and the
// next turn resumes the same session in the same worktree.
func TestARunAsksThenCarriesOn(t *testing.T) {
	repo := newRepo(t)
	bin, out := fake(t, "claude-ask.jsonl", "")
	a, _ := NewAgent("claude", Options{Bin: bin})
	store := Store{Dir: filepath.Join(t.TempDir(), "runs")}
	b := Brief{Goal: "Keep every page's role", Repo: repo, Asks: true, Steps: []string{"Read the sync code", "Write the fix and its test"}}
	e, err := Prepare(Job{Store: store, Agent: a, Brief: b})
	if err != nil {
		t.Fatal(err)
	}
	var evs []Event
	rep, err := Attempt(context.Background(), e, Turn{Agent: a, OnEvent: func(ev Event) { evs = append(evs, ev) }})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Status != StatusAsked || rep.Ask == nil || rep.Ask.Question != "Each page's role, or only the highest?" ||
		!slices.Equal(rep.Ask.Options, []string{"Each page", "Highest only"}) || rep.Ask.Kind != "Call" || rep.Commit != "" {
		t.Fatalf("asked = %+v (ask %+v)", rep, rep.Ask)
	}
	if got := texts(evs, KindStep); !slices.Equal(got, []string{"1: The sync keeps only the first page it sees."}) {
		t.Errorf("steps = %q", got)
	}
	if got := texts(evs, KindAsk); !slices.Equal(got, []string{"Each page's role, or only the highest?"}) {
		t.Errorf("ask events = %q", got)
	}
	prompt := recorded(t, out, "stdin")
	for _, want := range []string{"1. Read the sync code", "2. Write the fix and its test", "<ox-step n=", "<ox-ask>"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the prompt lacks %q", want)
		}
	}

	t.Setenv("FAKE_STREAM", mustAbs(t, "testdata/claude-steps-done.jsonl"))
	t.Setenv("FAKE_EDIT", "README.md")
	rep, err = Attempt(context.Background(), e, Turn{Agent: a, Prompt: "Each page", Resume: "5f0c2a7e-1b3d-4c5e-8f9a-0b1c2d3e4f50"})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Status != StatusDone || rep.Commit == "" {
		t.Fatalf("the second turn = %+v", rep)
	}
	if args := recorded(t, out, "args"); !strings.Contains(args, "--resume\n5f0c2a7e-1b3d-4c5e-8f9a-0b1c2d3e4f50\n") {
		t.Errorf("the second turn didn't resume the session:\n%s", args)
	}
	if got := recorded(t, out, "stdin"); got != "Each page" {
		t.Errorf("the second turn got %q, want his answer", got)
	}
	all, _ := e.Events()
	if got := texts(all, KindStep); !slices.Equal(got, []string{"1: The sync keeps only the first page it sees.", "2: Kept a role per page, with its test."}) {
		t.Errorf("events.jsonl keeps both turns' steps: %q", got)
	}
}

func TestCodexResumesItsSession(t *testing.T) {
	repo := newRepo(t)
	bin, out := fake(t, "codex.jsonl", "")
	a, _ := NewAgent("codex", Options{Bin: bin})
	store := Store{Dir: filepath.Join(t.TempDir(), "runs")}
	e, err := Prepare(Job{Store: store, Agent: a, Policy: Policy{CodexLogin: signedIn}, Brief: Brief{Goal: "x", Repo: repo}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Attempt(context.Background(), e, Turn{Agent: a, Prompt: "Each page", Resume: "01a24c30-2898-7eb1-bd9d-8936c0d3ed20"}); err != nil {
		t.Fatal(err)
	}
	args := recorded(t, out, "args")
	if !strings.HasPrefix(args, "exec\nresume\n") || !strings.HasSuffix(args, "\n01a24c30-2898-7eb1-bd9d-8936c0d3ed20\n-\n") || strings.Contains(args, "-C\n") {
		t.Errorf("codex resume args = %q", args)
	}
}

func mustAbs(t *testing.T, p string) string {
	t.Helper()
	abs, err := filepath.Abs(p)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

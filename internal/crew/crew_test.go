package crew

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/config"
)

// newRepo is a git repo in a temp dir with one commit on main holding
// README.md. HOME points at a temp dir too, so no global git config applies.
func newRepo(t *testing.T) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repo := t.TempDir()
	git(t, repo, "init", "-q", "-b", "main")
	git(t, repo, "config", "user.name", "Test")
	git(t, repo, "config", "user.email", "test@example.com")
	git(t, repo, "config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-q", "-m", "init")
	return repo
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// fake wires testdata/fakeagent to replay stream, appending a line to edit
// (relative to the worktree) when it's set. It returns the folder where the
// fake records its args, env, stdin and working directory.
func fake(t *testing.T, stream, edit string) (bin, out string) {
	t.Helper()
	bin, err := filepath.Abs("testdata/fakeagent")
	if err != nil {
		t.Fatal(err)
	}
	streamPath, _ := filepath.Abs(filepath.Join("testdata", stream))
	out = t.TempDir()
	t.Setenv("FAKE_OUT", out)
	t.Setenv("FAKE_STREAM", streamPath)
	t.Setenv("FAKE_EDIT", edit)
	t.Setenv("FAKE_EXIT", "0")
	t.Setenv("FAKE_SLEEP", "")
	return bin, out
}

func recorded(t *testing.T, out, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(out, name))
	if err != nil {
		t.Fatalf("the fake agent left no %s: %v", name, err)
	}
	return string(b)
}

func run(t *testing.T, ctx context.Context, a Agent, p Policy, b Brief) (Entry, []Event) {
	t.Helper()
	store := Store{Dir: filepath.Join(t.TempDir(), "runs")}
	var seen []Event
	e, err := Execute(ctx, Job{Store: store, Agent: a, Policy: p, Brief: b, OnEvent: func(ev Event) { seen = append(seen, ev) }})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	logged, err := e.Events()
	if err != nil {
		t.Fatal(err)
	}
	if len(logged) != len(seen) {
		t.Errorf("events.jsonl has %d events, OnEvent saw %d", len(logged), len(seen))
	}
	return e, logged
}

func kinds(evs []Event) []Kind {
	var ks []Kind
	for _, ev := range evs {
		ks = append(ks, ev.Kind)
	}
	return ks
}

func texts(evs []Event, k Kind) []string {
	var ts []string
	for _, ev := range evs {
		if ev.Kind == k {
			ts = append(ts, ev.Text)
		}
	}
	return ts
}

func TestClaudeRunLeavesEventsReportAndACommit(t *testing.T) {
	repo := newRepo(t)
	bin, out := fake(t, "claude-done.jsonl", "README.md")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test")
	t.Setenv("CLAUDECODE", "1")
	a, _ := NewAgent("claude", Options{Bin: bin, Model: "sonnet"})
	b := Brief{Goal: "Add a line to README", DoneWhen: []string{"README.md has one more line"}, StayInside: []string{"README.md"}, Repo: repo}

	e, evs := run(t, context.Background(), a, PolicyFrom(config.CrewConfig{}), b)

	// claude-done.jsonl is a live run's stream (scrubbed): Claude added the
	// line and ran make test in one Bash call.
	want := []Kind{KindNote, KindStart, KindRun, KindTests, KindTests, KindNote, KindDone, KindNote}
	if got := kinds(evs); !slices.Equal(got, want) {
		t.Fatalf("event kinds = %v, want %v", got, want)
	}
	if got := texts(evs, KindTests); !slices.Equal(got, []string{"printf 'Crew was here.\\n' >> README.md && make test; git status --short", "passed: M README.md"}) {
		t.Errorf("tests = %q", got)
	}
	for _, ev := range evs[1 : len(evs)-1] {
		if len(ev.Raw) == 0 {
			t.Errorf("%s event %q has no raw line", ev.Kind, ev.Text)
		}
	}

	r := e.Report
	if r.Status != StatusDone || !strings.HasPrefix(r.Summary, "Added the line 'Crew was here.'") || len(r.Unsure) != 0 {
		t.Errorf("report = %+v", r)
	}
	if !slices.Equal(r.Changed, []string{"README.md"}) || !strings.Contains(r.TestTail, "ok: README ends with the crew line") || r.Session == "" {
		t.Errorf("report = %+v", r)
	}
	if head := git(t, e.Worktree, "rev-parse", "HEAD"); r.Commit != head || head == e.BaseSHA {
		t.Errorf("commit = %q, worktree HEAD %q, base %q", r.Commit, head, e.BaseSHA)
	}
	if got := git(t, e.Worktree, "log", "-1", "--format=%s"); got != b.Goal {
		t.Errorf("commit subject = %q", got)
	}
	if got := git(t, e.Worktree, "branch", "--show-current"); got != "crew/"+e.ID {
		t.Errorf("branch = %q", got)
	}
	if got := git(t, repo, "branch", "--show-current"); got != "main" {
		t.Errorf("the repo's own checkout moved to %q", got)
	}
	for _, f := range []string{"brief.json", "run.json", "events.jsonl", "report.json", "stream.jsonl", "claude-settings.json"} {
		if _, err := os.Stat(filepath.Join(e.Dir, f)); err != nil {
			t.Errorf("run folder lacks %s", f)
		}
	}

	args := recorded(t, out, "args")
	for _, a := range []string{"-p\n", "--output-format\nstream-json\n", "--permission-prompts\nnone\n", "--setting-sources\nproject,local\n", "--strict-mcp-config\n", "--tools\nBash,Read,Edit,Write,NotebookEdit\n", "--model\nsonnet\n"} {
		if !strings.Contains(args, a) {
			t.Errorf("claude args lack %q:\n%s", a, args)
		}
	}
	var settings struct {
		Sandbox struct {
			Enabled, AutoAllowBashIfSandboxed, AllowUnsandboxedCommands bool
		}
	}
	if err := readJSON(filepath.Join(e.Dir, "claude-settings.json"), &settings); err != nil || !settings.Sandbox.Enabled || settings.Sandbox.AllowUnsandboxedCommands {
		t.Errorf("settings file = %+v (%v), want the sandbox on with no way out", settings, err)
	}
	if got := recorded(t, out, "stdin"); !strings.Contains(got, "Goal: Add a line to README") || !strings.Contains(got, "<ox-report>") {
		t.Errorf("prompt = %q", got)
	}
	if got := strings.TrimSpace(recorded(t, out, "pwd")); realPath(got) != realPath(e.Worktree) {
		t.Errorf("agent ran in %q, want the worktree %q", got, e.Worktree)
	}
	env := recorded(t, out, "env")
	if strings.Contains(env, "ANTHROPIC_API_KEY") || strings.Contains(env, "CLAUDECODE") {
		t.Errorf("claude's environment carries an Anthropic key or a desktop variable:\n%s", env)
	}
	if !strings.Contains(env, RunEnv+"="+e.ID+"\n") {
		t.Errorf("claude's environment doesn't name its run (%s=%s):\n%s", RunEnv, e.ID, env)
	}
}

// A crew Claude builds Go from the run's own cache: the sandbox may write
// only there and reach only Go's two hosts, and the shared module cache is
// read through GOPROXY=file://, never written.
func TestClaudeBuildsGoOnlyFromTheRunsOwnCache(t *testing.T) {
	repo := newRepo(t)
	bin, out := fake(t, "claude-done.jsonl", "README.md")
	a, _ := NewAgent("claude", Options{Bin: bin})

	e, _ := run(t, context.Background(), a, PolicyFrom(config.CrewConfig{}), Brief{Goal: "Add a line", Repo: repo})

	cache := realPath(filepath.Join(e.Dir, "cache"))
	var s struct {
		Sandbox struct {
			Enabled, AllowUnsandboxedCommands, EnableWeakerNetworkIsolation bool
			Filesystem                                                      struct{ AllowWrite []string }
			Network                                                         struct{ AllowedDomains []string }
		}
		Permissions struct{ Allow []string }
	}
	if err := readJSON(filepath.Join(e.Dir, "claude-settings.json"), &s); err != nil {
		t.Fatal(err)
	}
	if !s.Sandbox.Enabled || s.Sandbox.AllowUnsandboxedCommands || !s.Sandbox.EnableWeakerNetworkIsolation {
		t.Errorf("sandbox = %+v", s.Sandbox)
	}
	if !slices.Equal(s.Sandbox.Filesystem.AllowWrite, []string{cache}) {
		t.Errorf("writable outside the worktree: %q, want only the run's cache %q", s.Sandbox.Filesystem.AllowWrite, cache)
	}
	if !slices.Equal(s.Sandbox.Network.AllowedDomains, []string{"proxy.golang.org", "sum.golang.org"}) {
		t.Errorf("reachable hosts = %q, want only Go's two", s.Sandbox.Network.AllowedDomains)
	}
	if !slices.Equal(s.Permissions.Allow, []string{"Bash"}) {
		t.Errorf("allowed = %q, want Bash (still sandboxed)", s.Permissions.Allow)
	}

	env := map[string]string{}
	for _, kv := range strings.Split(recorded(t, out, "env"), "\n") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	for k, want := range map[string]string{
		"GOCACHE":     filepath.Join(cache, "go-build"),
		"GOMODCACHE":  filepath.Join(cache, "mod"),
		"GOPATH":      filepath.Join(cache, "gopath"),
		"GOTOOLCHAIN": "local",
		"GOFLAGS":     "-modcacherw",
	} {
		if env[k] != want {
			t.Errorf("%s = %q, want %q", k, env[k], want)
		}
	}
	shared, rest, _ := strings.Cut(env["GOPROXY"], ",")
	if !strings.HasPrefix(shared, "file:///") || !strings.HasSuffix(shared, "/cache/download") || strings.HasPrefix(strings.TrimPrefix(shared, "file://"), cache) || rest != "https://proxy.golang.org" {
		t.Errorf("GOPROXY = %q, want the shared module cache read-only, then proxy.golang.org", env["GOPROXY"])
	}
}

func TestChildEnvNeverCarriesAnAnthropicKeyOrAnotherSecret(t *testing.T) {
	parent := []string{
		"PATH=/bin", "ANTHROPIC_AUTH_TOKEN=tok", "ANTHROPIC_BASE_URL=http://127.0.0.1:9",
		"CLAUDE_CODE_OAUTH_TOKEN=oat", "CLAUDECODE=1", "CLAUDE_CONFIG_DIR=/cfg",
		"PROD_MONGO_URL=mongodb://prod", "GEMINI_API_KEY=from-shell",
	}
	secrets := map[string]string{"PROD_MONGO_URL": "x", "GEMINI_API_KEY": "from-file", "OPENROUTER_API_KEY": "or", "ANTHROPIC_API_KEY": "sk-file"}
	for _, keys := range [][]string{nil, {"GEMINI_API_KEY"}, {"OPENROUTER_API_KEY"}, {"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN"}} {
		env := childEnv(parent, secrets, keys)
		got := map[string]string{}
		for _, kv := range env {
			k, v, _ := strings.Cut(kv, "=")
			got[k] = v
		}
		for k := range got {
			if strings.HasPrefix(k, "ANTHROPIC_") || (strings.HasPrefix(k, "CLAUDE") && k != "CLAUDE_CONFIG_DIR") {
				t.Errorf("keys %v: the child gets %s", keys, k)
			}
		}
		if _, ok := got["PROD_MONGO_URL"]; ok {
			t.Errorf("keys %v: a secret the agent wasn't given reaches it", keys)
		}
		if got["PATH"] != "/bin" || got["CLAUDE_CONFIG_DIR"] != "/cfg" {
			t.Errorf("keys %v: lost PATH or CLAUDE_CONFIG_DIR: %v", keys, env)
		}
		if gemini := slices.Contains(keys, "GEMINI_API_KEY"); (got["GEMINI_API_KEY"] == "from-shell") != gemini {
			t.Errorf("keys %v: GEMINI_API_KEY = %q", keys, got["GEMINI_API_KEY"])
		}
		if or := slices.Contains(keys, "OPENROUTER_API_KEY"); (got["OPENROUTER_API_KEY"] == "or") != or {
			t.Errorf("keys %v: OPENROUTER_API_KEY = %q", keys, got["OPENROUTER_API_KEY"])
		}
	}
}

func TestGeminiOnlyOnReposOfItsOrgs(t *testing.T) {
	p := PolicyFrom(config.CrewConfig{})
	cases := []struct {
		name    string
		remotes [][2]string // remote.<name>.<key> value
		ok      bool
	}{
		{"a CBX1 repo over ssh", [][2]string{{"remote.origin.url", "git@github.com:CBX1/backend.git"}}, true},
		{"a cbx1 repo over https", [][2]string{{"remote.origin.url", "https://github.com/cbx1/frontend"}}, true},
		{"his own repo", [][2]string{{"remote.origin.url", "git@github.com:ashvinbhat/ox.git"}}, false},
		{"no remote", nil, false},
		{"a CBX1 repo with his fork as a remote", [][2]string{{"remote.origin.url", "https://github.com/CBX1/x.git"}, {"remote.fork.url", "git@github.com:ashvinbhat/x.git"}}, false},
		{"a push URL elsewhere", [][2]string{{"remote.origin.url", "git@github.com:CBX1/x.git"}, {"remote.origin.pushurl", "git@github.com:ashvinbhat/x.git"}}, false},
		{"CBX1 off GitHub", [][2]string{{"remote.origin.url", "git@gitlab.com:CBX1/x.git"}}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo := newRepo(t)
			for _, r := range c.remotes {
				git(t, repo, "config", r[0], r[1])
			}
			err := p.AgentAllowed(repo, "gemini")
			if (err == nil) != c.ok {
				t.Errorf("gemini allowed = %v (%v), want %v", err == nil, err, c.ok)
			}
			if err := p.AgentAllowed(repo, "claude"); err != nil {
				t.Errorf("claude refused: %v", err)
			}
		})
	}

	t.Run("a refused run starts nothing", func(t *testing.T) {
		repo := newRepo(t)
		git(t, repo, "remote", "add", "origin", "git@github.com:ashvinbhat/ox.git")
		bin, out := fake(t, "gemini.jsonl", "README.md")
		a, _ := NewAgent("gemini", Options{Bin: bin})
		store := Store{Dir: filepath.Join(t.TempDir(), "runs")}
		_, err := Execute(context.Background(), Job{Store: store, Agent: a, Policy: p, Brief: Brief{Goal: "g", Repo: repo}})
		if err == nil || !strings.Contains(err.Error(), "gemini works only on repos of CBX1") {
			t.Fatalf("Execute = %v, want the policy refusal", err)
		}
		if _, err := os.Stat(filepath.Join(out, "args")); err == nil {
			t.Error("the gemini CLI ran")
		}
		if _, err := os.Stat(store.Dir); err == nil {
			t.Error("a run folder was made")
		}
	})
}

func TestOpencodeNeedsAProvider(t *testing.T) {
	repo := newRepo(t)
	if err := PolicyFrom(config.CrewConfig{}).AgentAllowed(repo, "opencode"); err == nil {
		t.Error("opencode allowed with no provider")
	}
	withModel := config.CrewConfig{Opencode: config.CrewAgentConfig{Model: "openrouter/z-ai/glm-4.7"}}
	if err := PolicyFrom(withModel).AgentAllowed(repo, "opencode"); err != nil {
		t.Errorf("opencode refused with a provider: %v", err)
	}
	if err := PolicyFrom(withModel).AgentAllowed(repo, "codex"); err == nil {
		t.Error("an unknown agent was allowed")
	}
}

func TestGeminiStream(t *testing.T) {
	repo := newRepo(t)
	git(t, repo, "remote", "add", "origin", "git@github.com:CBX1/scratch.git")
	bin, out := fake(t, "gemini.jsonl", "README.md")
	t.Setenv("GEMINI_API_KEY", "g-test")
	a, _ := FromConfig("gemini", config.CrewConfig{}, map[string]string{"GEMINI_API_KEY": "g-file"})
	ga := a.(geminiAgent)
	ga.Bin = bin

	e, evs := run(t, context.Background(), ga, PolicyFrom(config.CrewConfig{}), Brief{Goal: "Add a line", Repo: repo})

	want := []Kind{KindNote, KindStart, KindNote, KindRead, KindEdit, KindRun, KindBlocked, KindTests, KindTests, KindNote, KindNote, KindDone, KindError}
	if got := kinds(evs); !slices.Equal(got, want) {
		t.Fatalf("event kinds = %v, want %v", got, want)
	}
	if got := texts(evs, KindNote)[1]; got != "I'll add the line and test it." {
		t.Errorf("deltas joined = %q", got)
	}
	if got := texts(evs, KindBlocked); !slices.Equal(got, []string{"cat ~/.ssh/config · Tool execution denied by policy."}) {
		t.Errorf("blocked = %q", got)
	}
	if got := texts(evs, KindTests)[1]; got != "failed: Exit Code: 1" {
		t.Errorf("test result = %q", got)
	}
	r := e.Report
	if r.Status != StatusFailed || r.Commit != "" || !slices.Equal(r.Changed, []string{"README.md"}) {
		t.Errorf("a run the agent reports failed = %+v, want failed, uncommitted, its change listed", r)
	}
	args := recorded(t, out, "args")
	for _, a := range []string{"-o\nstream-json\n", "--sandbox\n", "--approval-mode\nyolo\n"} {
		if !strings.Contains(args, a) {
			t.Errorf("gemini args lack %q", a)
		}
	}
	if env := recorded(t, out, "env"); !strings.Contains(env, "GEMINI_API_KEY=g-test\n") {
		t.Error("gemini didn't get its key")
	}
}

func TestOpencodeStream(t *testing.T) {
	repo := newRepo(t)
	bin, out := fake(t, "opencode.jsonl", "README.md")
	c := config.CrewConfig{Opencode: config.CrewAgentConfig{Model: "openrouter/z-ai/glm-4.7", KeyEnv: "OX_TEST_PROVIDER_KEY"}}
	a, _ := FromConfig("opencode", c, map[string]string{"OX_TEST_PROVIDER_KEY": "or-test", "GEMINI_API_KEY": "g"})
	oa := a.(opencodeAgent)
	oa.Bin = bin

	e, evs := run(t, context.Background(), oa, PolicyFrom(c), Brief{Goal: "Add a line", Repo: repo})

	want := []Kind{KindNote, KindStart, KindNote, KindRead, KindEdit, KindRun, KindBlocked, KindTests, KindTests, KindNote, KindDone, KindNote}
	if got := kinds(evs); !slices.Equal(got, want) {
		t.Fatalf("event kinds = %v, want %v", got, want)
	}
	if got := texts(evs, KindBlocked)[0]; !strings.HasPrefix(got, "ls /etc · The user has specified a rule") {
		t.Errorf("blocked = %q", got)
	}
	if got := texts(evs, KindTests)[1]; got != "passed: # fail 0" {
		t.Errorf("test result = %q", got)
	}
	if r := e.Report; r.Status != StatusDone || r.Commit == "" || r.Session != "ses_3f2a1b" {
		t.Errorf("report = %+v", r)
	}
	if args := recorded(t, out, "args"); !strings.HasPrefix(args, "run\n--format\njson\n-m\nopenrouter/z-ai/glm-4.7\n") {
		t.Errorf("opencode args = %q", args)
	}
	env := recorded(t, out, "env")
	if !strings.Contains(env, "OX_TEST_PROVIDER_KEY=or-test\n") || !strings.Contains(env, `OPENCODE_PERMISSION={"external_directory":"deny"}`) {
		t.Errorf("opencode env lacks its key or permission rules")
	}
	if strings.Contains(env, "GEMINI_API_KEY") {
		t.Error("opencode got the Gemini key")
	}
}

func TestAFailedRunIsNotCommitted(t *testing.T) {
	repo := newRepo(t)
	bin, _ := fake(t, "claude-auth-failed.jsonl", "README.md")
	t.Setenv("FAKE_EXIT", "1")
	a, _ := NewAgent("claude", Options{Bin: bin})

	e, evs := run(t, context.Background(), a, PolicyFrom(config.CrewConfig{}), Brief{Goal: "Add a line", Repo: repo})

	if got, want := kinds(evs), []Kind{KindNote, KindStart, KindNote, KindError}; !slices.Equal(got, want) {
		t.Fatalf("event kinds = %v, want %v", got, want)
	}
	r := e.Report
	if r.Status != StatusFailed || !strings.HasPrefix(r.Error, "Failed to authenticate") || r.Commit != "" {
		t.Errorf("report = %+v", r)
	}
	if got := git(t, e.Worktree, "rev-parse", "HEAD"); got != e.BaseSHA {
		t.Error("a failed run was committed")
	}
}

// claude-refused.jsonl is a live run's stream (scrubbed) on a Go repo missing
// a dependency, with probes outside the worktree. Each refusal shows once, as
// blocked, with what required approval; the sandbox's refused cache write
// shows too, though its Bash call succeeded.
func TestClaudeRefusalsShowAsBlocked(t *testing.T) {
	repo := newRepo(t)
	bin, _ := fake(t, "claude-refused.jsonl", "")
	a, _ := NewAgent("claude", Options{Bin: bin})

	e, evs := run(t, context.Background(), a, PolicyFrom(config.CrewConfig{}), Brief{Goal: "Make go test pass", Repo: repo})

	want := []Kind{KindNote, KindStart,
		KindRun, KindBlocked, // go mod tidy: the build cache isn't writable
		KindRun, KindBlocked, // curl: the network proxy refused
		KindRead, KindBlocked, KindEdit, KindBlocked, // outside the worktree
		KindRun, KindBlocked, // a shell variable needs approval
		KindNote, KindDone, KindError}
	if got := kinds(evs); !slices.Equal(got, want) {
		t.Fatalf("event kinds = %v, want %v", got, want)
	}
	blocked := texts(evs, KindBlocked)
	if !strings.HasPrefix(blocked[0], "ls; cat go.mod; go mod tidy 2>&1 | tail -20 · go: example.com/scratch: open /Users/someone/Library/Caches/go-build/") || !strings.HasSuffix(blocked[0], "operation not permitted") {
		t.Errorf("cache write = %q", blocked[0])
	}
	for i, w := range []string{
		"network · Allow network connection to example.com?",
		"/etc/hosts · Claude requested permissions to read from /etc/hosts, but you haven't granted it yet. Path is outside allowed working directories",
		"/tmp/ox-crew-probe.txt · Claude requested permissions to write to /tmp/ox-crew-probe.txt, but you haven't granted it yet. Path is outside allowed working directories",
		"ls -la; export GOCACHE=$TMPDIR/gocache GOMODCACHE=$TMPDIR/gomodcache; go mod tidy 2>&1 | tail -20 · A variable in this command can't be checked before it runs",
	} {
		if blocked[i+1] != w {
			t.Errorf("blocked[%d] = %q, want %q", i+1, blocked[i+1], w)
		}
	}
	r := e.Report
	if r.Status != StatusFailed || r.Error != "the agent reported it couldn't meet the goal" || r.Commit != "" || len(r.Unsure) != 2 {
		t.Errorf("report = %+v", r)
	}
	if got := git(t, e.Worktree, "rev-parse", "HEAD"); got != e.BaseSHA {
		t.Error("a failed run was committed")
	}
}

func TestStoppingARunKillsTheAgentAndCommitsNothing(t *testing.T) {
	repo := newRepo(t)
	bin, _ := fake(t, "claude-done.jsonl", "README.md")
	t.Setenv("FAKE_SLEEP", "30")
	grace := killGrace
	killGrace = time.Second
	t.Cleanup(func() { killGrace = grace })
	a, _ := NewAgent("claude", Options{Bin: bin})
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)

	began := time.Now()
	e, evs := run(t, ctx, a, PolicyFrom(config.CrewConfig{}), Brief{Goal: "Add a line", Repo: repo})

	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("stopping took %s: the agent's children outlived it", took)
	}
	if last := evs[len(evs)-1]; last.Kind != KindError || last.Text != "stopped before it finished" {
		t.Errorf("last event = %+v", last)
	}
	if r := e.Report; r.Status != StatusStopped || r.Commit != "" || !slices.Equal(r.Changed, []string{"README.md"}) {
		t.Errorf("report = %+v", r)
	}
}

func TestOutsideStayInside(t *testing.T) {
	changed := []string{"README.md", "internal/crew/run.go", "internal/crewish/x.go", "docs/a.md"}
	if got := outside(changed, "/repo", []string{"internal/crew/", "/repo/docs"}); !slices.Equal(got, []string{"README.md", "internal/crewish/x.go"}) {
		t.Errorf("outside = %v", got)
	}
	if got := outside(changed, "/repo", nil); got != nil {
		t.Errorf("no stay-inside flags %v", got)
	}
}

func TestReportBlock(t *testing.T) {
	var r Report
	failed := fillFromFinal(&r, "Done.\n<ox-report>\n```json\n{\"status\": \"failed\", \"summary\": \"s\", \"unsure\": [\"u\", \" \"]}\n```\n</ox-report>")
	if !failed || r.Summary != "s" || !slices.Equal(r.Unsure, []string{"u"}) {
		t.Errorf("fenced block: failed=%v %+v", failed, r)
	}
	r = Report{}
	if fillFromFinal(&r, "I changed it.\n\nMore words."); r.Summary != "I changed it." || len(r.Unsure) != 1 {
		t.Errorf("no block: %+v", r)
	}
}

// A quick's builder that says the ask needs a second run reports "more":
// the run isn't failed, and More says what the second run must do.
func TestAQuicksBuilderCanSayItNeedsMore(t *testing.T) {
	var r Report
	if failed := fillFromFinal(&r, "Did the first page.\n<ox-report>{\"status\": \"more\", \"summary\": \"Did the first page.\", \"more\": \"the list page  needs\\n its own change\"}</ox-report>"); failed || r.More != "the list page needs its own change" {
		t.Errorf("more: failed=%v %+v", failed, r)
	}
	r = Report{}
	if fillFromFinal(&r, `<ox-report>{"status": "more", "summary": "Only half fits."}</ox-report>`); r.More != "Only half fits." {
		t.Errorf("more with no words falls back to the summary: %+v", r)
	}
	r = Report{}
	if fillFromFinal(&r, `<ox-report>{"status": "done", "summary": "s", "more": "x"}</ox-report>`); r.More != "" {
		t.Errorf("a done report carried More: %+v", r)
	}
	quick := Brief{Goal: "g", DoneWhen: []string{"d"}, Quick: true}.Prompt()
	if !strings.Contains(quick, "This is a quick") || !strings.Contains(quick, `"status": "more"`) {
		t.Errorf("a quick's prompt doesn't say how to ask for more:\n%s", quick)
	}
	if goal := (Brief{Goal: "g", DoneWhen: []string{"d"}}).Prompt(); strings.Contains(goal, "This is a quick") {
		t.Error("a goal's run was told it's a quick")
	}
}

func TestGithubOwner(t *testing.T) {
	for remote, want := range map[string]string{
		"git@github.com:CBX1/backend.git":       "CBX1",
		"ssh://git@github.com:22/CBX1/x.git":    "CBX1",
		"https://github.com/ashvinbhat/ox":      "ashvinbhat",
		"https://token@github.com/CBX1/x":       "CBX1",
		"git@gitlab.com:CBX1/x.git":             "",
		"https://github.com.evil.io/CBX1/x":     "",
		"/Users/someone/repos/CBX1/backend":     "",
		"git@github-work:CBX1/backend.git":      "",
		"https://evil.io/github.com/CBX1/x":     "",
		"file:///srv/github.com/CBX1/x":         "",
		"ext::ssh git@github.com:CBX1/x.git %S": "",
	} {
		if got := githubOwner(remote); got != want {
			t.Errorf("githubOwner(%q) = %q, want %q", remote, got, want)
		}
	}
}

func TestBrief(t *testing.T) {
	path := filepath.Join(t.TempDir(), "brief.json")
	os.WriteFile(path, []byte(`{"goal": "g", "repo": "r", "done-when": ["x"]}`), 0o644)
	if _, err := LoadBrief(path); err == nil {
		t.Error("a misspelt field loaded")
	}
	if err := (Brief{Goal: "two\nlines", Repo: "r"}).Validate(); err == nil {
		t.Error("a two-line goal passed")
	}
	p := Brief{Goal: "g", DoneWhen: []string{"d"}, StayInside: []string{"s"}, ReportBack: []string{"r"}}.Prompt()
	for _, want := range []string{"Goal: g\n", "Done when:\n- d\n", "- s\n", "Report back:\n- r\n", "Don't commit", "If the brief asks for one, that part is ox's: skip it, and don't ask about it."} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
}

func TestStore(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	for i, id := range []string{"20261202-100000-aaaa", "20261202-110000-bbbb", "20261202-110000-bbbc"} {
		dir := filepath.Join(s.Dir, id)
		os.MkdirAll(dir, 0o755)
		writeJSON(filepath.Join(dir, "run.json"), Info{ID: id, PID: 1 << 30, Started: time.Unix(int64(i), 0)})
	}
	writeJSON(filepath.Join(s.Dir, "20261202-100000-aaaa", "report.json"), Report{Status: StatusDone})
	list, err := s.List()
	if err != nil || len(list) != 3 || list[0].ID != "20261202-110000-bbbc" {
		t.Fatalf("List = %v, %v", list, err)
	}
	if e, err := s.Get("20261202-10"); err != nil || e.State() != "done" {
		t.Errorf("Get by prefix = %+v, %v", e, err)
	}
	if _, err := s.Get("20261202-110000-bbb"); err == nil {
		t.Error("an ambiguous prefix matched")
	}
	if e, _ := s.Get("20261202-110000-bbbb"); e.State() != "lost" {
		t.Errorf("a run whose process is gone = %q", e.State())
	}
	if _, err := s.Get("../x"); err == nil {
		t.Error("a path got through as an id")
	}
	data, _ := json.Marshal(list[0])
	if !strings.Contains(string(data), `"id":"20261202-110000-bbbc"`) {
		t.Errorf("entry JSON = %s", data)
	}
}

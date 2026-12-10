package drover

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// jsonLine is a transcript line as Claude Code writes it.
func jsonLine(t *testing.T, v map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func useLine(t *testing.T, id, tool string, input map[string]any) []byte {
	return jsonLine(t, map[string]any{"type": "assistant", "uuid": "u-" + id, "cwd": "/repo", "message": map[string]any{"role": "assistant",
		"content": []any{map[string]any{"type": "tool_use", "id": id, "name": tool, "input": input}}}})
}

func resultLine(t *testing.T, id, out string, isErr bool, extra map[string]any) []byte {
	v := map[string]any{"type": "user", "uuid": "r-" + id, "message": map[string]any{"role": "user",
		"content": []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": out, "is_error": isErr}}}}
	for k, x := range extra {
		v[k] = x
	}
	return jsonLine(t, v)
}

// A step opened from the transcript is the call whole: its tool, input,
// output, Claude Code's own diff with line numbers, why it ran, and the
// two lines it came from. Other calls' lines, and an id that only starts
// the same, are left alone.
func TestStepReadsTheCallWholeFromTheTranscript(t *testing.T) {
	edit := useLine(t, "toolu_1", "Edit", map[string]any{"file_path": "/repo/main.go", "old_string": "a := 1", "new_string": "a := 2"})
	result := resultLine(t, "toolu_1", "The file /repo/main.go has been updated.", false, map[string]any{
		"toolUseResult": map[string]any{"filePath": "/repo/main.go", "structuredPatch": []any{map[string]any{
			"oldStart": 4, "oldLines": 3, "newStart": 4, "newLines": 3, "lines": []string{" func main() {", "-\ta := 1", "+\ta := 2", " }"}}}},
		"permissionDecision": map[string]any{"decision": "accept", "source": "config", "reasonType": "rule", "ruleSource": "cliArg"},
	})
	other := useLine(t, "toolu_10", "Bash", map[string]any{"command": "echo", "description": "toolu_1"})
	var file []byte
	for _, l := range [][]byte{other, edit, resultLine(t, "toolu_10", "toolu_1", false, nil), result} {
		file = append(append(file, l...), '\n')
	}
	path := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(path, file, 0o600); err != nil {
		t.Fatal(err)
	}
	use, res, err := FindCallIn(path, "toolu_1")
	if err != nil || string(use) != string(edit) || string(res) != string(result) {
		t.Fatalf("FindCall = %s / %s, %v", use, res, err)
	}
	d, ok := TranscriptStep(path, "toolu_1", NewGuard(t.TempDir(), t.TempDir(), "/repo"))
	if !ok {
		t.Fatal("no step")
	}
	if d.Tool != "Edit" || d.File != "main.go" || !d.Done || d.IsError || d.RawFrom != FromTranscript || len(d.Raw) != 2 {
		t.Errorf("step = %+v", d)
	}
	want := []DiffLine{{"hunk", "@@ -4,3 +4,3 @@"}, {"ctx", "func main() {"}, {"del", "\ta := 1"}, {"add", "\ta := 2"}, {"ctx", "}"}}
	if len(d.Diff) != len(want) {
		t.Fatalf("diff = %+v", d.Diff)
	}
	for i := range want {
		if d.Diff[i] != want[i] {
			t.Errorf("diff line %d = %+v, want %+v", i, d.Diff[i], want[i])
		}
	}
	if d.Why != "An allow rule from the command line that started it let it run." {
		t.Errorf("why = %q", d.Why)
	}
	if !strings.Contains(d.Input, `"new_string": "a := 2"`) || d.Output != "The file /repo/main.go has been updated." {
		t.Errorf("input %q, output %q", d.Input, d.Output)
	}
	if _, ok := TranscriptStep(path, "toolu_2", Guard{}); ok {
		t.Error("a call the transcript doesn't hold opened")
	}
}

// A step's lines are its own: the transcript's api-request-blob lines
// (whole messages, every result of a parallel batch in one) are never a
// call's, even ahead of its real lines, and a line holding other calls
// is cut to this one's block. Another call's output never shows in Raw.
func TestAStepsRawCarriesOnlyItsOwnCall(t *testing.T) {
	blob := func(role string, blocks ...any) []byte {
		return jsonLine(t, map[string]any{"type": "api-request-blob", "hash": "h-" + role, "message": map[string]any{"role": role, "content": blocks}})
	}
	readA := map[string]any{"type": "tool_use", "id": "toolu_a", "name": "Read", "input": map[string]any{"file_path": "/repo/main.go"}}
	readB := map[string]any{"type": "tool_use", "id": "toolu_b", "name": "Read", "input": map[string]any{"file_path": "/repo/notes.txt"}}
	outA := map[string]any{"type": "tool_result", "tool_use_id": "toolu_a", "content": "package main"}
	outB := map[string]any{"type": "tool_result", "tool_use_id": "toolu_b", "content": "pin 4417 for the vault"}
	use, res := useLine(t, "toolu_a", "Read", map[string]any{"file_path": "/repo/main.go"}), resultLine(t, "toolu_a", "package main", false, nil)
	u, r, err := FindCallIn(writeLines(t, blob("assistant", readA, readB), blob("user", outA, outB), use, res), "toolu_a")
	if err != nil || string(u) != string(use) || string(r) != string(res) {
		t.Fatalf("FindCall took a blob line: %s / %s, %v", u, r, err)
	}
	both := jsonLine(t, map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": []any{outA, outB}}})
	d := FromLines(use, both, "toolu_a")
	raw := strings.Join(d.Raw, "\n")
	if d.Output != "package main" || len(d.Raw) != 2 || strings.Contains(raw, "4417") || !strings.Contains(raw, "package main") {
		t.Errorf("output %q, raw %s", d.Output, raw)
	}
	if _, ok := TranscriptStep(writeLines(t, blob("assistant", readB), blob("user", outB)), "toolu_b", Guard{}); ok {
		t.Error("a call only a blob line holds opened")
	}
}

func writeLines(t *testing.T, lines ...[]byte) string {
	t.Helper()
	var file []byte
	for _, l := range lines {
		file = append(append(file, l...), '\n')
	}
	path := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(path, file, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// Without Claude Code's own patch, an edit's diff comes from its input:
// the old text out and the new in, each pair of a MultiEdit, or a whole
// file written. A long output is cut at stepMax and says by how much.
func TestStepDiffFromTheInput(t *testing.T) {
	for name, c := range map[string]struct {
		tool string
		in   map[string]any
		want []DiffLine
	}{
		"edit":  {"Edit", map[string]any{"file_path": "x", "old_string": "a\nb", "new_string": "c"}, []DiffLine{{"hunk", "@@"}, {"del", "a"}, {"del", "b"}, {"add", "c"}}},
		"multi": {"MultiEdit", map[string]any{"file_path": "x", "edits": []any{map[string]any{"old_string": "a", "new_string": "b"}, map[string]any{"old_string": "c", "new_string": "d"}}}, []DiffLine{{"hunk", "@@"}, {"del", "a"}, {"add", "b"}, {"hunk", "@@"}, {"del", "c"}, {"add", "d"}}},
		"write": {"Write", map[string]any{"file_path": "x", "content": "one\ntwo\n"}, []DiffLine{{"hunk", "@@ the whole file @@"}, {"add", "one"}, {"add", "two"}}},
		"read":  {"Read", map[string]any{"file_path": "x"}, nil},
	} {
		d := FromLines(useLine(t, "t", c.tool, c.in), nil, "t")
		if len(d.Diff) != len(c.want) {
			t.Errorf("%s: diff = %+v", name, d.Diff)
			continue
		}
		for i := range c.want {
			if d.Diff[i] != c.want[i] {
				t.Errorf("%s: line %d = %+v, want %+v", name, i, d.Diff[i], c.want[i])
			}
		}
		if d.Done {
			t.Errorf("%s: done with no result line", name)
		}
	}
	long := strings.Repeat("x", stepMax+10)
	d := FromLines(useLine(t, "t", "Bash", map[string]any{"command": "yes"}), resultLine(t, "t", long, false, nil), "t")
	if len(d.Output) != stepMax || d.Cut != 10 || d.Command != "yes" {
		t.Errorf("output %d bytes, cut %d, command %q", len(d.Output), d.Cut, d.Command)
	}
}

// Why a call ran, as Claude Code recorded it, in his words.
func TestStepSaysWhyItRan(t *testing.T) {
	for _, c := range []struct {
		d    permitRecord
		want string
	}{
		{permitRecord{Decision: "accept", Source: "config", ReasonType: "mode"}, "The session's permission mode let it run."},
		{permitRecord{Decision: "accept", Source: "config", ReasonType: "classifier"}, "Auto mode's check let it run."},
		{permitRecord{Decision: "accept", Source: "config", ReasonType: "rule", RuleSource: "userSettings"}, "An allow rule from your user settings let it run."},
		{permitRecord{Decision: "accept", Source: "user_temporary", Scope: "once"}, "You allowed it once."},
		{permitRecord{Decision: "reject", Source: "hook", ReasonType: "hook"}, "A hook refused it."},
		{permitRecord{Decision: "reject", Source: "config", ReasonType: "classifier", Category: "git_destructive"}, "Auto mode's check refused it: git destructive."},
		{permitRecord{Decision: "reject", Source: "config", ReasonType: "safetyCheck", Breaker: "dangerousRemoval"}, "Claude Code's safety check refused it: dangerousRemoval."},
		{permitRecord{Decision: "maybe"}, ""},
	} {
		if got := c.d.words(); got != c.want {
			t.Errorf("%+v = %q, want %q", c.d, got, c.want)
		}
	}
}

// A chat's call opens from the chat's log, whole from Claude's transcript
// of its session, and says what ox decided: a read it proved, a card he
// answered, a secret it refused. ox's own bookkeeping tools don't open.
func TestChatStepTakesOxsVerdictAndTheWholeOutput(t *testing.T) {
	home := t.TempDir()
	projects := t.TempDir()
	m := &Manager{cfg: Config{Store: NewStore(t.TempDir()), Home: home, Dir: t.TempDir(), Projects: projects}}
	meta, err := m.cfg.Store.Create("x", nil, "", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	whole := strings.Repeat("line\n", 2000)
	evs := []Event{
		{Kind: KindTool, Tool: "Bash", ID: "toolu_a", Input: json.RawMessage(`{"command":"ox now"}`)},
		{Kind: KindLooked, Text: "toolu_a"},
		{Kind: KindResult, ID: "toolu_a", Text: clipBytes(whole, resultMax)},
		{Kind: KindTool, Tool: "Bash", ID: "toolu_b", Input: json.RawMessage(`{"command":"yoke ready"}`)},
		{Kind: KindPermit, ID: "c1", Text: "toolu_b", Tool: "Bash"},
		{Kind: KindDecided, ID: "c1", Decision: Allow},
		{Kind: KindResult, ID: "toolu_b", Text: "3 ready"},
		{Kind: KindTool, Tool: "Read", ID: "toolu_c", Input: json.RawMessage(`{"file_path":"/x/.env"}`)},
		{Kind: KindResult, ID: "toolu_c", Text: secretRefusal + "it reads /x/.env, which is on the secret deny list.", IsError: true},
		{Kind: KindTool, Tool: "mcp__ox__save_memory", ID: "toolu_d", Input: json.RawMessage(`{"name":"m"}`)},
	}
	proj := filepath.Join(projects, "-chat")
	_ = os.MkdirAll(proj, 0o700)
	tr := append(append(useLine(t, "toolu_a", "Bash", map[string]any{"command": "ox now"}), '\n'), append(resultLine(t, "toolu_a", whole, false, nil), '\n')...)
	if err := os.WriteFile(filepath.Join(proj, meta.Session+".jsonl"), tr, 0o600); err != nil {
		t.Fatal(err)
	}
	d, ok := m.Step(meta, evs, meta.Session, "toolu_a")
	if !ok || d.Output != whole || d.RawFrom != FromTranscript || d.Why != "ox checked it only reads, so it ran without a card." || d.Command != "ox now" {
		t.Errorf("a proven read = %v %q… %q %q", ok, clipRunes(d.Output, 20), d.RawFrom, d.Why)
	}
	d, ok = m.Step(meta, evs, meta.Session, "toolu_b")
	if !ok || d.Output != "3 ready" || d.RawFrom != FromChatLog || d.Why != "You allowed it on its card." || len(d.Raw) != 2 {
		t.Errorf("a card he allowed = %v %+v", ok, d)
	}
	d, ok = m.Step(meta, evs, meta.Session, "toolu_c")
	if !ok || d.Hidden == "" || d.Output != "" {
		t.Errorf("a refused secret read = %v %+v", ok, d)
	}
	if _, ok := m.Step(meta, evs, meta.Session, "toolu_d"); ok {
		t.Error("ox's own save_memory call opened as a step")
	}
	if _, ok := m.Step(meta, evs, meta.Session, "toolu_z"); ok {
		t.Error("a call the chat never made opened")
	}
}

// secretValue is what a secret file holds in these tests: no step may
// ever show it.
const secretValue = "SECRET-VALUE-4417"

// No opened step ever shows a secret. A call that touches a file on the
// secret deny list shows only its tool and that it's hidden: whatever
// tool made it, however the command reaches the file, and whatever came
// back. Text shaped like a secret is masked in every step that does show.
func TestAStepNeverShowsASecret(t *testing.T) {
	home := t.TempDir()
	ox := filepath.Join(home, ".ox")
	repo := filepath.Join(home, "repo")
	for _, dir := range []string{ox, filepath.Join(repo, "config"), filepath.Join(home, ".ssh")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{filepath.Join(repo, ".env"), filepath.Join(ox, "secrets.env")} {
		if err := os.WriteFile(f, []byte("TOKEN="+secretValue), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	g := NewGuard(home, ox, repo)
	for name, c := range map[string]struct {
		tool string
		in   map[string]any
	}{
		"read ox's secrets":         {"Read", map[string]any{"file_path": filepath.Join(ox, "secrets.env")}},
		"read a .env by ~":          {"Read", map[string]any{"file_path": "~/repo/.env"}},
		"read a relative .env":      {"Read", map[string]any{"file_path": ".env"}},
		"cat a .env":                {"Bash", map[string]any{"command": "cat .env"}},
		"cd then cat a key":         {"Bash", map[string]any{"command": "cd ~/.ssh && cat id_rsa"}},
		"source ox's secrets":       {"Bash", map[string]any{"command": "source $HOME/.ox/secrets.env && env"}},
		"a script reads it":         {"Bash", map[string]any{"command": `python3 -c "print(open('.env').read())"`}},
		"grep -r over a folder":     {"Bash", map[string]any{"command": "grep -r TOKEN ."}},
		"edit a .env":               {"Edit", map[string]any{"file_path": "config/.env.production", "old_string": "x", "new_string": secretValue}},
		"write aws credentials":     {"Write", map[string]any{"file_path": "~/.aws/credentials", "content": secretValue}},
		"an MCP tool reads a key":   {"mcp__fs__read_file", map[string]any{"path": "~/.ssh/id_ed25519"}},
		"grep a token file by glob": {"Grep", map[string]any{"pattern": "TOKEN", "glob": "**/*token.json"}},
	} {
		use := useLine(t, "t", c.tool, c.in)
		res := resultLine(t, "t", "TOKEN="+secretValue, false, map[string]any{"toolUseResult": map[string]any{"stdout": secretValue}})
		d := FromLines(use, res, "t")
		g.Keep(&d)
		all, _ := json.Marshal(d)
		if d.Hidden == "" || strings.Contains(string(all), secretValue) || d.Input != "" || d.Output != "" || len(d.Raw) != 0 || len(d.Diff) != 0 {
			t.Errorf("%s: the step shows:\n%s", name, all)
		}
	}
	// A run's event from another CLI is held to the same rule.
	d := EventDetail("read", filepath.Join(ox, "secrets.env"), []byte(`{"item":{"output":"`+secretValue+`"}}`))
	g.Keep(&d)
	if all, _ := json.Marshal(d); d.Hidden == "" || strings.Contains(string(all), secretValue) {
		t.Errorf("another CLI's read of ox's secrets shows:\n%s", all)
	}
	// What looks like a secret is masked wherever a step shows.
	token := "ghp_" + strings.Repeat("A1b2", 9)
	d = FromLines(useLine(t, "t", "Bash", map[string]any{"command": "GH_TOKEN=" + token + " go test ./..."}),
		resultLine(t, "t", "using "+token+"\nAKIAABCDEFGHIJKLMNOP", false, nil), "t")
	g.Keep(&d)
	all, _ := json.Marshal(d)
	if d.Hidden != "" || strings.Contains(string(all), token) || strings.Contains(string(all), "AKIAABCDEFGHIJKLMNOP") || !strings.Contains(d.Output, secretMask) {
		t.Errorf("a secret's shape shows:\n%s", all)
	}
	// And a step with no secret in it shows whole.
	d = FromLines(useLine(t, "t", "Read", map[string]any{"file_path": "README.md"}), resultLine(t, "t", "# ox", false, nil), "t")
	g.Keep(&d)
	if d.Hidden != "" || d.Output != "# ox" || len(d.Raw) != 2 {
		t.Errorf("a plain read = %+v", d)
	}
	// The fold line a page draws masks it too.
	if got := detail(json.RawMessage(`{"command":"export GH_TOKEN=` + token + `"}`)); strings.Contains(got, token) {
		t.Errorf("the fold line shows %q", got)
	}
}

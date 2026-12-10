package web

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/crew"
	"github.com/ashvinbhat/ox/internal/drover"
)

// secret is what a secret file holds in these tests: no page and no step
// may ever show it.
const secret = "SECRET-VALUE-9931"

const runSession = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"

func jsonl(t *testing.T, vs ...map[string]any) []byte {
	t.Helper()
	var out []byte
	for _, v := range vs {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		out = append(append(out, b...), '\n')
	}
	return out
}

func use(id, tool string, input map[string]any) map[string]any {
	return map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant",
		"content": []any{map[string]any{"type": "tool_use", "id": id, "name": tool, "input": input}}}}
}

func result(id, out string, extra map[string]any) map[string]any {
	v := map[string]any{"type": "user", "message": map[string]any{"role": "user",
		"content": []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": out}}}}
	for k, x := range extra {
		v[k] = x
	}
	return v
}

func raw(t *testing.T, v map[string]any) json.RawMessage {
	return json.RawMessage(strings.TrimSpace(string(jsonl(t, v))))
}

// seedRun writes a Claude crew run, r1, under ox's home: its events with
// the stream lines they came from, the session's transcript (full output,
// a diff, a secret read) and its stream (a call the transcript lacks).
func seedRun(t *testing.T, oxHome, projects, home string) {
	t.Helper()
	dir := filepath.Join(oxHome, "runs", "r1")
	wt := filepath.Join(dir, "worktree")
	if err := os.MkdirAll(wt, 0o700); err != nil {
		t.Fatal(err)
	}
	info, _ := json.Marshal(crew.Info{ID: "r1", Agent: "claude", Worktree: wt, Started: time.Now()})
	if err := os.WriteFile(filepath.Join(dir, "run.json"), info, 0o600); err != nil {
		t.Fatal(err)
	}
	read := map[string]any{"file_path": filepath.Join(home, ".ox", "secrets.env")}
	edit := map[string]any{"file_path": filepath.Join(wt, "main.go"), "old_string": "a := 1", "new_string": "a := 2"}
	at := time.Now()
	evs := []crew.Event{
		{Time: at, Kind: crew.KindNote, Text: "worktree on crew/r1"},
		{Time: at, Kind: crew.KindStart, Text: "claude", Raw: raw(t, map[string]any{"type": "system", "subtype": "init", "session_id": runSession})},
		{Time: at, Kind: crew.KindTests, Text: "go test ./...", Raw: raw(t, use("toolu_r1", "Bash", map[string]any{"command": "go test ./..."}))},
		{Time: at, Kind: crew.KindTests, Text: "passed: ok", Raw: raw(t, result("toolu_r1", "ok CLIPPED", nil))},
		{Time: at, Kind: crew.KindRead, Text: "~/.ox/secrets.env", Raw: raw(t, use("toolu_r2", "Read", read))},
		{Time: at, Kind: crew.KindEdit, Text: "main.go", Raw: raw(t, use("toolu_r3", "Edit", edit))},
		{Time: at, Kind: crew.KindRun, Text: "cat notes.txt", Raw: raw(t, use("toolu_r4", "Bash", map[string]any{"command": "cat notes.txt"}))},
		{Time: at, Kind: crew.KindRead, Text: ".env", Raw: raw(t, use("toolu_r5", "Read", map[string]any{"file_path": filepath.Join(wt, ".env")}))},
	}
	var log []byte
	for _, ev := range evs {
		b, _ := json.Marshal(ev)
		log = append(append(log, b...), '\n')
	}
	if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), log, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stream.jsonl"), jsonl(t, result("toolu_r4", "STREAM-OUTPUT", nil), result("toolu_r5", "TOKEN="+secret, nil)), 0o600); err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(projects, "-runs-r1-worktree")
	_ = os.MkdirAll(proj, 0o700)
	tr := jsonl(t,
		use("toolu_r1", "Bash", map[string]any{"command": "go test ./..."}),
		result("toolu_r1", "ok FULL-OUTPUT", map[string]any{"permissionDecision": map[string]any{"decision": "accept", "source": "config", "reasonType": "rule", "ruleSource": "cliArg"}}),
		use("toolu_r2", "Read", read),
		result("toolu_r2", "TOKEN="+secret, nil),
		use("toolu_r3", "Edit", edit),
		result("toolu_r3", "updated", map[string]any{"toolUseResult": map[string]any{"structuredPatch": []any{map[string]any{
			"oldStart": 3, "oldLines": 1, "newStart": 3, "newLines": 1, "lines": []string{"-a := 1", "+a := 2"}}}}}),
	)
	if err := os.WriteFile(filepath.Join(proj, runSession+".jsonl"), tr, 0o600); err != nil {
		t.Fatal(err)
	}
}

// runRig serves r1, a crew run with its transcript, beside the desktop
// rig's threads.
func runRig(t *testing.T) (*desktopRig, *chatServer, string) {
	t.Helper()
	d := newDesktopRig(t)
	in := d.inputs()
	in.Crew = []CrewRun{{ID: "r1", Goal: "Fix the journal", Agent: "claude", State: "done", Started: time.Now().Add(-time.Hour)}}
	home := t.TempDir()
	c := d.serverWith(in, func(s *Server) { s.Home = home })
	seedRun(t, c.s.OxHome, d.src.Projects, home)
	return d, c, home
}

// A run's page lists what its agent did, each step opening: a Claude
// call whole from the session's transcript, with why it ran and its diff;
// a call the transcript lacks, from the run's own lines; ox's own notes
// as plain lines.
func TestARunsStepsOpen(t *testing.T) {
	_, c, _ := runRig(t)
	h := c.s.Handler()
	page := get(t, h, "/runs/r1").Body.String()
	for _, want := range []string{`<details class="fold" id="run-steps">`, "What it did · 8 steps", `data-step="/runs/r1/steps/2"`, `<b>Tests</b>`} {
		if !strings.Contains(page, want) {
			t.Errorf("the run's page is missing %s", want)
		}
	}
	if strings.Contains(page, `data-step="/runs/r1/steps/0"`) || strings.Contains(page, "FULL-OUTPUT") {
		t.Error("ox's own note opens, or a step's output rides on the page")
	}
	for path, wants := range map[string][]string{
		"/runs/r1/steps/2": {"go test ./...", "ok FULL-OUTPUT", "An allow rule from the command line that started it let it run.", "from Claude&#39;s transcript"},
		"/runs/r1/steps/3": {"ok FULL-OUTPUT"},
		"/runs/r1/steps/5": {`<span class="d-del">-a := 1</span>`, `<span class="d-add">+a := 2</span>`, "@@ -3,1 &#43;3,1 @@"},
		"/runs/r1/steps/6": {"cat notes.txt", "STREAM-OUTPUT", "from the run&#39;s stream"},
		"/runs/r1/steps/1": {runSession},
	} {
		rec := get(t, h, path)
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s = %d %s", path, rec.Code, rec.Body)
			continue
		}
		for _, want := range wants {
			if !strings.Contains(rec.Body.String(), want) {
				t.Errorf("%s is missing %s:\n%s", path, want, rec.Body)
			}
		}
	}
	for _, path := range []string{"/runs/r1/steps/0", "/runs/r1/steps/99", "/runs/r1/steps/-1", "/runs/nope/steps/1"} {
		if rec := get(t, h, path); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, rec.Code)
		}
	}
}

// A thread's steps open from its transcript: the command and its whole
// output, an edit's diff. The page itself carries only the folded lines.
func TestAThreadsStepsOpen(t *testing.T) {
	d := newDesktopRig(t)
	c := d.server()
	h := c.s.Handler()
	page := get(t, h, "/thread/local_t1").Body.String()
	if !strings.Contains(page, `data-step="/thread/local_t1/steps/t1"`) || !strings.Contains(page, `src="/static/steps.js"`) {
		t.Fatal("the thread's steps don't open")
	}
	if strings.Contains(page, "TOOL-RESULT-OUTPUT") || strings.Contains(page, `/steps/t2"`) {
		t.Error("an output rides on the page, or the task list's call opens")
	}
	for path, want := range map[string]string{
		"/thread/local_t1/steps/t1": "TOOL-RESULT-OUTPUT",
		"/thread/local_t1/steps/t3": `class="d-add"`,
	} {
		rec := get(t, h, path)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("GET %s = %d, missing %s:\n%s", path, rec.Code, want, rec.Body)
		}
	}
	for _, path := range []string{"/thread/local_t1/steps/nope", "/thread/local_nope/steps/t1", "/thread/local_t1/steps/a%2Fb"} {
		if rec := get(t, h, path); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, rec.Code)
		}
	}
}

// A chat's calls open from the chat's log: each call is a fold on the
// page, and opens to what ran, what came back and what ox decided.
func TestAChatsStepsOpen(t *testing.T) {
	c := newChatServer(t, fixture())
	meta, err := c.s.Chats.Store().Create("Steps", nil, "", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.s.Chats.Store().Append(meta.ID,
		drover.Event{Kind: drover.KindYou, Text: "what's waiting?"},
		drover.Event{Kind: drover.KindTool, Tool: "Bash", ID: "toolu_1", Input: json.RawMessage(`{"command":"ox asks"}`)},
		drover.Event{Kind: drover.KindLooked, Text: "toolu_1"},
		drover.Event{Kind: drover.KindResult, ID: "toolu_1", Text: "1 card waits"},
		drover.Event{Kind: drover.KindDrover, Text: "One card."},
		drover.Event{Kind: drover.KindEnd, Text: "done"},
	); err != nil {
		t.Fatal(err)
	}
	h := c.s.Handler()
	page := get(t, h, "/chats/"+meta.ID).Body.String()
	url := "/chats/" + meta.ID + "/steps/toolu_1"
	if !strings.Contains(page, `data-step="`+url+`"`) || strings.Contains(page, "1 card waits") {
		t.Fatalf("the call doesn't open, or its output rides on the page:\n%s", page)
	}
	rec := get(t, h, url)
	for _, want := range []string{"ox asks", "1 card waits", "ox checked it only reads, so it ran without a card.", "from ox&#39;s log of the chat", `data-copy`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("the step is missing %s:\n%s", want, rec.Body)
		}
	}
	if rec := get(t, h, "/chats/"+meta.ID+"/steps/toolu_9"); rec.Code != http.StatusNotFound {
		t.Errorf("a call the chat never made = %d", rec.Code)
	}
}

// No page and no step ever shows a secret: a read of ox's secrets.env or a
// .env in a run (from its transcript or its own stream), a thread or a
// chat opens to "hidden" and nothing of the file, and a token on a call's
// line is masked on the page and in the step.
func TestNoStepShowsASecret(t *testing.T) {
	d, c, home := runRig(t)
	h := c.s.Handler()
	token := "ghp_" + strings.Repeat("Z9y8", 9)
	// A thread read the secrets file and printed a token.
	f, err := os.OpenFile(d.parent, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write(jsonl(t,
		map[string]any{"type": "user", "uuid": "u-s", "message": map[string]any{"role": "user", "content": "show me the env"}},
		use("toolu_s1", "Read", map[string]any{"file_path": filepath.Join(home, ".ox", "secrets.env")}),
		result("toolu_s1", "TOKEN="+secret, nil),
		use("toolu_s2", "Bash", map[string]any{"command": "echo " + token}),
		result("toolu_s2", token, nil),
	))
	f.Close()
	// A chat whose read of a .env came back.
	meta, err := c.s.Chats.Store().Create("Env", nil, "", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.s.Chats.Store().Append(meta.ID,
		drover.Event{Kind: drover.KindYou, Text: "read it"},
		drover.Event{Kind: drover.KindTool, Tool: "Bash", ID: "toolu_c1", Input: json.RawMessage(`{"command":"cat ~/.ox/secrets.env"}`)},
		drover.Event{Kind: drover.KindResult, ID: "toolu_c1", Text: "TOKEN=" + secret},
		drover.Event{Kind: drover.KindEnd, Text: "done"},
	); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/runs/r1/steps/4", "/runs/r1/steps/7", "/thread/local_t1/steps/toolu_s1", "/chats/" + meta.ID + "/steps/toolu_c1"} {
		rec := get(t, h, path)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, "ox doesn't show this step") || strings.Contains(body, secret) {
			t.Errorf("GET %s = %d:\n%s", path, rec.Code, body)
		}
	}
	for _, path := range []string{"/thread/local_t1?all=1", "/thread/local_t1/steps/toolu_s2", "/runs/r1", "/chats/" + meta.ID} {
		body := get(t, h, path).Body.String()
		if strings.Contains(body, token) || strings.Contains(body, secret) {
			t.Errorf("%s shows a secret", path)
		}
	}
}

package drover

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// bashMatch is Claude's Bash rule match as its docs and live runs show it:
// * matches any text, spaces included; a trailing " *" that's the rule's
// only wildcard also matches the bare command; a rule with no * matches the
// command exactly. Matching is on the command's text: quotes aren't undone.
func bashMatch(rule, cmd string) bool {
	pat, ok := strings.CutPrefix(rule, "Bash(")
	if !ok {
		return false
	}
	pat = strings.TrimSuffix(pat, ")")
	if strings.Count(pat, "*") == 1 && strings.HasSuffix(pat, " *") && cmd == strings.TrimSuffix(pat, " *") {
		return true
	}
	re := "^" + strings.ReplaceAll(regexp.QuoteMeta(pat), `\*`, ".*") + "$"
	return regexp.MustCompile(re).MatchString(cmd)
}

func anyMatch(rules []string, cmd string) bool {
	return slices.ContainsFunc(rules, func(r string) bool { return bashMatch(r, cmd) })
}

func TestReadsRunWithoutACard(t *testing.T) {
	allow, ask, _ := Rules()
	for _, cmd := range []string{
		"ox now", "ox now --json", "ox asks", "ox asks --json", "ox asks --offline",
		"ox journal", "ox journal --days 7", "ox journal --days 7 --track ox", "ox journal status",
		"ox reviews", "ox reviews --json --all", "ox version", "ox memory recall drover settings",
		"yoke ready", "yoke ready --tag work", "yoke show 42", "yoke list --tag finding --json", "yoke context CB-1",
		"gh pr view 61 --repo ashvinbhat/ox", "gh pr list --author @me", "gh pr checks 61", "gh pr diff 61",
		"gh issue view 3", "gh run view 123 --log", "gh run list --limit 5",
	} {
		if !anyMatch(allow, cmd) {
			t.Errorf("%q isn't allowed", cmd)
		}
		if anyMatch(ask, cmd) {
			t.Errorf("%q, a read, shows a card", cmd)
		}
	}
}

// writes are the commands under an allowed command that change something,
// written the ways Drover or a page it read might write them.
var writeCmds = []string{
	"ox asks drop a1", "ox asks snooze a1", "ox asks refresh", "ox asks drop a1 --reason dup",
	"ox asks -v drop a1", "ox asks --verbose snooze a1",
	"ox journal add --decided x --over y --why z", "ox journal --track ox add --decided x",
	"ox journal -v own-it --grade match", "ox journal recap --solid x",
	"ox now --brief --mention",
	"git log -1 --output=/tmp/x", "git diff --output=/tmp/x", "git show HEAD --output=/tmp/x",
}

func TestEveryWriteAsks(t *testing.T) {
	allow, ask, _ := Rules()
	for _, cmd := range writeCmds {
		if !anyMatch(ask, cmd) {
			t.Errorf("%q doesn't always ask", cmd)
		}
		if anyMatch(allow, cmd) {
			t.Errorf("%q, a write, is allowed", cmd)
		}
	}
}

// A write in quotes gets past an ask rule, which matches text, so no allow
// rule may cover it either: it shows a card because nothing allows it.
func TestNoWriteIsAllowedBehindQuotes(t *testing.T) {
	allow, _, _ := Rules()
	for _, cmd := range []string{
		`ox asks dr""op a1`, `ox asks --json sn''ooze a1`, `ox asks d\rop a1`,
		`ox journal a""dd --decided x`, `ox journal --json a""dd --decided x`,
		`ox now --brief --men""tion`, `ox now --json --brief --mention`,
	} {
		if anyMatch(allow, cmd) {
			t.Errorf("%q could run a write with no card", cmd)
		}
	}
}

func TestSecretsAreRefused(t *testing.T) {
	_, _, deny := Rules()
	for _, want := range []string{
		"Read(~/.ox/secrets.env*)", "Read(//**/.env)", "Read(//**/.env.*)",
		"Read(~/.ssh/**)", "Read(~/.config/rclone/**)", "Read(~/.aws/**)",
		"Read(//**/*credentials*.json)", "Read(//**/*token.json)",
	} {
		if !slices.Contains(deny, want) {
			t.Errorf("deny is missing %s", want)
		}
	}
	for _, r := range deny {
		if p := strings.TrimSuffix(strings.TrimPrefix(r, "Read("), ")"); !strings.HasPrefix(p, "~/") && !strings.HasPrefix(p, "//") {
			t.Errorf("%s is relative to the chat's folder, not his whole disk", r)
		}
	}
}

func TestSettingsFileIsWrittenOnceWithTheDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "drover", "settings.json")
	b, err := EnsureSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(path); st == nil || st.Mode().Perm() != 0o600 {
		t.Errorf("settings file mode = %v, want 0600", st)
	}
	var got struct {
		Schema      string `json:"$schema"`
		Permissions struct{ Allow, Ask, Deny []string }
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	allow, ask, deny := Rules()
	if got.Schema != settingsSchema || !slices.Equal(got.Permissions.Allow, allow) || !slices.Equal(got.Permissions.Ask, ask) || !slices.Equal(got.Permissions.Deny, deny) {
		t.Errorf("default file = %s", b)
	}

	his := []byte(`{"permissions":{"allow":["Bash(make test)"]}}`)
	if err := os.WriteFile(path, his, 0o600); err != nil {
		t.Fatal(err)
	}
	again, err := EnsureSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	if on, _ := os.ReadFile(path); !bytes.Equal(again, his) || !bytes.Equal(on, his) {
		t.Errorf("his file was rewritten: %s", on)
	}
}

func TestChatSettingsKeepHisEditsAndAddTheFloor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	his := []byte(`{
  "permissions": {"allow": ["Bash(make test)"], "deny": ["Read(~/private/**)"], "disableBypassPermissionsMode": "allow"},
  "apiKeyHelper": "echo sk-ant-x",
  "env": {"ANTHROPIC_API_KEY": "sk-ant-x", "CLAUDE_CODE_USE_BEDROCK": "1", "FOO": "1"},
  "model": "opus"
}`)
	if err := os.WriteFile(path, his, 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := chatSettings(path, roleWork)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Permissions struct {
			Allow, Deny   []string
			DisableBypass string `json:"disableBypassPermissionsMode"`
		}
		APIKeyHelper *string `json:"apiKeyHelper"`
		Env          map[string]string
		Model        string
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Permissions.Allow[0] != "Bash(make test)" || got.Model != "opus" {
		t.Errorf("his edits didn't survive: %s", b)
	}
	if got.Permissions.Deny[0] != "Read(~/private/**)" {
		t.Errorf("his own deny is gone: %v", got.Permissions.Deny)
	}
	_, _, secrets := Rules()
	for _, r := range secrets {
		if !slices.Contains(got.Permissions.Deny, r) {
			t.Errorf("the secret deny %s isn't in place", r)
		}
	}
	if got.Permissions.DisableBypass != "disable" {
		t.Errorf("bypass mode isn't off: %q", got.Permissions.DisableBypass)
	}
	if got.APIKeyHelper != nil || got.Env["ANTHROPIC_API_KEY"] != "" || got.Env["CLAUDE_CODE_USE_BEDROCK"] != "" || got.Env["FOO"] != "1" {
		t.Errorf("Drover's settings could hand Claude a key: %s", b)
	}
	// His file gets the defaults it lacked, and keeps everything of his,
	// the key helper included: only the chat's copy drops that.
	if old, _ := os.ReadFile(path + ".before-ox"); !bytes.Equal(old, his) {
		t.Errorf("no copy of his file beside it: %s", old)
	}
	on, _ := os.ReadFile(path)
	var file map[string]any
	if err := json.Unmarshal(on, &file); err != nil || file["apiKeyHelper"] != "echo sk-ant-x" || file["model"] != "opus" {
		t.Errorf("his file lost his keys: %s", on)
	}
}

// A default he takes out after ox added it stays out: ox offers each
// default once (#596).
func TestSettingsFloorKeepsARemovedDefaultOut(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(`{"permissions": {"allow": ["Bash(make test)"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := chatSettings(path, roleWork); err != nil {
		t.Fatal(err)
	}
	allow, _, _ := Rules()
	gone := allow[0]
	var file struct {
		Permissions map[string][]string `json:"permissions"`
	}
	b, _ := os.ReadFile(path)
	if err := json.Unmarshal(b, &file); err != nil || !slices.Contains(file.Permissions["allow"], gone) {
		t.Fatalf("the default %s wasn't added: %s", gone, b)
	}
	file.Permissions["allow"] = slices.DeleteFunc(file.Permissions["allow"], func(r string) bool { return r == gone })
	b, _ = json.Marshal(file)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := chatSettings(path, roleWork); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(after, b) {
		t.Errorf("ox changed his file again: %s", after)
	}
}

func TestChatSettingsRefuseAFileTheyCantRead(t *testing.T) {
	for _, body := range []string{`{"permissions": {`, `[]`, `null`, `{"permissions": []}`, `{"permissions": {"deny": "x"}}`} {
		path := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := chatSettings(path, roleWork)
		if err == nil || fixFor(err) != FixSettings || !strings.Contains(err.Error(), path) {
			t.Errorf("settings %q: err = %v, want one naming the file with the settings fix", body, err)
		}
	}
}

func TestHisEditReachesTheNextProcess(t *testing.T) {
	r := newRig(t)
	meta, _ := r.m.Start("hello", nil)
	r.waitState(meta.ID, StateYours)
	his := []byte(`{"permissions": {"allow": ["Bash(make test)"]}}` + "\n")
	if err := os.WriteFile(r.m.SettingsPath(), his, 0o600); err != nil {
		t.Fatal(err)
	}
	r.restart()
	if err := r.m.Send(meta.ID, "hello again"); err != nil {
		t.Fatal(err)
	}
	r.waitFor(meta.ID, func(ev Event) bool { return ev.Kind == KindEnd && ev.Seq > 3 })
	b, _ := os.ReadFile(r.store.Path(meta.ID, "settings.json"))
	if !strings.Contains(string(b), "Bash(make test)") || !strings.Contains(string(b), "Read(~/.ox/secrets.env*)") {
		t.Errorf("the restarted chat's settings = %s", b)
	}
	if on, _ := os.ReadFile(r.m.SettingsPath()); !bytes.Equal(on, his) {
		t.Errorf("his file changed: %s", on)
	}
}

func TestBrokenSettingsOfferTheFix(t *testing.T) {
	r := newRig(t)
	path := r.m.SettingsPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"permissions": {`), 0o600); err != nil {
		t.Fatal(err)
	}
	meta, _ := r.m.Start("hi", nil)
	ev := r.waitFor(meta.ID, func(ev Event) bool { return ev.Kind == KindError })
	if ev.Fix != FixSettings || !strings.Contains(ev.Text, path) {
		t.Errorf("error = %+v, want the settings fix naming %s", ev, path)
	}
	r.waitState(meta.ID, StateYours)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := r.m.Retry(meta.ID); err != nil {
		t.Fatal(err)
	}
	r.waitFor(meta.ID, func(ev Event) bool { return ev.Kind == KindDrover && ev.Text == "ok" })
}

// Drover raises and reads cards on its own, but answers, edits, withdraws
// or snoozes one only after a permission card: his answer is his.
func TestDroverChangesACardOnlyWithHisSay(t *testing.T) {
	allow, ask, _ := Rules()
	for _, w := range []string{"answer", "edit", "withdraw", "snooze"} {
		if !slices.Contains(ask, "Bash(ox card *"+w+"*)") {
			t.Errorf("ox card %s doesn't always ask", w)
		}
	}
	for _, want := range []string{"Bash(ox card add *)", "Bash(ox card show *)", "Bash(ox card list)"} {
		if !slices.Contains(allow, want) {
			t.Errorf("%s isn't allowed", want)
		}
	}
}

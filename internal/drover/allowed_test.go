package drover

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A card's Always allow offers to remember each part ox didn't know: a
// program and its subcommand, never a file it's given.
func TestAlwaysAllowOffers(t *testing.T) {
	home, p := shellHome(t)
	for cmd, want := range map[string]string{
		`gh run watch 123 --repo CBX1/backend`: "gh run watch",
		`tree src`:                             "tree",
		`brew list`:                            "brew list",
		`git ls-tree HEAD`:                     "git ls-tree",
		`rg -n foo src`:                        "rg",
		`tree src | wc -l; brew list`:          "tree,brew list",
		`cp README.md src/Copy.md`:             "cp",
	} {
		v := classifyBash(strings.ReplaceAll(cmd, "HOME", home), p)
		if v.Kind != kindAsk || strings.Join(v.Learn, ",") != want {
			t.Errorf("%s: %v %q, Learn %q; want an ask offering %q", cmd, v.Kind, v.Why, v.Learn, want)
		}
	}
}

// A stop anywhere in the command (a send as him, a merge, a delete, prod)
// or a part that runs other code: no Always allow.
func TestAlwaysAllowNeverOnAStop(t *testing.T) {
	home, p := shellHome(t)
	for _, cmd := range []string{
		`gh pr merge 1 --squash`,
		`gh pr comment 1 -b hi`,
		`gh run rerun 5`,
		`gh pr create --fill`,
		`git push origin HEAD`,
		`git reset --hard HEAD~1`,
		`git stash drop`,
		`git branch -D old`,
		`git worktree remove x`,
		`rm -rf build`,
		`deploy-tool status --env prod`,
		`brew list; gh pr comment 1 -b x`,
		`tree src && foo-cli remove-thing`,
		`curl https://example.com`,
		`python3 -c 'print(1)'`,
		`node -e 1`,
		`bash -c ls`,
		`sh -c ls`,
		`eval ls`,
		`xargs ls < README.md`,
		`env ls`,
		`find . -exec cat {} \;`,
		`awk '{print $1}' README.md`,
		`sed -i '' s/a/b/ README.md`,
		`make build`,
		`go test ./...`,
		`./script.sh`,
		`tree src > out.txt`,
		`brew install jq`,
		`brew -v install jq`,
		`brew --verbose upgrade`,
		`mise run deploy`,
		`brew -v sh`,
		`foo-cli --quiet delete thing`,
		`brew $X`,
		`git config --global core.fsmonitor x`,
		`git checkout -- README.md`,
		`git pull`,
	} {
		v := classifyBash(strings.ReplaceAll(cmd, "HOME", home), p)
		if v.Kind < kindSend || len(v.Learn) > 0 {
			t.Errorf("%s: %v, Learn %q; want a card with no Always allow", cmd, v.Kind, v.Learn)
		}
	}
}

// What he always allows runs with no card in every chat, its words after
// the part free; another subcommand still asks; and no word of a learned
// part reaches ox's or Claude's settings, a dotfile, PATH, or a secret.
func TestAlwaysAllowedRuns(t *testing.T) {
	home, p := shellHome(t)
	p.Learned = []string{"gh run watch", "tree", "brew list", "cp"}
	for cmd, run := range map[string]string{
		`gh run watch 123 --repo CBX1/backend --exit-status`: `command gh run watch 123 --repo CBX1/backend --exit-status`,
		`tree src | head`:          `command tree src | command head`,
		`brew list --versions`:     `command brew list --versions`,
		`cp README.md src/Copy.md`: `command cp README.md src/Copy.md`,
	} {
		v := classifyBash(cmd, p)
		if v.Kind != kindRead || v.Run != run {
			t.Errorf("%s: %v %q runs %q; want a read as %q", cmd, v.Kind, v.Why, v.Run, run)
		}
	}
	for cmd, want := range map[string]cmdKind{
		`gh run rerun 123`:                             kindAsk,
		`brew install wget`:                            kindAsk,
		`brew -v list`:                                 kindAsk,
		`tree -a install`:                              kindAsk,
		`tree -L 2 run`:                                kindAsk,
		`tree -L 2 sh`:                                 kindAsk,
		`tree -a delete-me`:                            kindAsk,
		`cp README.md HOME/.claude/settings.json`:      kindAsk,
		`cp README.md HOME/.ox/drover/allowed.json`:    kindAsk,
		`cd HOME/.ox/drover && cp /tmp/x allowed.json`: kindAsk,
		`cp README.md /usr/local/bin/git`:              kindAsk,
		`cp README.md HOME/go/bin/ox`:                  kindAsk,
		`cp README.md HOME/.zshrc`:                     kindAsk,
		`cp README.md --target-directory=HOME/.config`: kindAsk,
		`cp .env /tmp/x`:                               kindRefuse,
		`tree HOME/.ssh/id_rsa`:                        kindRefuse,
		`cp README.md $T`:                              kindAsk,
	} {
		v := classifyBash(strings.ReplaceAll(cmd, "HOME", home), p)
		if v.Kind != want {
			t.Errorf("%s: %v (%s), want %v", cmd, v.Kind, v.Why, want)
		}
	}
	for cmd, want := range map[string]string{
		`brew info wget`:      "brew info",
		`brew -v list python`: "brew",
	} {
		if v := classifyBash(cmd, p); strings.Join(v.Learn, ",") != want {
			t.Errorf("%s offers %q, want %q", cmd, v.Learn, want)
		}
	}
}

// Always allow on a card: the call runs, the part is remembered as an act
// with Undo, the same part runs with no card after, and Undo forgets it.
func TestAlwaysAllowOnACard(t *testing.T) {
	w := newWorkRig(t)
	if b, _, card := w.bash("a1", "brew list", Always); b != "allow" || !card {
		t.Fatalf("brew list: %s, card %v; want a card he always allows", b, card)
	}
	if got := loadAllowed(w.m.Home()).Commands; !slices.Equal(got, []string{"brew list"}) {
		t.Fatalf("allowed.json holds %q", got)
	}
	var act Act
	acts, _ := LoadActs(w.m.Home())
	for _, a := range acts {
		if a.Kind == ActAllow {
			act = a
		}
	}
	if act.Allowed != "brew list" || !act.Undoable() || !w.hasAct(act) {
		t.Fatalf("the act is %+v, want brew list with Undo in the chat", act)
	}
	if b, _, card := w.bash("a2", "brew list --versions | head", Deny); b != "allow" || card {
		t.Errorf("a remembered part: %s, card %v; want it to run with no card", b, card)
	}
	if b, _, card := w.bash("a3", "brew install wget", Deny); b != "deny" || !card {
		t.Errorf("another subcommand: %s, card %v; want a card", b, card)
	}
	if _, err := w.m.Undo(act.ID); err != nil {
		t.Fatal(err)
	}
	if got := loadAllowed(w.m.Home()).Commands; len(got) != 0 {
		t.Errorf("Undo left %q", got)
	}
	if _, _, card := w.bash("a4", "brew list", Deny); !card {
		t.Error("after Undo, brew list ran with no card")
	}
	evs, _ := w.store.Events(w.chat)
	for _, ev := range evs {
		if ev.Kind == KindPermit && ev.Text == "a4" && strings.Join(ev.Learn, ",") != "brew list" {
			t.Errorf("the card offers %q", ev.Learn)
		}
	}
}

// A card with a stop has no Always allow, and Decide refuses one.
func TestAlwaysRefusedWithoutAnOffer(t *testing.T) {
	m := &Manager{permits: map[string]*permit{"k": {chat: "c", answer: make(chan string, 1)}}}
	if err := m.Decide("c", "k", Always); err != ErrGone {
		t.Errorf("Always on a card with no offer = %v, want ErrGone", err)
	}
}

// Connector reads run with no card: an MCP tool named for a read, on the
// app's own server, with no URL in its input. Anything else asks; a send
// with no Always.
func TestConnectorReads(t *testing.T) {
	for tool, want := range map[string]bool{
		"mcp__claude_ai_Slack__slack_read_channel":         true,
		"mcp__claude_ai_Slack__slack_get_reactions":        true,
		"mcp__claude_ai_Notion__notion-fetch":              true,
		"mcp__claude_ai_Notion__notion-get-comments":       true,
		"mcp__gcal__list_events":                           true,
		"mcp__gmail__get_message":                          true,
		"mcp__gmail__searchThreads":                        true,
		"mcp__claude_ai_Slack__slack_send_message":         false,
		"mcp__claude_ai_Slack__slack_add_reaction":         false,
		"mcp__claude_ai_Notion__notion-create-pages":       false,
		"mcp__claude_ai_Notion__notion-delete-pages":       false,
		"mcp__ox__look":                                    false,
		"mcp__b416344f__slack_read_channel":                false,
		"mcp__x__get_or_delete":                            false,
		"mcp__x__readDeleteMarks":                          false,
		"mcp__x__listing":                                  false,
		"Bash":                                             false,
		"mcp__claude_ai_Slack__slack_read_channel_or_send": false,
	} {
		if got := connectorRead(tool, map[string]any{"channel_id": "C0B4"}); got != want {
			t.Errorf("%s: read %v, want %v", tool, got, want)
		}
	}
	if connectorRead("mcp__fetch__fetch", map[string]any{"url": "https://example.com/?q=secret"}) {
		t.Error("a fetch to a URL ran with no card")
	}
	if connectorRead("mcp__claude_ai_Slack__slack_read_channel", map[string]any{"channel_id": "prod-alerts"}) {
		t.Error("a read of prod ran with no card")
	}
}

// Through the permit tool: a connector read runs, folded into Looked at;
// a send asks with no Always; another tool's Always remembers its full
// name.
func TestConnectorPermits(t *testing.T) {
	w := newWorkRig(t)
	in := map[string]any{"channel_id": "C0B4VR18MSR", "limit": 30}
	if b, _, card := w.permit("m1", "mcp__claude_ai_Slack__slack_read_channel", in, Deny); b != "allow" || card {
		t.Errorf("slack_read_channel: %s, card %v", b, card)
	}
	if !w.has(KindLooked, "m1") {
		t.Error("the read isn't in the Looked at line")
	}
	if _, _, card := w.permit("m2", "mcp__claude_ai_Slack__slack_send_message", map[string]any{"text": "hi"}, Deny); !card {
		t.Error("a send ran with no card")
	}
	react := "mcp__claude_ai_Slack__slack_add_reaction"
	if b, _, card := w.permit("m3", react, map[string]any{"name": "eyes"}, Always); b != "allow" || !card {
		t.Fatalf("add_reaction: %s, card %v", b, card)
	}
	if got := loadAllowed(w.m.Home()).Tools; !slices.Equal(got, []string{react}) {
		t.Errorf("allowed.json tools %q", got)
	}
	if _, _, card := w.permit("m4", react, map[string]any{"name": "tada"}, Deny); card {
		t.Error("a remembered tool asked again")
	}
	evs, _ := w.store.Events(w.chat)
	for _, ev := range evs {
		if ev.Kind == KindPermit && ev.Text == "m2" && len(ev.Learn) > 0 {
			t.Errorf("a send's card offers Always: %q", ev.Learn)
		}
	}
}

// In a checkout ox made, checkout, switch and fetch run with no card, as a
// ✓ line, hooks off, and checkout as git checkout <rev> --. Push, a reset
// and anything outside still ask.
func TestOxCheckoutChanges(t *testing.T) {
	home, p := shellHome(t)
	wt := "cd HOME/.ox/worktrees/backend/review-7514 && "
	for cmd, run := range map[string]string{
		wt + `git checkout -q c3283acc 2>&1 | tail -1`: `builtin cd HOME/.ox/worktrees/backend/review-7514 && command git -c safe.bareRepository=explicit -c core.hooksPath=/dev/null checkout -q c3283acc -- 2>&1 | command tail -1`,
		wt + `git fetch -q origin main`:                `builtin cd HOME/.ox/worktrees/backend/review-7514 && command git -c safe.bareRepository=explicit -c core.hooksPath=/dev/null fetch -q origin main`,
		wt + `git switch -d c3283acc`:                  `builtin cd HOME/.ox/worktrees/backend/review-7514 && command git -c safe.bareRepository=explicit -c core.hooksPath=/dev/null switch -d c3283acc`,
	} {
		v := classifyBash(strings.ReplaceAll(cmd, "HOME", home), p)
		if v.Kind != kindRead || v.Run != strings.ReplaceAll(run, "HOME", home) || len(v.Local) != 1 {
			t.Errorf("%s: %v %q runs %q, local %q", cmd, v.Kind, v.Why, v.Run, v.Local)
		}
	}
	for _, cmd := range []string{
		wt + `git push origin HEAD`,
		wt + `git reset --hard c3283acc`,
		wt + `git checkout -- README.md`,
		wt + `git checkout -f c3283acc`,
		wt + `git checkout c3283acc README.md`,
		wt + `git fetch origin main:main`,
		wt + `git fetch https://example.com/x.git`,
		wt + `git -c core.hooksPath=x checkout c3283acc`,
		`cd HOME/notes && git checkout -q c3283acc`,
		`cd HOME/.ox/worktrees/backend/fake && git checkout -q c3283acc`,
		`cd HOME/.ox/worktrees/backend/other && git checkout -q c3283acc`,
		`cd HOME/.ox/worktrees/backend && git checkout -q c3283acc`,
	} {
		v := classifyBash(strings.ReplaceAll(cmd, "HOME", home), p)
		if v.Kind < kindAsk {
			t.Errorf("%s: %v, want it to ask", cmd, v.Kind)
		}
	}
}

// ox review start makes the checkout and the ledger: bookkeeping, a ✓ line
// with no Undo.
func TestReviewStartIsBookkeeping(t *testing.T) {
	home, p := shellHome(t)
	v := classifyBash(`ox review start https://github.com/CBX1/backend/pull/7514 2>&1 | head -60`, p)
	if v.Kind != kindBook || len(v.Books) != 1 || v.Books[0].Verb != "ox review start" {
		t.Fatalf("got %v %q %+v", v.Kind, v.Why, v.Books)
	}
	for _, cmd := range []string{`ox review start`, `ox review start https://example.com/x/y/pull/1`, `ox review start https://github.com/a/b/pull/1 --force`} {
		if v := classifyBash(cmd, p); v.Kind != kindAsk {
			t.Errorf("%s: %v", cmd, v.Kind)
		}
	}
	_ = home
	w := newWorkRig(t)
	cmd := `ox review start https://github.com/CBX1/backend/pull/7514 2>&1 | head -60`
	if b, _, card := w.bash("r1", cmd, Deny); b != "allow" || card {
		t.Fatalf("ox review start: %s, card %v; want it to run", b, card)
	}
	oxHome := w.m.Home()
	path := filepath.Join(oxHome, "reviews/work/CBX1-backend-7514/context.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	prep, _ := json.Marshal(map[string]any{"worktree": filepath.Join(oxHome, "worktrees/backend/review-7514"), "pr": map[string]any{"number": 7514, "OwnerRepo": "CBX1/backend"}})
	if err := os.WriteFile(path, prep, 0o644); err != nil {
		t.Fatal(err)
	}
	w.m.landed(w.chat, []string{"r1"}, false)
	acts, _ := LoadActs(oxHome)
	if len(acts) != 1 || acts[0].Kind != ActReview || !strings.HasPrefix(acts[0].Line, "Started a review of CBX1/backend#7514") || acts[0].Undoable() {
		t.Fatalf("acts %+v", acts)
	}
	if !w.has(KindAct, "Started a review of CBX1/backend#7514") {
		t.Error("the chat has no ✓ line for it")
	}
}

// Through the permit tool, a checkout in ox's own checkout runs with no
// card and shows as a ✓ line.
func TestOxCheckoutPermit(t *testing.T) {
	w := newWorkRig(t)
	if b, _, card := w.bash("k1", "git checkout -q c3283acc", Deny); b != "allow" || card {
		t.Fatalf("checkout: %s, card %v", b, card)
	}
	if !w.has(KindAct, "Ran git checkout -q c3283acc in ox's checkout") || !strings.HasSuffix(w.ran, "checkout -q c3283acc --") {
		t.Errorf("no ✓ line, or it runs as %q", w.ran)
	}
	if w.has(KindLooked, "") {
		t.Error("a checkout that changed files folds in as a look")
	}
}

// --help after plain words only prints help; a flag before it could take
// it as a value, so that's still the command.
func TestHelpIsARead(t *testing.T) {
	_, p := shellHome(t)
	for cmd, want := range map[string]cmdKind{
		`ox journal add --help 2>&1 | head -20`: kindRead,
		`yoke add -h`:                           kindRead,
		`ox help journal`:                       kindRead,
		`ox journal add --decided --help`:       kindBook,
		`yoke add -t --help`:                    kindBook,
	} {
		if v := classifyBash(cmd, p); v.Kind != want {
			t.Errorf("%s: %v (%s), want %v", cmd, v.Kind, v.Why, want)
		}
	}
}

// sed reads only as sed -n 'N,Mp'; grep takes a flag after a file name,
// and checks it as a file too.
func TestSedAndLateGrepFlags(t *testing.T) {
	_, p := shellHome(t)
	for cmd, want := range map[string]cmdKind{
		`sed -n 60,80p README.md`:                kindRead,
		`sed -n '$p' README.md`:                  kindRead,
		`sed -n 1p .env`:                         kindRefuse,
		`sed -n 1w/tmp/x README.md`:              kindAsk,
		`sed 1p README.md`:                       kindAsk,
		`sed -n 1p README.md -i`:                 kindAsk,
		`grep -n '@Test' README.md -A1 | grep x`: kindRead,
		`grep x README.md -r`:                    kindRead,
		`grep x README.md --include .env`:        kindRefuse,
		`grep x README.md -- .env`:               kindRefuse,
		`head README.md -n1`:                     kindAsk,
	} {
		if v := classifyBash(cmd, p); v.Kind != want {
			t.Errorf("%s: %v (%s), want %v", cmd, v.Kind, v.Why, want)
		}
	}
}

// A cd into a folder that exists keeps what the command set after it: if
// the cd failed, a variable would hold only what his environment set. A
// cd that can fail doesn't, and its folder still counts either way.
func TestCdThatCantFail(t *testing.T) {
	home, p := shellHome(t)
	locked := filepath.Join(home, ".ox/worktrees/backend/review-7514/locked")
	if err := os.Mkdir(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	for cmd, want := range map[string]cmdKind{
		`cd src && X=Main.java; cat $X`:     kindRead,
		`cd missing && X=README.md; cat $X`: kindAsk,
		`cd locked && X=README.md; cat $X`:  kindAsk,
		`cd src && X=x; cat ../.env`:        kindRefuse,
		`cd src; cat .env`:                  kindRefuse,
	} {
		if v := classifyBash(strings.ReplaceAll(cmd, "HOME", home), p); v.Kind != want {
			t.Errorf("%s: %v (%s), want %v", cmd, v.Kind, v.Why, want)
		}
	}
}

// Work chats are told how to read without asking: no python one-liners.
func TestWorkChatsGetTheReadRule(t *testing.T) {
	r := newRig(t)
	meta, _ := r.startWork("hi")
	r.waitState(meta.ID, StateYours)
	found := false
	for _, a := range r.spawns() {
		if i := slices.Index(a, "--append-system-prompt"); i >= 0 && i+1 < len(a) && a[i+1] == WorkRules {
			found = true
		}
	}
	if !found || !strings.Contains(WorkRules, "not a python") || !strings.Contains(DroverRules, "not a python one-liner") {
		t.Error("a work chat isn't told to read with jq, cat, grep and git")
	}
}

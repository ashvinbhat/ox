package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ashvinbhat/ox/internal/drover"
)

func TestDroverGetsNoSecretsOrKeys(t *testing.T) {
	oxHome := t.TempDir()
	if err := os.WriteFile(filepath.Join(oxHome, "secrets.env"), []byte("PROD_MONGO_URL=mongodb://secret\nexport GEMINI_API_KEY=g\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv(DroverDirEnv, dir)
	t.Setenv("PROD_MONGO_URL", "mongodb://secret")
	t.Setenv("GEMINI_API_KEY", "g")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "oauth")
	t.Setenv("OX_DROVER_TEST_KEEP", "1")

	cfg, err := droverConfig(oxHome, "127.0.0.1:7400", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range cfg.Env {
		name, _, _ := strings.Cut(kv, "=")
		switch {
		case name == "PROD_MONGO_URL", name == "GEMINI_API_KEY":
			t.Errorf("Drover gets %s from secrets.env", name)
		case strings.HasPrefix(name, "ANTHROPIC_"), strings.HasPrefix(name, "CLAUDE") && name != "CLAUDE_CONFIG_DIR":
			t.Errorf("Drover gets %s", name)
		}
	}
	if !strings.Contains(strings.Join(cfg.Env, "\n"), "OX_DROVER_TEST_KEEP=1") {
		t.Error("the rest of the environment didn't reach Drover")
	}
	if cfg.Dir != dir || cfg.PermitURL != "http://127.0.0.1:7400/drover/mcp" {
		t.Errorf("config = dir %s, permit URL %s", cfg.Dir, cfg.PermitURL)
	}
}

// Drover's allow rules for ox leave no way to a write. Claude matches rules
// on the command's text, so a wildcard can hide a write behind quotes. A
// command with subcommands gets exact forms, or a wildcard after a flag of
// its own that none of its subcommands take, so any subcommand fails to
// parse; each of its subcommands that isn't allowed always asks. A command
// with a writing flag, one an ask rule names, gets no wildcard.
func TestDroverAllowsNoOxWrite(t *testing.T) {
	allow, ask, _ := drover.Rules()
	for _, rule := range allow {
		body, ok := strings.CutPrefix(rule, "Bash(ox ")
		if !ok {
			continue
		}
		words := strings.Fields(strings.TrimSuffix(body, ")"))
		wild := words[len(words)-1] == "*"
		if wild {
			words = words[:len(words)-1]
		}
		var path, flags []string
		for _, w := range words {
			if strings.HasPrefix(w, "-") || len(flags) > 0 {
				flags = append(flags, w)
				continue
			}
			path = append(path, w)
		}
		cmd, rest, err := rootCmd.Find(path)
		if err != nil || len(rest) > 0 || cmd.Name() != path[len(path)-1] {
			t.Errorf("%s names no ox command", rule)
			continue
		}
		name := "ox " + strings.Join(path, " ")
		if !cmd.HasSubCommands() {
			for _, a := range ask {
				if wild && strings.HasPrefix(a, "Bash("+name+" *--") {
					t.Errorf("%s lets %s's writing flag through: %s", rule, name, a)
				}
			}
			continue
		}
		for _, sub := range cmd.Commands() {
			if sub.Hidden || sub.Name() == "help" || slices.Contains(allow, "Bash("+name+" "+sub.Name()+")") {
				continue
			}
			if !slices.Contains(ask, "Bash("+name+" *"+sub.Name()+"*)") {
				t.Errorf("%s %s isn't allowed and doesn't always ask", name, sub.Name())
			}
		}
		if !wild {
			continue
		}
		if len(flags) != 1 {
			t.Errorf("%s: a wildcard on %s needs one flag before it that no subcommand takes", rule, name)
			continue
		}
		flag := strings.TrimLeft(flags[0], "-")
		if cmd.LocalNonPersistentFlags().Lookup(flag) == nil {
			t.Errorf("%s: --%s isn't %s's own flag", rule, flag, name)
		}
		for _, sub := range cmd.Commands() {
			if sub.Flags().Lookup(flag) != nil || sub.InheritedFlags().Lookup(flag) != nil {
				t.Errorf("%s: %s %s takes --%s, so the wildcard can reach it", rule, name, sub.Name(), flag)
			}
		}
	}
}

// Drover reads and raises cards without asking; every other change to a
// card waits on a permission card, so only Ashvin answers one.
func TestDroverAsksBeforeChangingACard(t *testing.T) {
	allow, ask, _ := drover.Rules()
	card, _, err := rootCmd.Find([]string{"card"})
	if err != nil {
		t.Fatal(err)
	}
	free := []string{"add", "list", "show", "help"}
	for _, sub := range card.Commands() {
		n := sub.Name()
		if slices.Contains(free, n) {
			continue
		}
		if !slices.Contains(ask, "Bash(ox card *"+n+"*)") {
			t.Errorf("ox card %s doesn't always ask", n)
		}
		for _, a := range allow {
			if strings.HasPrefix(a, "Bash(ox card "+n) {
				t.Errorf("%s lets ox card %s run without asking", a, n)
			}
		}
	}
	if !slices.Contains(allow, "Bash(ox card add *)") || !slices.Contains(allow, "Bash(ox card show *)") {
		t.Error("Drover can't raise or read a card without asking")
	}
}

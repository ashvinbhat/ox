package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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

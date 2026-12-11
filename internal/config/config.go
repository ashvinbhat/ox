package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/ashvinbhat/ox/internal/livepath"
)

// RepoConfig holds per-repo configuration.
type RepoConfig struct {
	URL          string   `yaml:"url"`
	BaseBranch   string   `yaml:"base_branch,omitempty"`
	CopyFiles    []string `yaml:"copy_files,omitempty"`    // Files/dirs to copy from repo to worktree
	PostSetup    string   `yaml:"post_setup,omitempty"`    // Command to run after worktree setup
	BuildCommand string   `yaml:"build_command,omitempty"` // Command to verify build (for merge gates)

	// The repo's profile: how a crew run tests a change and what its
	// sandbox reaches. A repo has one once Test is set.
	Test    string   `yaml:"test,omitempty"`     // the targeted test recipe; {module} and {tests} filled in for the change
	Pass    string   `yaml:"pass,omitempty"`     // a line in the output that proves a pass, read instead of the exit code
	Hosts   []string `yaml:"hosts,omitempty"`    // the package hosts a crew run's sandbox may reach
	His     []string `yaml:"his,omitempty"`      // commands ox never runs: named in the report for him to run
	PRTitle string   `yaml:"pr_title,omitempty"` // the PR's title: {ticket} and {title} filled in
}

// HasProfile says whether the repo has a profile: a test recipe.
func (r *RepoConfig) HasProfile() bool { return r != nil && strings.TrimSpace(r.Test) != "" }

// MultiConfig holds multi-agent orchestration settings.
type MultiConfig struct {
	DefaultModel      string  `yaml:"default_model,omitempty"`            // Default model for builders (e.g. "sonnet")
	CaptainModel      string  `yaml:"captain_model,omitempty"`            // Model for captain (e.g. "opus")
	MaxAgents         int     `yaml:"max_agents,omitempty"`               // Maximum concurrent agents
	MaxBudgetPerAgent float64 `yaml:"max_budget_per_agent_usd,omitempty"` // Default budget cap per agent
	MaxTotalBudget    float64 `yaml:"max_total_budget_usd,omitempty"`     // Total budget cap
	DefaultMaxTurns   int     `yaml:"default_max_turns,omitempty"`        // Default max turns per agent
}

// Defaults holds default settings.
type Defaults struct {
	Persona string `yaml:"persona,omitempty"`
}

// EmbeddingsConfig selects the provider for memory embeddings. The API key is
// named by env var, never stored in the file.
type EmbeddingsConfig struct {
	Provider   string `yaml:"provider,omitempty"`    // voyage | openai | ollama | none
	Model      string `yaml:"model,omitempty"`       // provider default when empty
	Dimensions int    `yaml:"dimensions,omitempty"`  // provider default when 0
	APIKeyEnv  string `yaml:"api_key_env,omitempty"` // env var holding the key
	BaseURL    string `yaml:"base_url,omitempty"`    // ollama host / proxy override
}

// MemoryConfig configures the long-term memory store.
type MemoryConfig struct {
	Embeddings EmbeddingsConfig `yaml:"embeddings,omitempty"`
	// ClaudeDir is the Claude Code auto-memory dir `ox memory audit` checks.
	// Empty means the project store under ~/.claude/projects with the most
	// memories.
	ClaudeDir string `yaml:"claude_dir,omitempty"`
}

// BudgetsConfig controls whether the harness enforces spend limits (warnings,
// worker wrap-up/kill, mission spend freeze). Tracking is always on —
// enforcement is opt-in.
type BudgetsConfig struct {
	Enforce bool `yaml:"enforce"`
}

// MCPConfig adds external MCP servers to orchestrator sessions. Entries are
// raw .mcp.json server objects passed through verbatim (e.g.
// {type: http, url: https://mcp.notion.com/mcp}). Workers never get them —
// their tool surface stays minimal by design.
type MCPConfig struct {
	Extra map[string]map[string]any `yaml:"extra,omitempty"`
}

// BackupConfig configures `ox backup`. Env overrides it: OX_BACKUP_REMOTE,
// OX_BACKUP_KEEP_DAYS.
type BackupConfig struct {
	Remote    string   `yaml:"remote,omitempty"`    // rclone crypt remote, default ox-backup:
	KeepDays  int      `yaml:"keep_days,omitempty"` // remote copies kept, default 30
	Databases []string `yaml:"databases,omitempty"` // extra SQLite files to back up
}

// CrewConfig sets which agents crew runs may use (internal/crew).
// DroverConfig is how Drover's tools behave. MemorySaves "ask" makes a new
// memory a Needs-your-OK card; otherwise Drover saves it, with Undo.
type DroverConfig struct {
	MemorySaves string `yaml:"memory_saves,omitempty"`
}

// MemoryAsk says whether a memory Drover saves asks him first.
func (d DroverConfig) MemoryAsk() bool { return d.MemorySaves == "ask" }

type CrewConfig struct {
	// GeminiOrgs are the GitHub owners whose repos may go to Gemini. Empty
	// means CBX1.
	GeminiOrgs []string        `yaml:"gemini_orgs,omitempty"`
	Claude     CrewAgentConfig `yaml:"claude,omitempty"`
	Codex      CrewAgentConfig `yaml:"codex,omitempty"`
	Gemini     CrewAgentConfig `yaml:"gemini,omitempty"`
	Opencode   CrewAgentConfig `yaml:"opencode,omitempty"`
}

// CrewAgentConfig configures one crew agent.
type CrewAgentConfig struct {
	Model  string `yaml:"model,omitempty"`   // for opencode, provider/model; setting it turns opencode on
	KeyEnv string `yaml:"key_env,omitempty"` // the secrets.env name the agent may receive
}

// ModelsConfig routes roles to model tiers for the harness.
type ModelsConfig struct {
	Orchestrator   string            `yaml:"orchestrator,omitempty"`    // default opus
	SessionDefault string            `yaml:"session_default,omitempty"` // default sonnet
	JobDefault     string            `yaml:"job_default,omitempty"`     // default haiku
	Personas       map[string]string `yaml:"personas,omitempty"`        // per-persona overrides
}

// Config represents the ox.yaml configuration file.
type Config struct {
	Agent            string                 `yaml:"agent,omitempty"`
	IDE              string                 `yaml:"ide,omitempty"`
	YokeHome         string                 `yaml:"yoke_home,omitempty"`
	Repos            map[string]*RepoConfig `yaml:"repos,omitempty"`
	Defaults         Defaults               `yaml:"defaults,omitempty"`
	DashboardPort    int                    `yaml:"dashboard_port,omitempty"`
	SlackWebhookURL  string                 `yaml:"slack_webhook_url,omitempty"`
	FeedbackPassword string                 `yaml:"feedback_password,omitempty"`
	Multi            MultiConfig            `yaml:"multi,omitempty"`
	Memory           MemoryConfig           `yaml:"memory,omitempty"`
	Models           ModelsConfig           `yaml:"models,omitempty"`
	Budgets          BudgetsConfig          `yaml:"budgets,omitempty"`
	MCP              MCPConfig              `yaml:"mcp,omitempty"`
	Backup           BackupConfig           `yaml:"backup,omitempty"`
	Crew             CrewConfig             `yaml:"crew,omitempty"`
	Drover           DroverConfig           `yaml:"drover,omitempty"`
	Layout           string                 `yaml:"layout,omitempty"` // "sessions" (default) | "panes"
	Home             string                 `yaml:"-"`                // resolved OX_HOME (not persisted)
}

// OrchestratorModel resolves the orchestrator model tier.
func (c *Config) OrchestratorModel() string {
	if c.Models.Orchestrator != "" {
		return c.Models.Orchestrator
	}
	if c.Multi.CaptainModel != "" {
		return c.Multi.CaptainModel
	}
	return "opus"
}

// SessionModel resolves the session-worker model tier.
func (c *Config) SessionModel() string {
	if c.Models.SessionDefault != "" {
		return c.Models.SessionDefault
	}
	if c.Multi.DefaultModel != "" {
		return c.Multi.DefaultModel
	}
	return "sonnet"
}

// JobModel resolves the headless-job model tier.
func (c *Config) JobModel() string {
	if c.Models.JobDefault != "" {
		return c.Models.JobDefault
	}
	return "haiku"
}

// PaneLayout reports whether new missions lay agents out as tiled panes in
// one session (layout: panes) rather than a session per worker (the default).
func (c *Config) PaneLayout() bool { return c.Layout == "panes" }

// DefaultConfig returns a Config with sensible defaults.
func DefaultConfig() *Config {
	return &Config{
		Agent:    "claude",
		IDE:      "zed",
		Repos:    make(map[string]*RepoConfig),
		Defaults: Defaults{Persona: "builder"},
		Multi: MultiConfig{
			DefaultModel:      "sonnet",
			CaptainModel:      "opus",
			MaxAgents:         5,
			MaxBudgetPerAgent: 10.0,
			MaxTotalBudget:    80.0,
			DefaultMaxTurns:   100,
		},
	}
}

// ResolveHome determines the OX_HOME directory.
// Resolution order: OX_HOME env var → ~/.ox
func ResolveHome() (string, error) {
	if env := os.Getenv("OX_HOME"); env != "" {
		return livepath.Guard(env), nil
	}

	home, err := livepath.Home()
	if err != nil {
		return "", fmt.Errorf("get home dir: %w", err)
	}
	return filepath.Join(home, ".ox"), nil
}

// ConfigPath returns the path to ox.yaml.
func ConfigPath(oxHome string) string {
	return filepath.Join(oxHome, "ox.yaml")
}

// Load loads the config from OX_HOME/ox.yaml.
func Load() (*Config, error) {
	oxHome, err := ResolveHome()
	if err != nil {
		return nil, err
	}
	return LoadFrom(oxHome)
}

// LoadFrom loads the config from oxHome/ox.yaml.
func LoadFrom(oxHome string) (*Config, error) {
	cfgPath := ConfigPath(oxHome)
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("ox not initialized (run 'ox init')")
		}
		return nil, fmt.Errorf("read config: %w", err)
	}

	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}

	cfg.Home = oxHome
	if cfg.Repos == nil {
		cfg.Repos = make(map[string]*RepoConfig)
	}

	return &cfg, nil
}

// Save writes the config to OX_HOME/ox.yaml.
func Save(cfg *Config) error {
	if cfg.Home == "" {
		return fmt.Errorf("config home not set")
	}

	data, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}

	cfgPath := ConfigPath(cfg.Home)
	if err := os.WriteFile(cfgPath, data, 0o644); err != nil {
		return fmt.Errorf("write config: %w", err)
	}

	return nil
}

// EnsureDirs creates the required directory structure in OX_HOME.
func EnsureDirs(oxHome string) error {
	dirs := []string{
		oxHome,
		filepath.Join(oxHome, "repos"),
		filepath.Join(oxHome, "worktrees"),
		filepath.Join(oxHome, "missions"),
		filepath.Join(oxHome, "personas"),
		filepath.Join(oxHome, "hooks"),
	}

	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create %s: %w", dir, err)
		}
	}

	return nil
}

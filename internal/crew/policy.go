package crew

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/ashvinbhat/ox/internal/config"
	"github.com/ashvinbhat/ox/internal/gitutil"
)

// DefaultGeminiOrgs are the GitHub owners whose code may go to Gemini when
// ox.yaml names none: the Gemini key is Different's, for Different's repos.
var DefaultGeminiOrgs = []string{"CBX1"}

// Policy says which agents may work on which repos.
type Policy struct {
	GeminiOrgs    []string
	OpencodeModel string // provider/model; empty means opencode has no provider
	// CodexLogin says what codex is signed in with; nil means ask codex
	// (CodexLogin). Tests pass their own.
	CodexLogin func() (string, error)
}

// PolicyFrom reads the policy from ox.yaml's crew section.
func PolicyFrom(c config.CrewConfig) Policy {
	p := Policy{GeminiOrgs: c.GeminiOrgs, OpencodeModel: c.Opencode.Model, CodexLogin: CodexLogin}
	if len(p.GeminiOrgs) == 0 {
		p.GeminiOrgs = DefaultGeminiOrgs
	}
	return p
}

// AgentAllowed says whether agent may work on the repo at path; nil means
// yes. claude always may. codex may only on his own Codex sign-in: `codex
// login status` must say ChatGPT, never an API key. gemini may only when
// every remote of the repo is on GitHub under one of GeminiOrgs, so a repo
// of his own never reaches it. opencode may once a provider is configured.
func (p Policy) AgentAllowed(repo, agent string) error {
	switch agent {
	case "claude":
		return nil
	case "codex":
		return p.CodexReady()
	case "gemini":
		return p.geminiAllowed(repo)
	case "opencode":
		if p.OpencodeModel == "" {
			return fmt.Errorf("opencode has no provider: set crew.opencode.model (provider/model) in ox.yaml")
		}
		return nil
	}
	return fmt.Errorf("unknown agent %q: use %s", agent, strings.Join(Agents, ", "))
}

// CodexReady says whether codex runs on his own sign-in now; nil means yes.
func (p Policy) CodexReady() error {
	login := p.CodexLogin
	if login == nil {
		login = CodexLogin
	}
	out, err := login()
	if err != nil {
		return fmt.Errorf("codex isn't working: %v", err)
	}
	if !strings.Contains(out, "using ChatGPT") {
		return fmt.Errorf("codex runs only on your own Codex sign-in, never an API key; it says %q: run `codex login` in a terminal", firstLine(out))
	}
	return nil
}

func (p Policy) geminiAllowed(repo string) error {
	out, err := gitutil.RunOutput(repo, "config", "--get-regexp", `^remote\..*\.(url|pushurl)$`)
	if err != nil || strings.TrimSpace(out) == "" {
		return fmt.Errorf("gemini works only on repos of %s on GitHub, and %s has no remote", strings.Join(p.GeminiOrgs, ", "), repo)
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		key, remote, _ := strings.Cut(line, " ")
		owner := githubOwner(remote)
		if !p.geminiOrg(owner) {
			return fmt.Errorf("gemini works only on repos of %s on GitHub; %s is %s", strings.Join(p.GeminiOrgs, ", "), key, remote)
		}
	}
	return nil
}

func (p Policy) geminiOrg(owner string) bool {
	for _, org := range p.GeminiOrgs {
		if owner != "" && strings.EqualFold(owner, org) {
			return true
		}
	}
	return false
}

// githubOwner is the owner in a github.com remote URL, or "" for any other
// host: git@github.com:o/r.git, ssh://git@github.com/o/r, https://github.com/o/r.
func githubOwner(remote string) string {
	remote = strings.TrimSpace(remote)
	var host, path string
	if u, err := url.Parse(remote); err == nil && u.Scheme != "" && u.Host != "" {
		host, path = u.Hostname(), u.Path
	} else if hostPart, p, ok := strings.Cut(remote, ":"); ok && !strings.ContainsAny(hostPart, "/ \t") {
		if _, h, ok := strings.Cut(hostPart, "@"); ok {
			hostPart = h
		}
		host, path = hostPart, p
	} else {
		return ""
	}
	if !strings.EqualFold(host, "github.com") {
		return ""
	}
	owner, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	return owner
}

// FromConfig builds the named agent from ox.yaml's crew section and
// secrets.env. Gemini gets its key (GEMINI_API_KEY unless key_env names
// another); opencode gets key_env when set; claude and codex get none: they
// run on his own sign-ins.
func FromConfig(name string, c config.CrewConfig, secrets map[string]string) (Agent, error) {
	o := Options{Secrets: secrets}
	switch name {
	case "claude":
		o.Model = c.Claude.Model
	case "codex":
		o.Model = c.Codex.Model
	case "gemini":
		o.Model = c.Gemini.Model
		o.Keys = []string{"GEMINI_API_KEY"}
		if c.Gemini.KeyEnv != "" {
			o.Keys = []string{c.Gemini.KeyEnv}
		}
	case "opencode":
		o.Model = c.Opencode.Model
		if c.Opencode.KeyEnv != "" {
			o.Keys = []string{c.Opencode.KeyEnv}
		}
	}
	return NewAgent(name, o)
}

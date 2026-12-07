package crew

import (
	"os"
	"strings"
)

// RunEnv names the crew run an agent works in. Every agent process gets it,
// so the commands it runs, the hooks of a crew Claude among them, know they
// run with no secret: `ox work refresh` skips the ticket sync there.
const RunEnv = "OX_CREW_RUN"

// childEnv is the environment an agent runs with: ox's own, minus the names
// in secrets.env other than keys (prod credentials and tokens never reach a
// crew member), plus keys from secrets.env when ox's environment lacks them,
// and minus every Anthropic and Claude variable (see withoutClaude).
func childEnv(parent []string, secrets map[string]string, keys []string) []string {
	want := map[string]bool{}
	for _, k := range keys {
		want[k] = true
	}
	have := map[string]bool{}
	var env []string
	for _, kv := range parent {
		name, _, _ := strings.Cut(kv, "=")
		if _, secret := secrets[name]; secret && !want[name] {
			continue
		}
		env = append(env, kv)
		have[name] = true
	}
	for _, k := range keys {
		if v, ok := secrets[k]; ok && !have[k] {
			env = append(env, k+"="+v)
		}
	}
	return withoutClaude(env)
}

// CleanEnv is parent without any secrets.env name and without any Anthropic
// or Claude variable: the environment for a Claude that runs on the CLI's
// own login and holds no secret. Drover chats run with it.
func CleanEnv(parent []string, secrets map[string]string) []string {
	return childEnv(parent, secrets, nil)
}

// withoutClaude drops every ANTHROPIC_* variable (API keys and auth tokens:
// ox runs Claude only on the CLI's own login, never on a key) and every
// CLAUDE* one but CLAUDE_CONFIG_DIR (a desktop thread's session ids, proxy
// and auth hand-off, which would run the agent on the app's login).
func withoutClaude(env []string) []string {
	var out []string
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "ANTHROPIC_") {
			continue
		}
		if strings.HasPrefix(name, "CLAUDE") && name != "CLAUDE_CONFIG_DIR" {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// ReadSecrets reads KEY=VALUE lines from a secrets.env file. A missing file
// is no secrets.
func ReadSecrets(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	secrets := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimPrefix(strings.TrimSpace(line), "export ")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			secrets[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return secrets, nil
}

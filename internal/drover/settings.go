package drover

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Drover's own Claude settings live in ~/.ox/drover/settings.json, apart
// from his user settings, so his desktop threads don't change. ox writes the
// file with the defaults below when it's missing and never rewrites it: his
// edits are kept. Each time a chat's claude starts, ox adds the floor (bypass
// mode off, the secret denies, no API key) and passes the result with
// --settings. Claude keeps only the last --settings it's given, so the floor
// has to be in the same file.

// settingsSchema lets an editor check the file as he edits it.
const settingsSchema = "https://json.schemastore.org/claude-code-settings.json"

// SettingsPath is Drover's settings file under oxHome.
func SettingsPath(oxHome string) string { return filepath.Join(oxHome, "drover", "settings.json") }

// readOnly is what Drover runs without a card. Each one only reads.
//
// Claude matches a rule against the command's text. A wildcard after a
// command that has writing subcommands (ox asks, ox journal) or a writing
// flag (ox now --mention) could hide the write behind quotes: `ox asks
// dr""op x` matches no rule naming drop, and the shell runs drop. So those
// get exact forms, or a wildcard after a flag none of their subcommands
// take, which makes any subcommand fail to parse. Commands with no writing
// subcommand or flag take any arguments.
//
// git's reads aren't here: Claude's own read-only check runs git status,
// log, diff and show with no card and holds back --output, which an allow
// rule would let through.
//
// Reads are allowed only in folders that hold no secrets. Claude's built-in
// grep -r and cat dir/* run with no card wherever reads are allowed, and
// they read past every deny rule; ~/.ox itself and the repos under it hold
// secrets.env, ox.yaml and .env files.
var readOnly = []string{
	"Bash(ox now)",
	"Bash(ox now --json)",
	"Bash(ox now --brief)",
	"Bash(ox now --all)",
	"Bash(ox asks)",
	"Bash(ox asks --json)",
	"Bash(ox asks --offline)",
	"Bash(ox asks --json --offline)",
	"Bash(ox journal)",
	"Bash(ox journal --json)",
	"Bash(ox journal --days *)",
	"Bash(ox journal status)",
	"Bash(ox journal status --json)",
	"Bash(ox reviews *)",
	"Bash(ox version)",
	"Bash(ox memory recall *)",
	"Bash(ox card list)",
	"Bash(ox card list --json)",
	"Bash(ox card list --all)",
	"Bash(ox card list --all --json)",
	"Bash(ox card show *)",
	"Bash(yoke ready *)",
	"Bash(yoke show *)",
	"Bash(yoke list *)",
	"Bash(yoke context *)",
	"Bash(gh pr view *)",
	"Bash(gh pr list *)",
	"Bash(gh pr checks *)",
	"Bash(gh pr diff *)",
	"Bash(gh issue view *)",
	"Bash(gh run view *)",
	"Bash(gh run list *)",
	"Read(~/.ox/journal/**)",
	"Read(~/.ox/asks/**)",
	"Read(~/.ox/reviews/**)",
	"Read(~/.ox/parked/**)",
	"Read(~/.ox/chats/**)",
	"Read(~/.ox/memory/**)",
	"Read(~/.ox/memory-check/**)",
	"Read(~/.ox/logs/**)",
	"Read(~/.ox/drover/**)",
	"Read(~/.ox/tracks.yaml)",
	"Read(~/.ox/stops.md)",
	"Read(~/.claude/projects/*/memory/**)",
	"Read(~/.claude/skills/**)",
}

// raises are the writes Drover makes without a card: raising a card is
// how it asks him, so a permission card first would ask twice. In a chat,
// ox card add refuses --text-file, which would read past the secret denies.
var raises = []string{
	"Bash(ox card add *)",
}

// writes always show a card, even if he widens an allow rule to cover them:
// every subcommand under an allowed command that changes something.
var writes = []string{
	"Bash(ox asks *drop*)",
	"Bash(ox asks *snooze*)",
	"Bash(ox asks *refresh*)",
	"Bash(ox journal *add*)",
	"Bash(ox journal *own-it*)",
	"Bash(ox journal *recap*)",
	"Bash(ox now *--mention*)",
	"Bash(ox card *answer*)",
	"Bash(ox card *edit*)",
	"Bash(ox card *withdraw*)",
	"Bash(ox card *snooze*)",
	"Bash(git log *--output*)",
	"Bash(git diff *--output*)",
	"Bash(git show *--output*)",
}

// secrets are refused, not asked: Drover says it can't read them. Claude
// applies them to the Read tool and to cat, head, tail, sed, grep and diff
// naming the file. A path starting // is from the root: in a --settings
// file, a pattern without ~ or // is relative to the chat's folder only.
var secrets = []string{
	"Read(~/.ox/secrets.env*)",
	"Read(~/.ox/ox.yaml*)",
	"Read(//**/.env)",
	"Read(//**/.env.*)",
	"Read(~/.ssh/**)",
	"Read(~/.aws/**)",
	"Read(~/.config/rclone/**)",
	"Read(~/.config/gh/**)",
	"Read(~/.config/gcloud/**)",
	"Read(~/.config/heimdall/**)",
	"Read(~/.docker/config.json)",
	"Read(~/.kube/**)",
	"Read(~/.terraform.d/**)",
	"Read(~/.netrc)",
	"Read(//**/*credentials*.json)",
	"Read(//**/.credentials*)",
	"Read(//**/.git-credentials)",
	"Read(//**/*token.json)",
	"Read(//**/*tokens.json)",
	"Read(//**/*.token)",
	"Read(//**/*.pem)",
}

// SettingsError is a settings file ox can't read as Claude settings.
type SettingsError struct {
	Path string
	Err  error
}

func (e *SettingsError) Error() string {
	return fmt.Sprintf("Drover's settings file %s isn't valid: %v", e.Path, e.Err)
}

func (e *SettingsError) Unwrap() error { return e.Err }

// defaultSettings is the file ox writes when there's none.
func defaultSettings() []byte {
	b, _ := json.MarshalIndent(map[string]any{
		"$schema": settingsSchema,
		"permissions": map[string]any{
			"allow": slices.Concat(readOnly, raises),
			"ask":   writes,
			"deny":  secrets,
		},
	}, "", "  ")
	return append(b, '\n')
}

// EnsureSettings returns his settings file, writing the defaults first when
// it's missing. An existing file is never rewritten.
func EnsureSettings(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err == nil {
		return b, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return os.ReadFile(path) // another chat wrote it first
	}
	if err != nil {
		return nil, err
	}
	b = defaultSettings()
	if _, err := f.Write(b); err != nil {
		f.Close()
		os.Remove(path)
		return nil, err
	}
	return b, f.Close()
}

// chatSettings is what a chat's claude runs with: his file plus the floor.
func chatSettings(path string) ([]byte, error) {
	b, err := EnsureSettings(path)
	if err != nil {
		return nil, err
	}
	var s map[string]any
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, &SettingsError{path, err}
	}
	if s == nil {
		return nil, &SettingsError{path, errors.New("it isn't a JSON object")}
	}
	if err := floor(s); err != nil {
		return nil, &SettingsError{path, err}
	}
	return json.MarshalIndent(s, "", "  ")
}

// floor adds what Drover always runs with, whatever his file says: bypass
// mode can't be turned on mid-chat, the secret denies are in place, and
// nothing hands Claude an API key.
func floor(s map[string]any) error {
	perms := map[string]any{}
	if raw, ok := s["permissions"]; ok && raw != nil {
		p, ok := raw.(map[string]any)
		if !ok {
			return errors.New(`"permissions" isn't an object`)
		}
		perms = p
	}
	deny, err := rules(perms["deny"])
	if err != nil {
		return fmt.Errorf(`"permissions.deny" %w`, err)
	}
	for _, r := range secrets {
		if !slices.Contains(deny, r) {
			deny = append(deny, r)
		}
	}
	perms["deny"] = deny
	perms["disableBypassPermissionsMode"] = "disable"
	s["permissions"] = perms
	delete(s, "apiKeyHelper")
	if env, ok := s["env"].(map[string]any); ok {
		for k := range env {
			if strings.HasPrefix(k, "ANTHROPIC_") || strings.HasPrefix(k, "CLAUDE") {
				delete(env, k)
			}
		}
	}
	return nil
}

// rules reads a list of permission rules.
func rules(raw any) ([]string, error) {
	if raw == nil {
		return nil, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, errors.New("isn't a list")
	}
	out := make([]string, 0, len(list))
	for _, v := range list {
		r, ok := v.(string)
		if !ok {
			return nil, errors.New("has a rule that isn't text")
		}
		out = append(out, r)
	}
	return out, nil
}

// Rules are the default rules: what runs without a card, what always asks,
// and what's refused.
func Rules() (allow, ask, deny []string) {
	return slices.Concat(readOnly, raises), slices.Clone(writes), slices.Clone(secrets)
}

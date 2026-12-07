package tracks

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// Limits on a new track's fields: a name fits a side-list line, a goal is
// one line.
const (
	nameMax = 40
	goalMax = 200
	termMax = 40
)

// Add appends a track to tracks.yaml as its last entry, lowest priority,
// leaving every byte already in the file as it was: comments, order and
// layout. It fills in Short from the name when it's empty and checks the
// file still reads back with the new track last and the others unchanged.
func Add(oxHome string, t Track) (Track, error) {
	before, err := os.ReadFile(Path(oxHome))
	if err != nil && !os.IsNotExist(err) {
		return Track{}, err
	}
	old, err := Load(oxHome)
	if err != nil {
		return Track{}, err
	}
	t, err = clean(t, old)
	if err != nil {
		return Track{}, err
	}
	entry, err := entryText(t, indentOf(before))
	if err != nil {
		return Track{}, err
	}
	after := appendEntry(before, entry)
	if err := check(after, old, t); err != nil {
		return Track{}, err
	}
	if err := os.MkdirAll(oxHome, 0o755); err != nil {
		return Track{}, err
	}
	tmp := Path(oxHome) + ".tmp"
	if err := os.WriteFile(tmp, after, 0o644); err != nil {
		return Track{}, err
	}
	return t, os.Rename(tmp, Path(oxHome))
}

// clean trims a new track's fields, checks them and picks its label.
func clean(t Track, old []Track) (Track, error) {
	t.Name = strings.Join(strings.Fields(t.Name), " ")
	t.Goal = strings.Join(strings.Fields(t.Goal), " ")
	if t.Name == "" {
		return Track{}, errors.New("give the track a name")
	}
	if utf8.RuneCountInString(t.Name) > nameMax {
		return Track{}, fmt.Errorf("keep the name under %d characters", nameMax)
	}
	if utf8.RuneCountInString(t.Goal) > goalMax {
		return Track{}, fmt.Errorf("keep the goal to one line, under %d characters", goalMax)
	}
	for _, o := range old {
		if strings.EqualFold(o.Name, t.Name) {
			return Track{}, fmt.Errorf("there's already a track called %s", o.Name)
		}
	}
	var terms []string
	seen := map[string]bool{}
	for _, m := range t.Match {
		m = strings.ToLower(strings.Join(strings.Fields(m), " "))
		if m == "" || seen[m] {
			continue
		}
		if utf8.RuneCountInString(m) > termMax {
			return Track{}, fmt.Errorf("keep each match term under %d characters", termMax)
		}
		seen[m] = true
		terms = append(terms, m)
	}
	if len(terms) == 0 {
		terms = []string{strings.ToLower(t.Name)}
	}
	t.Match = terms
	t.Short = label(t.Name, old)
	return t, nil
}

var notSlug = regexp.MustCompile(`[^a-z0-9]+`)

// label is a short, unused label for a new track: its first word, else its
// whole name, else either with a number.
func label(name string, old []Track) string {
	used := map[string]bool{"other": true, "today": true}
	for _, o := range old {
		used[o.Label()] = true
	}
	slug := func(s string) string { return strings.Trim(notSlug.ReplaceAllString(strings.ToLower(s), "-"), "-") }
	first := slug(strings.Fields(name)[0])
	whole := slug(name)
	for _, c := range []string{first, whole} {
		if c != "" && !used[c] {
			return c
		}
	}
	base := whole
	if base == "" {
		base = "track"
	}
	for n := 2; ; n++ {
		if c := fmt.Sprintf("%s-%d", base, n); !used[c] {
			return c
		}
	}
}

var entryLine = regexp.MustCompile(`(?m)^([ \t]*)- name:`)

// indentOf is the indent of the file's first entry, two spaces when it has
// none.
func indentOf(b []byte) string {
	if m := entryLine.FindSubmatch(b); m != nil {
		return string(m[1])
	}
	return "  "
}

// entryText is the track as tracks.yaml writes one: name, short, goal and
// match terms as a flow list, each value quoted only where YAML needs it.
func entryText(t Track, indent string) (string, error) {
	var b strings.Builder
	field := func(first bool, key string, v *yaml.Node) error {
		out, err := yaml.Marshal(v)
		if err != nil {
			return err
		}
		lead := indent + "  "
		if first {
			lead = indent + "- "
		}
		b.WriteString(lead + key + ": " + strings.TrimRight(string(out), "\n") + "\n")
		return nil
	}
	str := func(s string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Value: s} }
	if err := field(true, "name", str(t.Name)); err != nil {
		return "", err
	}
	if err := field(false, "short", str(t.Short)); err != nil {
		return "", err
	}
	if t.Goal != "" {
		if err := field(false, "goal", str(t.Goal)); err != nil {
			return "", err
		}
	}
	list := &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
	for _, m := range t.Match {
		list.Content = append(list.Content, str(m))
	}
	if err := field(false, "match", list); err != nil {
		return "", err
	}
	return b.String(), nil
}

// appendEntry adds the entry after the file's last line, a blank line
// between, starting the list when the file has none.
func appendEntry(before []byte, entry string) []byte {
	var out bytes.Buffer
	out.Write(before)
	if len(bytes.TrimSpace(before)) == 0 {
		out.Reset()
		out.WriteString("tracks:\n")
	} else {
		if !bytes.HasSuffix(before, []byte("\n")) {
			out.WriteByte('\n')
		}
		out.WriteByte('\n')
	}
	out.WriteString(entry)
	return out.Bytes()
}

// check reads the new text back: the old tracks unchanged, the new one last.
// Text after the list (another top-level key) fails here, and nothing is
// written.
func check(after []byte, old []Track, t Track) error {
	var f file
	if err := yaml.Unmarshal(after, &f); err != nil {
		return fmt.Errorf("tracks.yaml wouldn't read back with the new track: %w", err)
	}
	want := append(append([]Track{}, old...), t)
	if !reflect.DeepEqual(f.Tracks, want) {
		return errors.New("tracks.yaml has something after its list of tracks; add the track there by hand")
	}
	return nil
}

var levelLine = regexp.MustCompile(`^([ \t]+level:[ \t]*)([^#\n]*?)([ \t]+#.*)?$`)

// SetLevel sets one track's level in tracks.yaml, changing only its level
// line (or adding one under its name) and leaving every other byte as it
// was: comments, order and layout. It checks the file reads back with
// that track's level changed and nothing else.
func SetLevel(oxHome, label string, level Level) (Track, error) {
	if _, ok := ParseLevel(string(level)); !ok {
		return Track{}, fmt.Errorf("level %q is one of asks, ahead, after", level)
	}
	before, err := os.ReadFile(Path(oxHome))
	if err != nil {
		return Track{}, err
	}
	old, err := Load(oxHome)
	if err != nil {
		return Track{}, err
	}
	at := -1
	for i := range old {
		if old[i].Label() == label {
			at = i
		}
	}
	if at < 0 {
		return Track{}, fmt.Errorf("there's no track %q", label)
	}
	starts := entryLine.FindAllSubmatchIndex(before, -1)
	if len(starts) != len(old) {
		return Track{}, errors.New("tracks.yaml isn't laid out one `- name:` per track; set the level there by hand")
	}
	indent := string(before[starts[at][2]:starts[at][3]])
	from, to := starts[at][0], len(before)
	if at+1 < len(starts) {
		to = starts[at+1][0]
	}
	entry := string(before[from:to])
	lines := strings.SplitAfter(entry, "\n")
	done := false
	for i, l := range lines {
		body := strings.TrimRight(l, "\n")
		m := levelLine.FindStringSubmatch(body)
		if m == nil || !strings.HasPrefix(body, indent+"  level:") {
			continue
		}
		lines[i] = m[1] + string(level) + m[3] + strings.TrimPrefix(l, body)
		done = true
		break
	}
	if !done {
		first := lines[0]
		if !strings.HasSuffix(first, "\n") {
			first += "\n"
		}
		lines[0] = first + indent + "  level: " + string(level) + "\n"
	}
	after := append(append(append([]byte{}, before[:from]...), strings.Join(lines, "")...), before[to:]...)
	var f file
	if err := yaml.Unmarshal(after, &f); err != nil {
		return Track{}, fmt.Errorf("tracks.yaml wouldn't read back with the new level: %w", err)
	}
	want := append([]Track{}, old...)
	want[at].Level = level
	if !reflect.DeepEqual(f.Tracks, want) {
		return Track{}, errors.New("tracks.yaml wouldn't read back with only the level changed; set it there by hand")
	}
	tmp := Path(oxHome) + ".tmp"
	if err := os.WriteFile(tmp, after, 0o644); err != nil {
		return Track{}, err
	}
	if err := os.Rename(tmp, Path(oxHome)); err != nil {
		return Track{}, err
	}
	return want[at], nil
}

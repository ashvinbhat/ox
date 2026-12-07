package tracks

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestOfPicksFirstMatchingTrack(t *testing.T) {
	ts := []Track{
		{Name: "Durable agents", Match: []string{"durable", "redis", "valkey"}},
		{Name: "Reviews", Short: "review", Match: []string{"review"}},
		{Name: "ox", Match: []string{"ox"}},
	}
	cases := []struct {
		texts []string
		want  string
	}{
		{[]string{"Valkey clusters for durable turn streams (infra)"}, "durable"},
		{[]string{"Slack thread review"}, "review"},
		{[]string{"Durable chat turns PR watch", "review"}, "durable"},
		{[]string{"Test Zerodha Kite API connection"}, ""},
		{[]string{"Ox workflow and context management"}, "ox"},
		{[]string{"Clear the inbox"}, ""},
		{[]string{"Code reviewer prompts"}, "review"},
	}
	for _, c := range cases {
		got := ""
		if tr := Of(ts, c.texts...); tr != nil {
			got = tr.Label()
		}
		if got != c.want {
			t.Errorf("Of(%q) = %q, want %q", c.texts, got, c.want)
		}
	}
}

func TestLoad(t *testing.T) {
	home := t.TempDir()
	if ts, err := Load(home); err != nil || ts != nil {
		t.Fatalf("missing file: got %v, %v; want nil, nil", ts, err)
	}
	body := "tracks:\n  - name: Test layers\n    match: [golden, api-automation]\n"
	if err := os.WriteFile(Path(home), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	ts, err := Load(home)
	if err != nil || len(ts) != 1 || ts[0].Label() != "test" || len(ts[0].Match) != 2 {
		t.Fatalf("got %+v, %v", ts, err)
	}
}

func TestPickPrefersFiledThenGroupThenTerms(t *testing.T) {
	ts := []Track{
		{Name: "Durable agents", Short: "durable", Match: []string{"durable"}},
		{Name: "Delight", Match: []string{"delight"}},
		{Name: "ox", Match: []string{"ox"}},
	}
	cases := []struct {
		filed, group, text, want string
	}{
		{"ox", "Durable agents", "durable turns", "ox"},
		{"", "Durable agents", "ox serve", "durable"},
		{"", "durable AGENTS", "", "durable"},
		{"", "Delight champions", "ox", "delight"},
		{"", "Something else", "ox serve", "ox"},
		{"gone", "", "durable turns", "durable"},
		{"", "", "nothing here", ""},
	}
	for _, c := range cases {
		got := ""
		if tr := Pick(ts, c.filed, c.group, c.text); tr != nil {
			got = tr.Label()
		}
		if got != c.want {
			t.Errorf("Pick(%q, %q, %q) = %q, want %q", c.filed, c.group, c.text, got, c.want)
		}
	}
}

func TestAllFindsEveryMatchingTrack(t *testing.T) {
	ts := []Track{
		{Name: "Durable agents", Short: "durable", Match: []string{"durable"}},
		{Name: "Reviews", Short: "review", Match: []string{"review"}},
		{Name: "ox", Match: []string{"ox"}},
	}
	got := All(ts, "review the durable PR")
	if len(got) != 2 || got[0].Label() != "durable" || got[1].Label() != "review" {
		t.Fatalf("All = %v", got)
	}
	if got := All(ts, "lunch"); len(got) != 0 {
		t.Fatalf("All(lunch) = %v", got)
	}
}

// A new track goes on the end and every byte already in the file stays:
// comments, blank lines, flow lists.
func TestAddKeepsTheFileAsItWas(t *testing.T) {
	home := t.TempDir()
	body := "# Your workstreams. Order = priority.\n# Edit goals freely.\ntracks:\n  - name: On-call\n    short: oncall\n    goal: Every tag gets an answer.\n    match: [oncall, on-call]\n\n  - name: ox\n    short: ox\n    own: true\n    match: [ox] # the harness\n"
	if err := os.WriteFile(Path(home), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := Add(home, Track{Name: "  Bugs  ", Goal: "Every bug   he hears of gets a fix.", Match: []string{"Bug", " bugfix", "bug", "[api]", "a, b"}})
	if err != nil {
		t.Fatal(err)
	}
	if got.Short != "bugs" || got.Name != "Bugs" || got.Goal != "Every bug he hears of gets a fix." {
		t.Fatalf("Add = %+v", got)
	}
	b, _ := os.ReadFile(Path(home))
	if !strings.HasPrefix(string(b), body) {
		t.Fatalf("the old text changed:\n%s", b)
	}
	if !strings.Contains(string(b), "\n\n  - name: Bugs\n    short: bugs\n") {
		t.Fatalf("new entry not at the file's indent:\n%s", b)
	}
	ts, err := Load(home)
	if err != nil || len(ts) != 3 {
		t.Fatalf("Load = %+v, %v", ts, err)
	}
	want := []string{"bug", "bugfix", "[api]", "a, b"}
	if !reflect.DeepEqual(ts[2].Match, want) {
		t.Fatalf("match = %q, want %q", ts[2].Match, want)
	}
	if _, err := Add(home, Track{Name: "bugs"}); err == nil {
		t.Fatal("a second track with the same name went in")
	}
	if _, err := Add(home, Track{Name: " "}); err == nil {
		t.Fatal("a track with no name went in")
	}
}

func TestAddPicksAnUnusedLabel(t *testing.T) {
	home := t.TempDir()
	for _, name := range []string{"Bug triage", "Bug bash", "Other"} {
		if _, err := Add(home, Track{Name: name}); err != nil {
			t.Fatal(err)
		}
	}
	ts, _ := Load(home)
	var got []string
	for _, tr := range ts {
		got = append(got, tr.Label())
	}
	if want := []string{"bug", "bug-bash", "other-2"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("labels = %q, want %q", got, want)
	}
	if ts[0].Match[0] != "bug triage" {
		t.Fatalf("a track with no terms matches its name: %q", ts[0].Match)
	}
}

func TestAddRefusesTextAfterTheList(t *testing.T) {
	home := t.TempDir()
	body := "tracks:\n  - name: ox\n    match: [ox]\nother: 1\n"
	if err := os.WriteFile(Path(home), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Add(home, Track{Name: "Bugs"}); err == nil {
		t.Fatal("Add wrote into a file with a key after the list")
	}
	if b, _ := os.ReadFile(Path(home)); string(b) != body {
		t.Fatalf("file changed:\n%s", b)
	}
}

// A track's level is one line in tracks.yaml: set where it is, with its
// comment kept, or added under the track's name; every other byte stays.
func TestSetLevelKeepsTheFileAsItWas(t *testing.T) {
	home := t.TempDir()
	body := `# Ashvin's workstreams
tracks:
  - name: Onboarding   # the big one
    match: [linkedin, onboarding]
  - name: Reviews
    level: asks  # careful here
    match: [review]

  # quiet ones
  - name: Delight
    match: [delight]
`
	if err := os.WriteFile(Path(home), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := SetLevel(home, "reviews", After); err != nil {
		t.Fatal(err)
	}
	if _, err := SetLevel(home, "delight", Ahead); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(Path(home))
	want := strings.Replace(body, "level: asks  # careful here", "level: after  # careful here", 1)
	want = strings.Replace(want, "  - name: Delight\n", "  - name: Delight\n    level: ahead\n", 1)
	if string(b) != want {
		t.Fatalf("tracks.yaml =\n%s\nwant\n%s", b, want)
	}
	ts, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	if ts[0].LevelOf() != Asks || ts[1].LevelOf() != After || ts[2].LevelOf() != Ahead {
		t.Errorf("levels = %q %q %q", ts[0].LevelOf(), ts[1].LevelOf(), ts[2].LevelOf())
	}
	if _, err := SetLevel(home, "nope", Ahead); err == nil {
		t.Error("set a level on a track that isn't there")
	}
	if _, err := SetLevel(home, "reviews", "yolo"); err == nil {
		t.Error("set a level that isn't one")
	}
}

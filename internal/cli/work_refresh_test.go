package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/crew"
	"github.com/ashvinbhat/ox/internal/drover"
	"github.com/ashvinbhat/ox/internal/jobs"
)

// invalidToken is what yoke says when it sends its config's placeholder.
var invalidToken = errors.New("yoke sync: Error: read the tasks database: API token is invalid.")

// homeNamingToken is an ox home whose secrets.env names the Notion token.
func homeNamingToken(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "secrets.env"), []byte("export NOTION_TOKEN=ntn_test\nGH_TOKEN=x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return home
}

func lookupIn(env map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	}
}

// fakeRefresh counts the halves a refresh ran.
type fakeRefresh struct{ synced, kept int }

func (f *fakeRefresh) refresher(home string, noToken bool, syncErr error) (refresher, *bytes.Buffer) {
	var errOut bytes.Buffer
	return refresher{
		home:    home,
		noToken: noToken,
		sync:    func() (string, error) { f.synced++; return "", syncErr },
		keep:    func() error { f.kept++; return nil },
		out:     &bytes.Buffer{},
		errOut:  &errOut,
	}, &errOut
}

func TestNoNotionTokenOnlyWhereOxStrippedIt(t *testing.T) {
	home := homeNamingToken(t)
	for _, c := range []struct {
		name string
		home string
		env  map[string]string
		want bool
	}{
		{"desktop thread with the token", home, map[string]string{"NOTION_TOKEN": "ntn_test"}, false},
		{"secrets.env names it, env lost it", home, map[string]string{}, true},
		{"secrets.env names it, env has it empty", home, map[string]string{"NOTION_TOKEN": ""}, true},
		{"a Drover chat", home, map[string]string{"NOTION_TOKEN": "ntn_test", drover.ChatEnv: "ch1"}, true},
		{"a crew run", t.TempDir(), map[string]string{crew.RunEnv: "r1"}, true},
		{"no secrets.env, no token: yoke's own business", t.TempDir(), map[string]string{}, false},
	} {
		if got := noNotionToken(c.home, lookupIn(c.env)); got != c.want {
			t.Errorf("%s: noNotionToken = %v, want %v", c.name, got, c.want)
		}
	}
}

// A Drover chat's hook runs the refresh every few minutes with no Notion
// token: it must not run yoke sync, record an attempt or count a failure.
func TestStrippedSessionSkipsTheSyncWithoutAFailure(t *testing.T) {
	home := homeNamingToken(t)
	var f fakeRefresh
	r, _ := f.refresher(home, noNotionToken(home, lookupIn(map[string]string{drover.ChatEnv: "ch1"})), invalidToken)
	now := time.Date(2026, 12, 7, 12, 46, 0, 0, time.Local)
	for i := range 3 {
		if err := r.ifDue(now.Add(time.Duration(i) * 6 * time.Minute)); err != nil {
			t.Fatalf("refresh %d: %v", i, err)
		}
	}
	if f.synced != 0 {
		t.Errorf("yoke sync ran %d times in a session with no token", f.synced)
	}
	s := jobs.Load(home, jobTickets)
	if !s.LastAttempt.IsZero() || s.Failures != 0 || s.LastError != "" {
		t.Errorf("tickets job = %+v, want no attempt and no failure", s)
	}
	if p := jobProblems(home, now); len(p) != 0 {
		t.Errorf("brief problems = %q, want none", p)
	}
	log, _ := os.ReadFile(filepath.Join(home, "logs", "work.log"))
	if n := strings.Count(string(log), noTicketsSaid); n != 1 {
		t.Errorf("work.log says the skip %d times, want once a day:\n%s", n, log)
	}
	r.ifDue(now.Add(24 * time.Hour))
	log, _ = os.ReadFile(filepath.Join(home, "logs", "work.log"))
	if n := strings.Count(string(log), noTicketsSaid); n != 2 {
		t.Errorf("work.log says the skip %d times over two days, want twice", n)
	}
}

// A desktop thread or ox serve has the token: the sync runs, and its
// success clears a failure streak the stripped sessions left.
func TestSessionWithTheTokenSyncs(t *testing.T) {
	home := homeNamingToken(t)
	streak, _ := json.Marshal(jobs.Status{
		Name:        jobTickets,
		LastAttempt: time.Now().Add(-10 * time.Minute),
		LastSuccess: time.Now().Add(-2 * time.Hour),
		LastError:   invalidToken.Error(),
		Failures:    4,
	})
	os.MkdirAll(jobs.Dir(home), 0o755)
	if err := os.WriteFile(filepath.Join(jobs.Dir(home), jobTickets+".json"), streak, 0o644); err != nil {
		t.Fatal(err)
	}
	if p := jobProblems(home, time.Now()); len(p) != 1 || !strings.Contains(p[0], "ticket sync failed 4 times") {
		t.Fatalf("setup: brief problems = %q", p)
	}

	var f fakeRefresh
	r, _ := f.refresher(home, noNotionToken(home, lookupIn(map[string]string{"NOTION_TOKEN": "ntn_test"})), nil)
	if err := r.ifDue(time.Now()); err != nil {
		t.Fatal(err)
	}
	if f.synced != 1 {
		t.Fatalf("yoke sync ran %d times, want once", f.synced)
	}
	if s := jobs.Load(home, jobTickets); s.Failures != 0 || s.LastSuccess.IsZero() {
		t.Errorf("tickets job = %+v, want the streak cleared by a success", s)
	}
	if p := jobProblems(home, time.Now()); len(p) != 0 {
		t.Errorf("brief problems = %q, want none", p)
	}
}

// Keeping work in yoke needs no Notion: it runs when tickets are skipped,
// from the hook and by hand.
func TestKeepWorkRunsWhenTicketsAreSkipped(t *testing.T) {
	home := homeNamingToken(t)
	var f fakeRefresh
	r, _ := f.refresher(home, true, invalidToken)
	if err := r.ifDue(time.Now()); err != nil {
		t.Fatal(err)
	}
	if f.kept != 1 {
		t.Errorf("work kept %d times from the hook, want once", f.kept)
	}
	if s := jobs.Load(home, jobWork); s.LastSuccess.IsZero() {
		t.Errorf("work job = %+v, want a success", s)
	}

	r, errOut := f.refresher(home, true, invalidToken)
	if err := r.now(); err != nil {
		t.Fatal(err)
	}
	if f.kept != 2 || f.synced != 0 {
		t.Errorf("by hand: kept %d, synced %d; want the work kept and no sync", f.kept, f.synced)
	}
	if got := errOut.String(); !strings.Contains(got, "no Notion token") || strings.Contains(got, "invalid") {
		t.Errorf("by hand it said %q, want why tickets weren't synced", got)
	}
	if s := jobs.Load(home, jobTickets); !s.LastAttempt.IsZero() || s.Failures != 0 {
		t.Errorf("tickets job = %+v, want nothing noted", s)
	}
}

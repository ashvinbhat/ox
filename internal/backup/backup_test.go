package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

// fake is a box with ox and yoke data and a fake rclone whose remotes are
// folders under drive.
type fake struct {
	o     Options
	drive string // the folder behind the ox-backup: remote
	root  string // FAKE_RCLONE_ROOT
}

func newFake(t *testing.T) fake {
	t.Helper()
	base := t.TempDir()
	home := filepath.Join(base, "home")
	bin, err := filepath.Abs(filepath.Join("testdata", "rclone"))
	if err != nil {
		t.Fatal(err)
	}
	f := fake{
		o: Options{
			OxHome:   filepath.Join(home, ".ox"),
			YokeHome: filepath.Join(home, ".yoke"),
			Home:     home,
			Remote:   "ox-backup:",
			KeepDays: 30,
			Rclone:   bin,
		},
		root: filepath.Join(base, "rclone"),
	}
	f.drive = filepath.Join(f.root, "ox-backup")
	for _, d := range []string{f.o.OxHome, f.o.YokeHome, f.drive} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("FAKE_RCLONE_ROOT", f.root)
	t.Setenv("FAKE_RCLONE_REMOTES", "ox-backup=crypt ox-gdrive=drive")
	t.Setenv("FAKE_RCLONE_FAIL", "")
	return f
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// liveDB opens a WAL database with rows committed, and keeps it open the way
// yoke keeps yoke.db open.
func liveDB(t *testing.T, path string, rows int) *sql.DB {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", sqliteURI(path, "_pragma=journal_mode(wal)&_pragma=busy_timeout(5000)"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(2)
	mustExec(t, db, "CREATE TABLE IF NOT EXISTS t (x TEXT)")
	for i := range rows {
		mustExec(t, db, "INSERT INTO t VALUES (?)", "row"+string(rune('a'+i%26)))
	}
	return db
}

func mustExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func count(t *testing.T, path string) int {
	t.Helper()
	db, err := sql.Open("sqlite", sqliteURI(path, "mode=ro"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow("SELECT count(*) FROM t").Scan(&n); err != nil {
		t.Fatalf("count %s: %v", path, err)
	}
	return n
}

func paths(p Plan) []string {
	var out []string
	for _, it := range p.Items {
		out = append(out, it.Path)
	}
	return out
}

// tarEntries reads every entry of a tar.gz into name → body.
func tarEntries(t *testing.T, archive string) map[string]string {
	t.Helper()
	f, err := os.Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	out := map[string]string{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		out[hdr.Name] = string(b)
	}
}

func TestSecretsNeverGoUp(t *testing.T) {
	f := newFake(t)
	ox, home := f.o.OxHome, f.o.Home
	write(t, filepath.Join(ox, "secrets.env"), "SLACK_TOKEN=xoxb-live-secret\n")
	write(t, filepath.Join(ox, "journal", "2026-12-01.md"), "### 10:00 · ox · drover\n- Decided: hourly backups\n")
	write(t, filepath.Join(ox, "journal", ".env"), "KEY=env-file-secret\n")
	write(t, filepath.Join(ox, "journal", "prod.env"), "KEY=env-file-secret\n")
	write(t, filepath.Join(ox, "journal", "api-token.md"), "token-file-secret\n")
	write(t, filepath.Join(ox, "journal", "Google_Credentials.json"), "credential-file-secret\n")
	write(t, filepath.Join(ox, "journal", "secret-notes", "plan.md"), "secret-dir-secret\n")
	write(t, filepath.Join(ox, "tracks.yaml"), "tracks:\n  - name: ox\n")
	write(t, filepath.Join(ox, "ox.yaml"), `agent: claude
slack_webhook_url: https://hooks.slack.com/services/T0/B0/webhook-secret
feedback_password: password-secret
memory:
    embeddings:
        provider: voyage
        api_key_env: VOYAGE_API_KEY
mcp:
    extra:
        notion:
            headers:
                Authorization: Bearer header-secret
`)
	liveDB(t, filepath.Join(f.o.YokeHome, "yoke.db"), 3)
	liveDB(t, filepath.Join(ox, "memory.db"), 3)
	liveDB(t, filepath.Join(home, "data", "app.db"), 3)
	liveDB(t, filepath.Join(home, "data", "secret-store.db"), 3)
	liveDB(t, filepath.Join(home, ".tokens", "x.db"), 3)
	f.o.Databases = []string{"~/data/app.db", "~/data/secret-store.db", "~/.tokens/x.db"}

	p, err := Build(f.o)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"extra/1-app.db",
		"ox/journal/2026-12-01.md",
		"ox/memory.db",
		"ox/ox.yaml",
		"ox/tracks.yaml",
		"yoke/yoke.db",
	}
	if got := paths(p); !reflect.DeepEqual(got, want) {
		t.Fatalf("planned %q\nwant    %q", got, want)
	}
	var left []string
	for _, s := range p.Left {
		rel, _ := filepath.Rel(home, s.Src)
		left = append(left, rel)
	}
	sort.Strings(left)
	wantLeft := []string{
		".ox/journal/.env",
		".ox/journal/Google_Credentials.json",
		".ox/journal/api-token.md",
		".ox/journal/prod.env",
		".ox/journal/secret-notes",
		".tokens/x.db",
		"data/secret-store.db",
	}
	if !reflect.DeepEqual(left, wantLeft) {
		t.Errorf("left out %q\nwant     %q", left, wantLeft)
	}

	dir := t.TempDir()
	if _, err := Snapshot(p, filepath.Join(dir, "s"), time.Now()); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(dir, "a.tar.gz")
	if err := Pack(filepath.Join(dir, "s"), archive); err != nil {
		t.Fatal(err)
	}
	entries := tarEntries(t, archive)
	var names []string
	for name, body := range entries {
		names = append(names, name)
		for _, s := range []string{"xoxb-live", "env-file-secret", "token-file-secret", "credential-file-secret",
			"secret-dir-secret", "webhook-secret", "password-secret", "header-secret"} {
			if strings.Contains(body, s) {
				t.Errorf("%s carries %q", name, s)
			}
		}
	}
	sort.Strings(names)
	if want := append([]string{ManifestName}, want...); !reflect.DeepEqual(names, sortedCopy(want)) {
		t.Errorf("archive holds %q\nwant        %q", names, sortedCopy(want))
	}
	oxYAML := entries["ox/ox.yaml"]
	for _, keep := range []string{"api_key_env: VOYAGE_API_KEY", "provider: voyage", "agent: claude"} {
		if !strings.Contains(oxYAML, keep) {
			t.Errorf("ox.yaml lost %q:\n%s", keep, oxYAML)
		}
	}
	var blanked []string
	for _, it := range p.Items {
		if it.Path == "ox/ox.yaml" {
			blanked = it.Blank
		}
	}
	if want := []string{"slack_webhook_url", "feedback_password", "mcp.extra.notion.headers.Authorization"}; !reflect.DeepEqual(blanked, want) {
		t.Errorf("blanked %q, want %q", blanked, want)
	}
}

func sortedCopy(s []string) []string {
	out := append([]string(nil), s...)
	sort.Strings(out)
	return out
}

func TestSnapshotOfALiveDatabase(t *testing.T) {
	for _, mode := range []string{"wal", "delete"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "live.db")
			db, err := sql.Open("sqlite", sqliteURI(src, "_pragma=journal_mode("+mode+")&_pragma=busy_timeout(5000)"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			mustExec(t, db, "CREATE TABLE t (x TEXT)")
			for range 50 {
				mustExec(t, db, "INSERT INTO t VALUES ('committed')")
			}
			// A writer mid-transaction, as yoke may be while the hook runs.
			tx, err := db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec("INSERT INTO t VALUES ('uncommitted')"); err != nil {
				t.Fatal(err)
			}
			dst := filepath.Join(dir, "snap.db")
			if err := vacuumInto(src, dst); err != nil {
				t.Fatalf("snapshot while a write is open: %v", err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatalf("the writer's commit after the snapshot: %v", err)
			}
			if n := count(t, dst); n != 50 {
				t.Errorf("snapshot has %d rows, want the 50 committed", n)
			}
			if n := count(t, src); n != 51 {
				t.Errorf("live database has %d rows after its commit, want 51", n)
			}
		})
	}
}

func TestRunAndRestoreRoundTrip(t *testing.T) {
	f := newFake(t)
	ox := f.o.OxHome
	yoke := liveDB(t, filepath.Join(f.o.YokeHome, "yoke.db"), 10)
	liveDB(t, filepath.Join(ox, "memory.db"), 4)
	write(t, filepath.Join(ox, "journal", "2026-12-02.md"), "backed up\n")
	write(t, filepath.Join(ox, "ox.yaml"), "agent: claude\nfeedback_password: password-secret\n")

	now := time.Now()
	day := 24 * time.Hour
	old := filepath.Join(f.drive, "ox-backup-20261001T000000Z.tar.gz")
	recent := filepath.Join(f.drive, "ox-backup-20261120T000000Z.tar.gz")
	notOurs := filepath.Join(f.drive, "notes.txt")
	for p, age := range map[string]time.Duration{old: 40 * day, recent: 12 * day, notOurs: 40 * day} {
		write(t, p, "x")
		if err := os.Chtimes(p, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}

	last, err := Run(context.Background(), f.o, now)
	if err != nil {
		t.Fatal(err)
	}
	if last.Archive != ArchiveName(now) || last.Files != 4 || last.Bytes == 0 {
		t.Errorf("run = %+v, want %s with 4 files", last, ArchiveName(now))
	}
	if got, ok := LoadLast(ox); !ok || got.Archive != last.Archive {
		t.Errorf("last.json = %+v, %v; want %s", got, ok, last.Archive)
	}
	for p, want := range map[string]bool{filepath.Join(f.drive, last.Archive): true, old: false, recent: true, notOurs: true} {
		if _, err := os.Stat(p); (err == nil) != want {
			t.Errorf("%s on the remote: %v, want present=%v", filepath.Base(p), err, want)
		}
	}
	if entries, _ := os.ReadDir(StagingDir(ox)); len(entries) != 0 {
		t.Errorf("staging not cleared: %v", entries)
	}

	// The live data moves on after the backup.
	mustExec(t, yoke, "INSERT INTO t VALUES ('after')")
	write(t, filepath.Join(ox, "journal", "2026-12-02.md"), "changed since\n")

	to := filepath.Join(t.TempDir(), "restore")
	res, err := Restore(context.Background(), f.o, RestoreOptions{To: to}, now)
	if err != nil {
		t.Fatal(err)
	}
	if res.Archive != last.Archive || res.Files != 4 || len(res.Replaced) != 0 {
		t.Errorf("restore = %+v", res)
	}
	if n := count(t, filepath.Join(to, "yoke", "yoke.db")); n != 10 {
		t.Errorf("restored yoke.db has %d rows, want 10", n)
	}
	if b, _ := os.ReadFile(filepath.Join(to, "ox", "journal", "2026-12-02.md")); string(b) != "backed up\n" {
		t.Errorf("restored journal = %q", b)
	}
	if n := count(t, filepath.Join(f.o.YokeHome, "yoke.db")); n != 11 {
		t.Errorf("live yoke.db has %d rows after a restore without --replace, want 11", n)
	}
	if b, _ := os.ReadFile(filepath.Join(ox, "journal", "2026-12-02.md")); string(b) != "changed since\n" {
		t.Errorf("live journal touched without --replace: %q", b)
	}

	yoke.Close() // stop yoke before a --replace
	res, err = Restore(context.Background(), f.o, RestoreOptions{To: filepath.Join(t.TempDir(), "r2"), Replace: true}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Replaced) != 4 {
		t.Fatalf("replaced %+v, want 4 files", res.Replaced)
	}
	liveYoke := filepath.Join(f.o.YokeHome, "yoke.db")
	if n := count(t, liveYoke); n != 10 {
		t.Errorf("yoke.db after --replace has %d rows, want the backup's 10", n)
	}
	if n := count(t, liveYoke+".bak"); n != 11 {
		t.Errorf("yoke.db.bak has %d rows, want the replaced 11", n)
	}
	if b, _ := os.ReadFile(filepath.Join(ox, "journal", "2026-12-02.md.bak")); string(b) != "changed since\n" {
		t.Errorf("journal .bak = %q, want the replaced file", b)
	}
	b, _ := os.ReadFile(filepath.Join(ox, "ox.yaml"))
	if strings.Contains(string(b), "password-secret") || !strings.Contains(string(b), "agent: claude") {
		t.Errorf("ox.yaml after --replace = %q, want the backup's, password blank", b)
	}
	for _, r := range res.Replaced {
		if r.Live == filepath.Join(ox, "ox.yaml") && !reflect.DeepEqual(r.Blank, []string{"feedback_password"}) {
			t.Errorf("ox.yaml came back with %q blank, want feedback_password", r.Blank)
		}
	}
}

func TestRunSendsNothingUnlessTheRemoteIsCrypt(t *testing.T) {
	f := newFake(t)
	liveDB(t, filepath.Join(f.o.OxHome, "memory.db"), 1)

	t.Setenv("FAKE_RCLONE_REMOTES", "ox-backup=drive")
	if _, err := Run(context.Background(), f.o, time.Now()); err == nil || !strings.Contains(err.Error(), "not crypt") {
		t.Errorf("a drive remote: %v, want refused as not crypt", err)
	}
	t.Setenv("FAKE_RCLONE_REMOTES", "ox-gdrive=drive")
	if _, err := Run(context.Background(), f.o, time.Now()); !errors.Is(err, ErrNotSetUp) {
		t.Errorf("no remote: %v, want ErrNotSetUp", err)
	}
	if entries, _ := os.ReadDir(f.drive); len(entries) != 0 {
		t.Errorf("uploaded %v to a remote that isn't crypt", entries)
	}
	if _, ok := LoadLast(f.o.OxHome); ok {
		t.Error("last.json written for a run that sent nothing")
	}
}

func TestAFailedUploadPrunesNothingAndClearsStaging(t *testing.T) {
	f := newFake(t)
	liveDB(t, filepath.Join(f.o.OxHome, "memory.db"), 1)
	old := filepath.Join(f.drive, "ox-backup-20261001T000000Z.tar.gz")
	write(t, old, "x")
	then := time.Now().Add(-40 * 24 * time.Hour)
	if err := os.Chtimes(old, then, then); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_RCLONE_FAIL", "copyto")
	_, err := Run(context.Background(), f.o, time.Now())
	if err == nil || !strings.Contains(err.Error(), "Failed to copyto: fake failure") {
		t.Fatalf("err = %v, want rclone's last line without its date", err)
	}
	if _, err := os.Stat(old); err != nil {
		t.Errorf("an old copy was pruned after a failed upload: %v", err)
	}
	if entries, _ := os.ReadDir(StagingDir(f.o.OxHome)); len(entries) != 0 {
		t.Errorf("staging not cleared after a failure: %v", entries)
	}
}

func TestRestoreNeverWritesIntoAFolderInUse(t *testing.T) {
	f := newFake(t)
	liveDB(t, filepath.Join(f.o.OxHome, "memory.db"), 1)
	if _, err := Run(context.Background(), f.o, time.Now()); err != nil {
		t.Fatal(err)
	}
	to := t.TempDir()
	write(t, filepath.Join(to, "ox", "memory.db"), "mine")
	if _, err := Restore(context.Background(), f.o, RestoreOptions{To: to}, time.Now()); err == nil || !strings.Contains(err.Error(), "isn't empty") {
		t.Errorf("restore into a folder with files: %v, want refused", err)
	}
	if b, _ := os.ReadFile(filepath.Join(to, "ox", "memory.db")); string(b) != "mine" {
		t.Errorf("a file in --to was overwritten: %q", b)
	}
}

func TestPickTakesTheNewestAtOrBefore(t *testing.T) {
	names := []string{
		"ox-backup-20261202T090000Z.tar.gz",
		"ox-backup-20261201T090000Z.tar.gz",
		"ox-backup-20261202T100000Z.tar.gz",
		"notes.txt",
	}
	at := func(s string) time.Time {
		t, _ := time.Parse(time.RFC3339, s)
		return t
	}
	for _, c := range []struct {
		at   time.Time
		want string
	}{
		{time.Time{}, "ox-backup-20261202T100000Z.tar.gz"},
		{at("2026-12-02T09:30:00Z"), "ox-backup-20261202T090000Z.tar.gz"},
		{at("2026-12-02T09:00:00Z"), "ox-backup-20261202T090000Z.tar.gz"},
		{at("2026-12-01T23:00:00Z"), "ox-backup-20261201T090000Z.tar.gz"},
	} {
		if got, _, err := pick(names, c.at); err != nil || got != c.want {
			t.Errorf("pick at %v = %s, %v; want %s", c.at, got, err, c.want)
		}
	}
	if _, _, err := pick(names, at("2026-11-30T00:00:00Z")); err == nil || !strings.Contains(err.Error(), "the oldest is from") {
		t.Errorf("before every backup: %v, want an error naming the oldest", err)
	}
	if _, _, err := pick([]string{"notes.txt"}, time.Time{}); err == nil {
		t.Error("no archives: want an error")
	}
}

func TestUnpackRefusesEntriesOutsideTheFolder(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "evil.tar.gz")
	out, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(out)
	tw := tar.NewWriter(gz)
	body := []byte("pwned")
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "../escaped", Mode: 0o600, Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	tw.Write(body)
	tw.Close()
	gz.Close()
	out.Close()

	to := filepath.Join(dir, "to")
	if _, err := Unpack(archive, to); err == nil {
		t.Error("an entry outside the folder was unpacked")
	}
	if _, err := os.Stat(filepath.Join(dir, "escaped")); !os.IsNotExist(err) {
		t.Errorf("escaped file written: %v", err)
	}
}

func TestLivePathKeepsRestoresInTheirFolder(t *testing.T) {
	o := Options{OxHome: "/h/.ox", YokeHome: "/h/.yoke", Home: "/h"}
	for _, c := range []struct {
		it   Item
		want string
	}{
		{Item{Path: "ox/journal/a.md"}, "/h/.ox/journal/a.md"},
		{Item{Path: "yoke/yoke.db"}, "/h/.yoke/yoke.db"},
		{Item{Path: "extra/1-app.db", Origin: "~/data/app.db"}, "/h/data/app.db"},
	} {
		if got, err := livePath(o, c.it); err != nil || got != c.want {
			t.Errorf("livePath(%s) = %s, %v; want %s", c.it.Path, got, err, c.want)
		}
	}
	for _, it := range []Item{{Path: "ox/../../etc/passwd"}, {Path: "extra/1-x.db", Origin: "data/x.db"}, {Path: "other/x"}} {
		if got, err := livePath(o, it); err == nil {
			t.Errorf("livePath(%+v) = %s, want refused", it, got)
		}
	}
}

// TestRealRclone runs a backup and a restore through rclone itself, over a
// crypt remote on a local folder, when rclone is installed.
func TestRealRclone(t *testing.T) {
	bin, err := exec.LookPath("rclone")
	if err != nil {
		t.Skip("rclone isn't installed")
	}
	f := newFake(t)
	f.o.Rclone = bin
	f.o.Remote = "oxtest:"
	t.Setenv("HOME", f.o.Home)
	t.Setenv("RCLONE_CONFIG", filepath.Join(f.o.Home, "rclone.conf"))
	obscured, err := exec.Command(bin, "obscure", "test-password").Output()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("RCLONE_CONFIG_OXTEST_TYPE", "crypt")
	t.Setenv("RCLONE_CONFIG_OXTEST_REMOTE", f.drive)
	t.Setenv("RCLONE_CONFIG_OXTEST_PASSWORD", strings.TrimSpace(string(obscured)))

	liveDB(t, filepath.Join(f.o.YokeHome, "yoke.db"), 5)
	write(t, filepath.Join(f.o.OxHome, "journal", "2026-12-02.md"), "plaintext-journal-line\n")
	if err := CheckSetup(context.Background(), f.o); err != nil {
		t.Fatalf("setup check: %v", err)
	}
	now := time.Now()
	old, recent := ArchiveName(now.Add(-40*24*time.Hour)), ArchiveName(now.Add(-10*24*time.Hour))
	for name, age := range map[string]time.Duration{old: 40, recent: 10} {
		stamp := now.Add(-age * 24 * time.Hour).UTC().Format("2006-01-02T15:04:05")
		if out, err := exec.Command(bin, "touch", "--timestamp", stamp, "oxtest:"+name).CombinedOutput(); err != nil {
			t.Fatalf("rclone touch: %v: %s", err, out)
		}
	}
	last, err := Run(context.Background(), f.o, now)
	if err != nil {
		t.Fatal(err)
	}
	names, err := rclone{bin: bin}.list(context.Background(), f.o.Remote)
	sort.Strings(names)
	if want := []string{recent, last.Archive}; err != nil || !reflect.DeepEqual(names, want) {
		t.Errorf("remote holds %q, %v; want %q: the 40-day copy pruned", names, err, want)
	}
	entries, err := os.ReadDir(f.drive)
	if err != nil || len(entries) != 2 {
		t.Fatalf("remote folder holds %v, %v; want two encrypted files", entries, err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), "ox-backup") {
			t.Errorf("file name %s went up in plain text", e.Name())
		}
	}
	to := filepath.Join(t.TempDir(), "restore")
	res, err := Restore(context.Background(), f.o, RestoreOptions{To: to}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if res.Archive != last.Archive {
		t.Errorf("restored %s, want %s", res.Archive, last.Archive)
	}
	if n := count(t, filepath.Join(to, "yoke", "yoke.db")); n != 5 {
		t.Errorf("restored yoke.db has %d rows, want 5", n)
	}
	if b, _ := os.ReadFile(filepath.Join(to, "ox", "journal", "2026-12-02.md")); string(b) != "plaintext-journal-line\n" {
		t.Errorf("restored journal = %q", b)
	}
}

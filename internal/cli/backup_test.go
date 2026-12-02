package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/ashvinbhat/ox/internal/config"
	"github.com/ashvinbhat/ox/internal/jobs"
)

func backupHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("YOKE_HOME", "")
	t.Setenv("OX_BACKUP_REMOTE", "")
	t.Setenv("OX_BACKUP_KEEP_DAYS", "")
	t.Setenv("RCLONE_CONFIG", filepath.Join(home, "rclone.conf"))
	t.Setenv("PATH", t.TempDir()) // no rclone: the dry run never needs it
	c, e := cfg, cfgErr
	t.Cleanup(func() { cfg, cfgErr = c, e })
	return home
}

func put(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBackupDryRunListsTheRightFilesAndNoSecret(t *testing.T) {
	home := backupHome(t)
	ox := filepath.Join(home, ".ox")
	cfg, cfgErr = &config.Config{Home: ox, Backup: config.BackupConfig{Databases: []string{"~/data/app.db", "~/data/secrets.db"}}}, nil
	put(t, filepath.Join(home, ".yoke", "yoke.db"), "db")
	put(t, filepath.Join(home, ".yoke", ".env"), "YOKE_KEY=1")
	put(t, filepath.Join(home, "data", "app.db"), "db")
	put(t, filepath.Join(home, "data", "secrets.db"), "db")
	put(t, filepath.Join(ox, "memory.db"), "db")
	put(t, filepath.Join(ox, "secrets.env"), "KEY=1")
	put(t, filepath.Join(ox, "journal", "2026-12-01.md"), "day")
	put(t, filepath.Join(ox, "journal", ".env"), "KEY=1")
	put(t, filepath.Join(ox, "ox.yaml"), "agent: claude\nfeedback_password: hunter2\n")

	defer func() { backupDryRun = false }()
	backupDryRun = true
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	if err := runBackup(cmd, nil); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	sent, left, _ := strings.Cut(got, "Left out:")
	for _, want := range []string{
		"to ox-backup:, then delete copies there older than 30 days",
		"~/.yoke/yoke.db", "~/.ox/memory.db", "~/data/app.db",
		"~/.ox/journal/2026-12-01.md",
		"~/.ox/ox.yaml", "goes up with feedback_password blank",
	} {
		if !strings.Contains(sent, want) {
			t.Errorf("dry run lacks %q:\n%s", want, got)
		}
	}
	for _, secret := range []string{"secrets.env", "secrets.db", ".env", "hunter2"} {
		if strings.Contains(sent, secret) {
			t.Errorf("dry run would send %q:\n%s", secret, got)
		}
	}
	for _, want := range []string{"~/.ox/journal/.env", "~/data/secrets.db"} {
		if !strings.Contains(left, want) {
			t.Errorf("dry run doesn't say it leaves out %q:\n%s", want, got)
		}
	}
	if !strings.Contains(got, "Not set up yet: rclone isn't installed") {
		t.Errorf("dry run without rclone doesn't say so:\n%s", got)
	}
}

func TestBackupOptionsTakeEnvOverOxYAML(t *testing.T) {
	home := backupHome(t)
	cfg, cfgErr = &config.Config{Home: filepath.Join(home, ".ox"), Backup: config.BackupConfig{Remote: "file-remote:", KeepDays: 7}}, nil
	o, err := backupOptions()
	if err != nil {
		t.Fatal(err)
	}
	if o.Remote != "file-remote:" || o.KeepDays != 7 || o.YokeHome != filepath.Join(home, ".yoke") {
		t.Errorf("from ox.yaml: %+v", o)
	}
	yoke := filepath.Join(home, "elsewhere")
	t.Setenv("YOKE_HOME", yoke)
	t.Setenv("OX_BACKUP_REMOTE", "env-remote:sub")
	t.Setenv("OX_BACKUP_KEEP_DAYS", "3")
	if o, err = backupOptions(); err != nil || o.Remote != "env-remote:sub" || o.KeepDays != 3 || o.YokeHome != yoke {
		t.Errorf("from env: %+v, %v", o, err)
	}
	t.Setenv("OX_BACKUP_KEEP_DAYS", "a month")
	if _, err := backupOptions(); err == nil {
		t.Error("OX_BACKUP_KEEP_DAYS=a month: want an error")
	}

	t.Setenv("OX_BACKUP_REMOTE", "")
	t.Setenv("OX_BACKUP_KEEP_DAYS", "")
	t.Setenv("OX_HOME", filepath.Join(home, ".ox"))
	cfg, cfgErr = nil, errors.New("ox not initialized")
	if o, err = backupOptions(); err != nil || o.OxHome != filepath.Join(home, ".ox") || o.Remote != "ox-backup:" || o.KeepDays != 30 {
		t.Errorf("without ox.yaml: %+v, %v; want the defaults, for a restore on a fresh box", o, err)
	}
}

func TestParseRestoreAtReadsLocalTime(t *testing.T) {
	for in, want := range map[string]time.Time{
		"2026-12-02 15:04":          time.Date(2026, 12, 2, 15, 4, 0, 0, time.Local),
		"2026-12-02T15:04:05":       time.Date(2026, 12, 2, 15, 4, 5, 0, time.Local),
		"2026-12-02":                time.Date(2026, 12, 2, 23, 59, 59, 0, time.Local),
		"2026-12-02T09:00:00+05:30": time.Date(2026, 12, 2, 3, 30, 0, 0, time.UTC),
	} {
		if got, err := parseRestoreAt(in); err != nil || !got.Equal(want) {
			t.Errorf("parseRestoreAt(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	if _, err := parseRestoreAt("yesterday"); err == nil {
		t.Error("parseRestoreAt(yesterday): want an error")
	}
}

func TestAFailingBackupIsAnOxProblem(t *testing.T) {
	home := t.TempDir()
	err := errors.New("rclone has no remote named ox-backup: backups aren't set up")
	jobs.Note(home, jobBackup, err)
	jobs.Note(home, jobBackup, err)
	want := []string{"The backup failed 2 times in a row: rclone has no remote named ox-backup: backups aren't set up"}
	if got := jobProblems(home, time.Now()); !reflect.DeepEqual(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

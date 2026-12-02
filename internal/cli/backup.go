package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ashvinbhat/ox/internal/backup"
	"github.com/ashvinbhat/ox/internal/config"
	"github.com/ashvinbhat/ox/internal/jobs"
	"github.com/ashvinbhat/ox/internal/livepath"
)

const jobBackup = "backup"

// The hook runs the backup hourly. A run is a few MB up to Drive; ten minutes
// leaves room for a slow network.
const (
	backupEvery = time.Hour
	backupLimit = 10 * time.Minute
)

var (
	backupDryRun   bool
	backupIfDue    bool
	restoreLatest  bool
	restoreAt      string
	restoreTo      string
	restoreReplace bool
)

var backupCmd = &cobra.Command{
	Use:   "backup",
	Short: "Hourly encrypted backups of ox's and yoke's data to your Google Drive",
	Long: `Backs up yoke.db, memory.db, learnings.db, the databases ox.yaml's
backup.databases lists, the journal, tracks.yaml and ox.yaml. Databases are
snapshot with VACUUM INTO while in use, packed into one tar.gz and uploaded
with rclone to a crypt remote (ox-backup: by default) over your personal
Google Drive. Copies older than 30 days are deleted there.

Never backed up: secrets.env, or anything named *secret*, *credential*,
*token* or .env. YAML values under secret-looking keys (ox.yaml's
slack_webhook_url, feedback_password) go up blank.

Config: ox.yaml's backup.remote, backup.keep_days and backup.databases;
OX_BACKUP_REMOTE and OX_BACKUP_KEEP_DAYS override them. YOKE_HOME moves yoke.db.`,
}

var backupRunCmd = &cobra.Command{
	Use:   "run",
	Short: "Snapshot, pack, upload and prune",
	Long: `Takes one backup: checks the remote is crypt, snapshots into
~/.ox/backups/staging/<time>/, packs it, uploads it, deletes remote copies
older than keep_days, then clears staging. Each run is logged to
~/.ox/logs/backup.log.

The hook runs it with --if-due: hourly, and a failure twice in a row shows as
an "ox problem:" line. --dry-run lists what would go up and sends nothing.`,
	Args:         cobra.NoArgs,
	SilenceUsage: true,
	RunE:         runBackup,
}

var backupStatusCmd = &cobra.Command{
	Use:          "status",
	Short:        "When the last backup ran, and how it went",
	Args:         cobra.NoArgs,
	SilenceUsage: true,
	RunE:         runBackupStatus,
}

var backupRestoreCmd = &cobra.Command{
	Use:   "restore --latest|--at <time> --to <dir> [--replace]",
	Short: "Download a backup and unpack it, and with --replace put it back live",
	Long: `Downloads a backup, decrypts it (the crypt remote does) and unpacks it into
--to, which must be empty or new: ox/ holds ~/.ox's files, yoke/ holds yoke.db,
extra/ the extra databases, manifest.json says where each goes.

Live files are never touched unless --replace is given. With it, each file is
put back where it lives (OX_HOME, YOKE_HOME, an extra database's path) and the
file it replaces is kept beside it as <name>.bak. Stop yoke and ox before a
--replace: a database is swapped whole, its -wal and -shm moved aside.

--at takes the newest backup at or before a local time: 2026-12-02 15:04,
2026-12-02T15:04, RFC 3339, or a date (its end).`,
	Args:         cobra.NoArgs,
	SilenceUsage: true,
	RunE:         runBackupRestore,
}

var backupSetupCmd = &cobra.Command{
	Use:   "setup",
	Short: "Check rclone and the backup remote, or print the steps to set them up",
	Long: `Checks that rclone runs, that the backup remote is an rclone crypt remote,
and that it answers. When something is missing it prints the steps: a Google
OAuth client of your own, the Drive remote (your Google sign-in, in a browser)
and the crypt remote over it. ox never signs in for you and never sees the
passwords.`,
	Args:         cobra.NoArgs,
	SilenceUsage: true,
	RunE:         runBackupSetup,
}

// backupOptions reads ox.yaml's backup section and the env. Without an
// ox.yaml it runs on the defaults, so a restore works on a fresh box.
func backupOptions() (backup.Options, error) {
	home, err := livepath.Home()
	if err != nil {
		return backup.Options{}, err
	}
	o := backup.Options{Home: home, Rclone: "rclone"}
	if cfg != nil && cfgErr == nil {
		o.OxHome = cfg.Home
		o.Remote, o.KeepDays, o.Databases = cfg.Backup.Remote, cfg.Backup.KeepDays, cfg.Backup.Databases
	} else if o.OxHome, err = config.ResolveHome(); err != nil {
		return o, err
	}
	if v := os.Getenv("YOKE_HOME"); v != "" {
		o.YokeHome = livepath.Guard(v)
	} else {
		o.YokeHome = filepath.Join(home, ".yoke")
	}
	if v := os.Getenv("OX_BACKUP_REMOTE"); v != "" {
		o.Remote = v
	}
	if v := os.Getenv("OX_BACKUP_KEEP_DAYS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return o, fmt.Errorf("OX_BACKUP_KEEP_DAYS=%q: want a number of days", v)
		}
		o.KeepDays = n
	}
	if o.Remote == "" {
		o.Remote = backup.DefaultRemote
	}
	if o.KeepDays <= 0 {
		o.KeepDays = backup.DefaultKeepDays
	}
	return o, nil
}

func runBackup(cmd *cobra.Command, args []string) error {
	o, err := backupOptions()
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	ctx := context.Background()
	if backupDryRun {
		p, err := backup.Build(o)
		if err != nil {
			return err
		}
		printBackupPlan(out, o, p, time.Now())
		if err := backup.CheckRemote(ctx, o); err != nil {
			fmt.Fprintf(out, "\nNot set up yet: %v\n", err)
		}
		return nil
	}
	var last backup.Last
	run := func() error {
		var err error
		last, err = backup.Run(ctx, o, time.Now())
		logBackup(o.OxHome, last, err)
		return err
	}
	if backupIfDue {
		_, err := jobs.Run(o.OxHome, jobBackup, backupEvery, backupLimit, run)
		return err
	}
	err = run()
	jobs.Note(o.OxHome, jobBackup, err)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Uploaded %s to %s: %d files, %s. Copies there older than %d days are deleted.\n",
		last.Archive, last.Remote, last.Files, humanBytes(last.Bytes), o.KeepDays)
	return nil
}

func printBackupPlan(w io.Writer, o backup.Options, p backup.Plan, now time.Time) {
	fmt.Fprintf(w, "Would upload %s to %s, then delete copies there older than %d days.\n",
		backup.ArchiveName(now), o.Remote, o.KeepDays)
	section := func(title string, db bool) {
		var rows [][2]string
		for _, it := range p.Items {
			if it.DB != db {
				continue
			}
			note := humanBytes(it.Size)
			if len(it.Blank) > 0 {
				note += "  goes up with " + strings.Join(it.Blank, ", ") + " blank"
			}
			rows = append(rows, [2]string{tilde(it.Src, o.Home), note})
		}
		if len(rows) == 0 {
			return
		}
		fmt.Fprintf(w, "\n%s:\n", title)
		printRows(w, rows)
	}
	section("Databases, snapshot with VACUUM INTO", true)
	section("Files", false)
	if len(p.Left) > 0 {
		rows := make([][2]string, 0, len(p.Left))
		for _, s := range p.Left {
			rows = append(rows, [2]string{tilde(s.Src, o.Home), s.Why})
		}
		fmt.Fprintf(w, "\nLeft out:\n")
		printRows(w, rows)
	}
}

func printRows(w io.Writer, rows [][2]string) {
	width := 0
	for _, r := range rows {
		width = max(width, len(r[0]))
	}
	for _, r := range rows {
		fmt.Fprintf(w, "  %-*s  %s\n", width, r[0], r[1])
	}
}

func runBackupStatus(cmd *cobra.Command, args []string) error {
	o, err := backupOptions()
	if err != nil {
		return err
	}
	printBackupStatus(cmd.OutOrStdout(), o, time.Now())
	return nil
}

func printBackupStatus(w io.Writer, o backup.Options, now time.Time) {
	last, ok := backup.LoadLast(o.OxHome)
	if ok {
		fmt.Fprintf(w, "Last backup: %s (%s ago): %s, %d files, %s, on %s.\n",
			last.At.Local().Format("Mon 2 Jan 15:04"), shortAge(now.Sub(last.At)),
			last.Archive, last.Files, humanBytes(last.Bytes), last.Remote)
	} else {
		fmt.Fprintln(w, "No backup yet.")
	}
	s := jobs.Load(o.OxHome, jobBackup)
	if s.Failures > 0 {
		fmt.Fprintf(w, "Failing: %d tries in a row, the last at %s: %s\n",
			s.Failures, s.LastAttempt.Local().Format("Mon 2 Jan 15:04"), s.LastError)
	}
	if ok && s.Failures == 0 {
		fmt.Fprintf(w, "Next: the first thread start after %s.\n", last.At.Add(backupEvery).Local().Format("15:04"))
	}
}

func runBackupRestore(cmd *cobra.Command, args []string) error {
	if restoreLatest == (restoreAt != "") {
		return errors.New("pass --latest or --at <time>, one of them")
	}
	var at time.Time
	if restoreAt != "" {
		var err error
		if at, err = parseRestoreAt(restoreAt); err != nil {
			return err
		}
	}
	to, err := filepath.Abs(restoreTo)
	if err != nil {
		return err
	}
	o, err := backupOptions()
	if err != nil {
		return err
	}
	res, err := backup.Restore(context.Background(), o, backup.RestoreOptions{At: at, To: to, Replace: restoreReplace}, time.Now())
	if err != nil {
		return err
	}
	w := cmd.OutOrStdout()
	fmt.Fprintf(w, "Restored %s, taken %s, into %s: %d files.\n",
		res.Archive, res.At.Local().Format("Mon 2 Jan 2006 15:04"), to, res.Files)
	if !restoreReplace {
		fmt.Fprintln(w, "Live files are untouched. --replace puts them back, keeping a .bak of each.")
		return nil
	}
	fmt.Fprintf(w, "Put back %d live files; each one it replaced is kept beside it:\n", len(res.Replaced))
	for _, r := range res.Replaced {
		line := "  " + tilde(r.Live, o.Home)
		if r.Bak != "" {
			line += "  (old one: " + filepath.Base(r.Bak) + ")"
		}
		fmt.Fprintln(w, line)
	}
	for _, r := range res.Replaced {
		if len(r.Blank) == 0 {
			continue
		}
		from := "fill them in again"
		if r.Bak != "" {
			from = "copy them from " + filepath.Base(r.Bak)
		}
		fmt.Fprintf(w, "%s came back with %s blank: %s.\n", filepath.Base(r.Live), strings.Join(r.Blank, ", "), from)
	}
	return nil
}

// parseRestoreAt reads --at in local time; a bare date means its end.
func parseRestoreAt(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02T15:04:05", "2006-01-02T15:04"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t, nil
		}
	}
	if t, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil {
		return t.Add(24*time.Hour - time.Second), nil
	}
	return time.Time{}, fmt.Errorf("--at %q: want 2026-12-02 15:04, RFC 3339 or a date", s)
}

func runBackupSetup(cmd *cobra.Command, args []string) error {
	o, err := backupOptions()
	if err != nil {
		return err
	}
	w := cmd.OutOrStdout()
	err = backup.CheckSetup(context.Background(), o)
	if errors.Is(err, backup.ErrNotSetUp) {
		fmt.Fprintf(w, "Not set up: %v\n\n%s", err, backup.Steps(o.Remote))
		return err
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "Backups are set up: %s is a crypt remote and answers.\n", o.Remote)
	printBackupStatus(w, o, time.Now())
	return nil
}

// logBackup appends one line per run to ~/.ox/logs/backup.log.
func logBackup(oxHome string, last backup.Last, err error) {
	dir := filepath.Join(oxHome, "logs")
	if os.MkdirAll(dir, 0o755) != nil {
		return
	}
	f, ferr := os.OpenFile(filepath.Join(dir, "backup.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if ferr != nil {
		return
	}
	defer f.Close()
	line := time.Now().Format("2006-01-02 15:04") + " "
	if last.Archive != "" {
		line += fmt.Sprintf("%s %d files %s → %s", last.Archive, last.Files, humanBytes(last.Bytes), last.Remote)
	}
	if err != nil {
		line += " error: " + firstLineOf(err.Error())
	}
	fmt.Fprintln(f, strings.TrimSpace(line))
}

func tilde(p, home string) string {
	if home != "" && strings.HasPrefix(p, home+string(filepath.Separator)) {
		return "~" + p[len(home):]
	}
	return p
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

func init() {
	backupRunCmd.Flags().BoolVar(&backupDryRun, "dry-run", false, "List what would go up; send nothing")
	backupRunCmd.Flags().BoolVar(&backupIfDue, "if-due", false, "Skip unless the last good backup is an hour old (the start hook uses this)")
	backupRestoreCmd.Flags().BoolVar(&restoreLatest, "latest", false, "Restore the newest backup")
	backupRestoreCmd.Flags().StringVar(&restoreAt, "at", "", "Restore the newest backup at or before this local time")
	backupRestoreCmd.Flags().StringVar(&restoreTo, "to", "", "Empty or new folder to unpack into (required)")
	backupRestoreCmd.Flags().BoolVar(&restoreReplace, "replace", false, "Also put each file back live, keeping a .bak of the one it replaces")
	_ = backupRestoreCmd.MarkFlagRequired("to")
	backupCmd.AddCommand(backupRunCmd, backupStatusCmd, backupRestoreCmd, backupSetupCmd)
	rootCmd.AddCommand(backupCmd)
}

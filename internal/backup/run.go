package backup

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	archivePrefix = "ox-backup-"
	archiveSuffix = ".tar.gz"
	stampLayout   = "20060102T150405Z"
)

// staleAfter is when a staging entry is left from a run that was killed: a
// run takes minutes, and the hourly job is killed at its limit.
const staleAfter = time.Hour

// ArchiveName names the archive of a run at t, in UTC so names sort by time.
func ArchiveName(t time.Time) string {
	return archivePrefix + t.UTC().Format(stampLayout) + archiveSuffix
}

// ArchiveTime reads the time back from an archive's name.
func ArchiveTime(name string) (time.Time, bool) {
	s, ok := strings.CutPrefix(name, archivePrefix)
	if !ok {
		return time.Time{}, false
	}
	s, ok = strings.CutSuffix(s, archiveSuffix)
	if !ok {
		return time.Time{}, false
	}
	t, err := time.Parse(stampLayout, s)
	return t, err == nil
}

// Dir holds staging and the last run's record.
func Dir(oxHome string) string { return filepath.Join(oxHome, "backups") }

// StagingDir is where a run snapshots and packs before the upload.
func StagingDir(oxHome string) string { return filepath.Join(Dir(oxHome), "staging") }

// Last is the last run that uploaded.
type Last struct {
	At      time.Time `json:"at"`
	Archive string    `json:"archive"`
	Remote  string    `json:"remote"`
	Files   int       `json:"files"`
	Bytes   int64     `json:"bytes"`
}

// LoadLast reads the last upload; ok is false before the first.
func LoadLast(oxHome string) (Last, bool) {
	var l Last
	b, err := os.ReadFile(filepath.Join(Dir(oxHome), "last.json"))
	if err != nil || json.Unmarshal(b, &l) != nil {
		return Last{}, false
	}
	return l, true
}

func saveLast(oxHome string, l Last) error {
	b, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(Dir(oxHome), "last.json")
	if err := os.WriteFile(path+".tmp", b, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

// Run takes one backup: check the remote is crypt, snapshot into
// staging/<timestamp>/, pack it, upload it, delete remote copies older than
// KeepDays, then clear staging. Nothing goes up unless every step before it
// worked.
func Run(ctx context.Context, o Options, now time.Time) (Last, error) {
	rc := rclone{bin: o.Rclone}
	if err := rc.checkCrypt(ctx, o.Remote); err != nil {
		return Last{}, err
	}
	p, err := Build(o)
	if err != nil {
		return Last{}, err
	}
	staging := StagingDir(o.OxHome)
	if err := os.MkdirAll(staging, 0o700); err != nil {
		return Last{}, err
	}
	clearStale(staging, now)

	name := ArchiveName(now)
	dir := filepath.Join(staging, now.UTC().Format(stampLayout))
	archive := dir + archiveSuffix
	if err := os.Mkdir(dir, 0o700); err != nil {
		return Last{}, err
	}
	defer os.RemoveAll(dir)
	defer os.Remove(archive)

	m, err := Snapshot(p, dir, now)
	if err != nil {
		return Last{}, err
	}
	if err := Pack(dir, archive); err != nil {
		return Last{}, err
	}
	info, err := os.Stat(archive)
	if err != nil {
		return Last{}, err
	}
	if err := rc.upload(ctx, archive, o.Remote, name); err != nil {
		return Last{}, err
	}
	last := Last{At: now, Archive: name, Remote: o.Remote, Files: len(m.Items), Bytes: info.Size()}
	return last, errors.Join(saveLast(o.OxHome, last), rc.prune(ctx, o.Remote, keepDays(o)))
}

func keepDays(o Options) int {
	if o.KeepDays > 0 {
		return o.KeepDays
	}
	return DefaultKeepDays
}

// clearStale removes what a killed run left in staging.
func clearStale(staging string, now time.Time) {
	entries, _ := os.ReadDir(staging)
	for _, e := range entries {
		info, err := e.Info()
		if err == nil && now.Sub(info.ModTime()) > staleAfter {
			os.RemoveAll(filepath.Join(staging, e.Name()))
		}
	}
}

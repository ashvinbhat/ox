package backup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// RestoreOptions pick a backup and say where it goes.
type RestoreOptions struct {
	At      time.Time // the newest backup at or before this; zero means the latest
	To      string    // an empty or new folder to unpack into
	Replace bool      // also put each file back at its live path, keeping a .bak
}

// Replaced is one live file a restore swapped in.
type Replaced struct {
	Live  string
	Bak   string   // where the old file went; "" when there was none
	Blank []string // YAML keys that came back blank
}

// Restored is what a restore did.
type Restored struct {
	Archive  string
	At       time.Time
	Files    int
	Replaced []Replaced
}

// Restore downloads a backup, unpacks it into opts.To and, with Replace, puts
// each file back where it lives. It never overwrites a file in To, and never
// touches a live file without Replace; a live file it replaces is kept as
// <name>.bak, and a database's -wal and -shm go aside with it.
func Restore(ctx context.Context, o Options, opts RestoreOptions, now time.Time) (Restored, error) {
	var res Restored
	if opts.To == "" {
		return res, errors.New("no folder to restore into")
	}
	if err := emptyOrNew(opts.To); err != nil {
		return res, err
	}
	rc := rclone{bin: o.Rclone}
	names, err := rc.list(ctx, o.Remote)
	if err != nil {
		return res, err
	}
	res.Archive, res.At, err = pick(names, opts.At)
	if err != nil {
		return res, fmt.Errorf("%s: %w", o.Remote, err)
	}

	staging := StagingDir(o.OxHome)
	if err := os.MkdirAll(staging, 0o700); err != nil {
		return res, err
	}
	local := filepath.Join(staging, "restore-"+res.Archive)
	os.Remove(local)
	defer os.Remove(local)
	if err := rc.download(ctx, o.Remote, res.Archive, local); err != nil {
		return res, err
	}
	if err := os.MkdirAll(opts.To, 0o700); err != nil {
		return res, err
	}
	if _, err := Unpack(local, opts.To); err != nil {
		return res, err
	}
	m, err := ReadManifest(opts.To)
	if err != nil {
		return res, fmt.Errorf("read the backup's manifest: %w", err)
	}
	res.Files = len(m.Items)
	if !opts.Replace {
		return res, nil
	}
	for _, it := range m.Items {
		live, err := livePath(o, it)
		if err != nil {
			return res, err
		}
		r, err := replaceLive(filepath.Join(opts.To, filepath.FromSlash(it.Path)), live, it.DB, now)
		if err != nil {
			return res, fmt.Errorf("put back %s: %w", live, err)
		}
		r.Blank = it.Blank
		res.Replaced = append(res.Replaced, r)
	}
	return res, nil
}

// pick takes the newest archive at or before at, or the newest of all when
// at is zero.
func pick(names []string, at time.Time) (string, time.Time, error) {
	type archive struct {
		name string
		t    time.Time
	}
	var all []archive
	for _, n := range names {
		if t, ok := ArchiveTime(n); ok {
			all = append(all, archive{n, t})
		}
	}
	if len(all) == 0 {
		return "", time.Time{}, errors.New("no backups yet")
	}
	sort.Slice(all, func(i, j int) bool { return all[i].t.Before(all[j].t) })
	if at.IsZero() {
		a := all[len(all)-1]
		return a.name, a.t, nil
	}
	for i := len(all) - 1; i >= 0; i-- {
		if !all[i].t.After(at) {
			return all[i].name, all[i].t, nil
		}
	}
	return "", time.Time{}, fmt.Errorf("no backup at or before %s; the oldest is from %s",
		at.Local().Format("2006-01-02 15:04"), all[0].t.Local().Format("2006-01-02 15:04"))
}

func emptyOrNew(dir string) error {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("%s isn't empty: restore into a new folder", dir)
	}
	return nil
}

// livePath is where an archived file lives on this box: ox/ under OX_HOME,
// yoke/ under YOKE_HOME, an extra database at its recorded path.
func livePath(o Options, it Item) (string, error) {
	var root, rel string
	switch {
	case strings.HasPrefix(it.Path, "ox/"):
		root, rel = o.OxHome, it.Path[len("ox/"):]
	case strings.HasPrefix(it.Path, "yoke/"):
		root, rel = o.YokeHome, it.Path[len("yoke/"):]
	case strings.HasPrefix(it.Path, "extra/"):
		p := expandHome(it.Origin, o.Home)
		if !filepath.IsAbs(p) {
			return "", fmt.Errorf("the backup doesn't say where %s lives", it.Path)
		}
		return filepath.Clean(p), nil
	default:
		return "", fmt.Errorf("the backup holds %s, which ox doesn't know where to put", it.Path)
	}
	rel = filepath.Clean(filepath.FromSlash(rel))
	if rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("the backup holds %s, which lands outside its folder", it.Path)
	}
	return filepath.Join(root, rel), nil
}

// replaceLive puts src at live. The new file is copied in full first; only
// then does the live one move aside to a .bak and the new one take its name.
func replaceLive(src, live string, db bool, now time.Time) (Replaced, error) {
	r := Replaced{Live: live}
	mode := fs.FileMode(0o600)
	info, err := os.Stat(live)
	switch {
	case err == nil:
		mode = info.Mode().Perm()
	case !os.IsNotExist(err):
		return r, err
	}
	if err := os.MkdirAll(filepath.Dir(live), 0o755); err != nil {
		return r, err
	}
	tmp := live + ".restoring"
	os.Remove(tmp)
	if err := copyFile(src, tmp, mode); err != nil {
		os.Remove(tmp)
		return r, err
	}
	if info != nil {
		if r.Bak, err = moveAside(live, now); err != nil {
			os.Remove(tmp)
			return r, err
		}
	}
	if db {
		// A -wal or -shm left from the old file would be read into the new one.
		for _, side := range []string{"-wal", "-shm", "-journal"} {
			if _, err := os.Stat(live + side); err == nil {
				if _, err := moveAside(live+side, now); err != nil {
					return r, err
				}
			}
		}
	}
	return r, os.Rename(tmp, live)
}

// moveAside renames p to p.bak, or p.bak-<time> when p.bak is taken, so an
// earlier .bak is never lost.
func moveAside(p string, now time.Time) (string, error) {
	bak := p + ".bak"
	if _, err := os.Lstat(bak); err == nil {
		bak = p + ".bak-" + now.Format("20060102-150405")
	}
	return bak, os.Rename(p, bak)
}

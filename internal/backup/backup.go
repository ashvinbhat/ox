// Package backup snapshots ox's and yoke's data, packs it and sends it to an
// rclone crypt remote over Google Drive, so ox can move to another box with a
// restore. A backup never carries a secret: files with secret names stay
// home, and YAML values under secret-looking keys go up blank.
package backup

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Defaults when ox.yaml and the env say nothing.
const (
	DefaultRemote   = "ox-backup:"
	DefaultKeepDays = 30
)

// Options say what to back up and where it goes.
type Options struct {
	OxHome    string   // ~/.ox
	YokeHome  string   // ~/.yoke, or YOKE_HOME
	Home      string   // the user's home: an extra database under it is kept as ~/…
	Databases []string // extra SQLite files, from ox.yaml's backup.databases
	Remote    string   // rclone crypt remote, "ox-backup:" or "name:folder"
	KeepDays  int      // remote copies older than this are deleted
	Rclone    string   // the rclone binary
}

// Item is one file in a backup.
type Item struct {
	Src    string   `json:"-"`                 // live path on this box
	Path   string   `json:"path"`              // path in the archive: ox/…, yoke/…, extra/…
	Origin string   `json:"origin,omitempty"`  // an extra database's live path, ~/… when under home
	DB     bool     `json:"db,omitempty"`      // snapshot with VACUUM INTO
	Size   int64    `json:"size"`              // live size when planned
	Blank  []string `json:"blanked,omitempty"` // YAML keys whose values go up blank
}

// Skip is a file a backup leaves out, and why.
type Skip struct {
	Src string
	Why string
}

// Plan is what one run would back up.
type Plan struct {
	Items []Item
	Left  []Skip
}

// Build plans a backup: yoke.db, memory.db, learnings.db, the extra
// databases, the journal, tracks.yaml and ox.yaml. A missing default is
// skipped; a missing extra database is an error, since ox.yaml asked for it.
func Build(o Options) (Plan, error) {
	var p Plan
	seen := map[string]bool{}
	add := func(src, path string, db bool) error {
		src = filepath.Clean(src)
		if seen[src] {
			return nil
		}
		info, err := os.Stat(src)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file", src)
		}
		seen[src] = true
		it := Item{Src: src, Path: path, DB: db, Size: info.Size()}
		if isYAML(src) {
			b, err := os.ReadFile(src)
			if err != nil {
				return err
			}
			if _, it.Blank, err = blankYAML(b); err != nil {
				p.Left = append(p.Left, Skip{src, "not valid YAML, so its secrets can't be blanked"})
				return nil
			}
		}
		p.Items = append(p.Items, it)
		return nil
	}
	optional := func(src, path string, db bool) error {
		if err := add(src, path, db); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}

	for _, d := range []struct{ src, path string }{
		{filepath.Join(o.YokeHome, "yoke.db"), "yoke/yoke.db"},
		{filepath.Join(o.OxHome, "memory.db"), "ox/memory.db"},
		{filepath.Join(o.OxHome, "learnings.db"), "ox/learnings.db"},
	} {
		if err := optional(d.src, d.path, true); err != nil {
			return p, err
		}
	}
	for i, db := range o.Databases {
		src := expandHome(db, o.Home)
		if !filepath.IsAbs(src) {
			return p, fmt.Errorf("backup.databases: %s is not an absolute path", db)
		}
		if secretPath(homeRel(src, o.Home)) {
			p.Left = append(p.Left, Skip{src, "secret name"})
			continue
		}
		if seen[filepath.Clean(src)] {
			continue
		}
		path := fmt.Sprintf("extra/%d-%s", i+1, filepath.Base(src))
		if err := add(src, path, true); err != nil {
			if os.IsNotExist(err) {
				return p, fmt.Errorf("backup.databases lists %s, which doesn't exist", db)
			}
			return p, err
		}
		p.Items[len(p.Items)-1].Origin = homeRel(src, o.Home)
	}

	journal := filepath.Join(o.OxHome, "journal")
	err := filepath.WalkDir(journal, func(src string, d fs.DirEntry, err error) error {
		if err != nil {
			if src == journal && os.IsNotExist(err) {
				return filepath.SkipDir
			}
			return err
		}
		if src == journal {
			return nil
		}
		rel, _ := filepath.Rel(o.OxHome, src)
		if secret(d.Name()) {
			p.Left = append(p.Left, Skip{src, "secret name"})
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		return add(src, "ox/"+filepath.ToSlash(rel), false)
	})
	if err != nil {
		return p, err
	}
	for _, name := range []string{"tracks.yaml", "ox.yaml"} {
		if err := optional(filepath.Join(o.OxHome, name), "ox/"+name, false); err != nil {
			return p, err
		}
	}
	sort.Slice(p.Items, func(i, j int) bool { return p.Items[i].Path < p.Items[j].Path })
	return p, nil
}

// secret reports a file name a backup never carries: secrets.env and
// anything named *secret*, *credential*, *token* or .env.
func secret(name string) bool {
	n := strings.ToLower(name)
	if n == ".env" || strings.HasPrefix(n, ".env.") || strings.HasSuffix(n, ".env") {
		return true
	}
	for _, w := range []string{"secret", "credential", "token"} {
		if strings.Contains(n, w) {
			return true
		}
	}
	return false
}

// secretPath reports a path with a secret name in any of its parts.
func secretPath(p string) bool {
	for part := range strings.SplitSeq(filepath.ToSlash(p), "/") {
		if part != "" && part != "~" && secret(part) {
			return true
		}
	}
	return false
}

func isYAML(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".yaml" || ext == ".yml"
}

// expandHome turns ~/x into <home>/x.
func expandHome(p, home string) string {
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(home, p[2:])
	}
	return p
}

// homeRel writes a path under home as ~/…, so a restore on another box puts
// it under that box's home.
func homeRel(p, home string) string {
	if home == "" {
		return p
	}
	rel, err := filepath.Rel(home, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
		return p
	}
	return "~/" + filepath.ToSlash(rel)
}

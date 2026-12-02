package backup

import (
	"archive/tar"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// ManifestName is the file at the top of every archive that says what each
// entry is and where it goes back.
const ManifestName = "manifest.json"

// Manifest describes one backup.
type Manifest struct {
	Version int       `json:"version"`
	At      time.Time `json:"at"`
	Items   []Item    `json:"items"`
}

// Snapshot writes every item of p into dir, laid out as the archive will be:
// databases through VACUUM INTO, which gives a consistent copy while yoke and
// ox write to them, YAML with its secrets blanked, the rest copied. Then the
// manifest.
func Snapshot(p Plan, dir string, at time.Time) (Manifest, error) {
	m := Manifest{Version: 1, At: at.UTC()}
	for _, it := range p.Items {
		dst := filepath.Join(dir, filepath.FromSlash(it.Path))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return m, err
		}
		var err error
		switch {
		case it.DB:
			err = vacuumInto(it.Src, dst)
		case isYAML(it.Src):
			it.Blank, err = copyBlanked(it.Src, dst)
		default:
			err = copyFile(it.Src, dst, 0o600)
		}
		if err != nil {
			return m, fmt.Errorf("snapshot %s: %w", it.Src, err)
		}
		if info, err := os.Stat(dst); err == nil {
			it.Size = info.Size()
		}
		m.Items = append(m.Items, it)
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return m, err
	}
	return m, os.WriteFile(filepath.Join(dir, ManifestName), b, 0o600)
}

// vacuumInto copies a live SQLite database to dst with VACUUM INTO: one read
// transaction, so the copy is a consistent snapshot of committed data. The
// source is opened read-only and waits out a writer's lock.
func vacuumInto(src, dst string) error {
	db, err := sql.Open("sqlite", sqliteURI(src, "mode=ro&_pragma=busy_timeout(10000)"))
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Exec("VACUUM INTO ?", dst); err != nil {
		return err
	}
	check, err := sql.Open("sqlite", sqliteURI(dst, "mode=ro"))
	if err != nil {
		return err
	}
	defer check.Close()
	var res string
	if err := check.QueryRow("PRAGMA quick_check").Scan(&res); err != nil {
		return err
	}
	if res != "ok" {
		return fmt.Errorf("the snapshot fails quick_check: %s", res)
	}
	return nil
}

func sqliteURI(p, query string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	return "file:" + (&url.URL{Path: abs}).EscapedPath() + "?" + query
}

func copyBlanked(src, dst string) ([]string, error) {
	b, err := os.ReadFile(src)
	if err != nil {
		return nil, err
	}
	out, keys, err := blankYAML(b)
	if err != nil {
		return nil, fmt.Errorf("not valid YAML, so its secrets can't be blanked: %w", err)
	}
	return keys, os.WriteFile(dst, out, 0o600)
}

func copyFile(src, dst string, mode fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// Pack writes dir's files into a tar.gz at out, paths relative to dir.
func Pack(dir, out string) error {
	f, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		hdr := &tar.Header{
			Typeflag: tar.TypeReg,
			Name:     filepath.ToSlash(rel),
			Mode:     0o600,
			Size:     info.Size(),
			ModTime:  info.ModTime(),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		_, err = io.Copy(tw, in)
		return err
	})
	err = errors.Join(err, tw.Close(), gz.Close(), f.Close())
	if err != nil {
		os.Remove(out)
	}
	return err
}

// Unpack extracts a tar.gz into dir and returns the paths it wrote. It never
// overwrites a file, and refuses an entry that would land outside dir.
func Unpack(archive, dir string) ([]string, error) {
	f, err := os.Open(archive)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var wrote []string
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return wrote, nil
		}
		if err != nil {
			return wrote, err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		name := path.Clean(hdr.Name)
		if path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") {
			return wrote, fmt.Errorf("archive entry %q lands outside %s", hdr.Name, dir)
		}
		dst := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return wrote, err
		}
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return wrote, err
		}
		_, err = io.Copy(out, tr)
		if err = errors.Join(err, out.Close()); err != nil {
			return wrote, err
		}
		wrote = append(wrote, dst)
	}
}

// ReadManifest reads the manifest of an unpacked backup.
func ReadManifest(dir string) (Manifest, error) {
	var m Manifest
	b, err := os.ReadFile(filepath.Join(dir, ManifestName))
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal(b, &m)
}

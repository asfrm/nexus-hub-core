package db

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type snapshotManifest struct {
	Version int               `json:"version"`
	Created time.Time         `json:"created_utc"`
	Files   map[string]string `json:"sha256"`
}

// Build in a private sibling directory. Never merge into a live installation.
func staged(dest string, build func(string) error) error {
	dest = filepath.Clean(dest)
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		return fmt.Errorf("destination must be a new directory: %s", dest)
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dest), ".nexus-stage-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err = build(tmp); err != nil {
		return err
	}
	if _, err = os.Lstat(dest); !os.IsNotExist(err) {
		return fmt.Errorf("destination changed")
	}
	return os.Rename(tmp, dest)
}

// Hash only files discovered on disk. Manifest strings never become output paths.
func digest(src, dst string) (string, error) {
	info, err := os.Lstat(src)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("non-regular file: %s", src)
	}
	f, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	var writer io.Writer = h
	var out *os.File
	if dst != "" {
		if err = os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			return "", err
		}
		out, err = os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return "", err
		}
		writer = io.MultiWriter(h, out)
	}
	_, err = io.Copy(writer, f)
	if out != nil {
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil)), err
}

func uploads(src, dst string, files map[string]string) error {
	base := filepath.Join(src, "uploads")
	if _, err := os.Lstat(base); os.IsNotExist(err) {
		return nil
	}
	return filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := ""
		if dst != "" {
			target = filepath.Join(dst, rel)
		}
		hash, err := digest(p, target)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = hash
		return nil
	})
}

func checkQueue(dir string, files map[string]string) error {
	conn, err := sql.Open("sqlite", filepath.Join(dir, "hub.db")+"?mode=ro&immutable=1")
	if err != nil {
		return err
	}
	defer conn.Close()
	var result string
	if err = conn.QueryRow("PRAGMA quick_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("SQLite integrity check failed")
	}
	rows, err := conn.Query("SELECT filename FROM print_jobs WHERE status NOT IN ('COMPLETED','FAILED','CANCELLED')")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var file string
		if err = rows.Scan(&file); err != nil {
			return err
		}
		if !filepath.IsLocal(file) || filepath.Base(file) != file || files["uploads/"+file] == "" {
			return fmt.Errorf("missing queued upload %q", file)
		}
	}
	return rows.Err()
}

func Snapshot(source, dest string) error {
	if _, err := os.Stat(source); err != nil {
		return err
	}
	unlock, err := LockInstance(source)
	if err != nil {
		return err
	}
	defer unlock()
	parent, err := filepath.EvalSymlinks(filepath.Dir(filepath.Clean(dest)))
	if err != nil {
		return err
	}
	parent, err = filepath.Abs(parent)
	if err != nil {
		return err
	}
	base, err := filepath.Abs("uploads")
	if err != nil {
		return err
	}
	if rel, e := filepath.Rel(base, parent); e == nil && filepath.IsLocal(rel) {
		return fmt.Errorf("choose a snapshot destination outside uploads")
	}
	return staged(dest, func(tmp string) error {
		file := filepath.Join(tmp, "hub.db")
		if err := Backup(source, file); err != nil {
			return err
		}
		hash, err := digest(file, "")
		if err != nil {
			return err
		}
		m := snapshotManifest{1, time.Now().UTC(), map[string]string{"hub.db": hash}}
		if err = uploads(".", tmp, m.Files); err != nil {
			return err
		}
		if err = checkQueue(tmp, m.Files); err != nil {
			return err
		}
		data, err := json.MarshalIndent(m, "", "  ")
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(tmp, "manifest.json"), data, 0600)
	})
}

func verifySnapshot(src, dst string) error {
	manifest := filepath.Join(src, "manifest.json")
	info, err := os.Lstat(manifest)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > 64<<20 {
		return fmt.Errorf("invalid manifest")
	}
	data, err := os.ReadFile(manifest)
	if err != nil {
		return err
	}
	var m snapshotManifest
	if err = json.Unmarshal(data, &m); err != nil || m.Version != 1 {
		return fmt.Errorf("invalid snapshot version or manifest")
	}
	target := ""
	if dst != "" {
		target = filepath.Join(dst, "hub.db")
	}
	hash, err := digest(filepath.Join(src, "hub.db"), target)
	if err != nil {
		return err
	}
	files := map[string]string{"hub.db": hash}
	if err = uploads(src, dst, files); err != nil {
		return err
	}
	if !maps.Equal(m.Files, files) {
		return fmt.Errorf("snapshot file list or SHA-256 mismatch")
	}
	if dst != "" {
		src = dst
	}
	return checkQueue(src, files)
}
func VerifySnapshot(src string) error { return verifySnapshot(src, "") }
func RestoreSnapshot(src, dest string) error {
	abs, err := filepath.Abs(src)
	if err != nil {
		return err
	}
	to, err := filepath.Abs(dest)
	if err != nil {
		return err
	}
	if strings.EqualFold(abs, to) || strings.HasPrefix(strings.ToLower(to), strings.ToLower(abs)+string(os.PathSeparator)) {
		return fmt.Errorf("restore outside the snapshot")
	}
	return staged(dest, func(tmp string) error {
		if err := verifySnapshot(src, tmp); err != nil {
			return err
		}
		d, err := NewDatabase(filepath.Join(tmp, "hub.db"))
		if err != nil {
			return err
		}
		if err = d.SetAuto(false); err != nil {
			d.Conn.Close()
			return err
		}
		if err = d.Conn.Close(); err != nil {
			return err
		}
		return os.MkdirAll(filepath.Join(tmp, "uploads", "thumbnails"), 0700)
	})
}

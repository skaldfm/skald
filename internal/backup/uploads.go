package backup

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Each database backup has a sibling directory with the uploads as they were at
// that moment. The files are hard links, so a snapshot costs next to nothing and
// a deleted upload only takes up space until the last backup holding it is pruned.
//
// This relies on upload files never being modified in place, which would change
// the snapshots too: the handlers write a new file and rename it over the old.
const (
	uploadsSuffix = ".uploads"
	tmpSuffix     = ".tmp"
)

// uploadsPath returns where the uploads snapshot of the named backup lives.
func (m *Manager) uploadsPath(name string) string {
	return filepath.Join(m.backupDir, strings.TrimSuffix(name, ".db")+uploadsSuffix)
}

// hasUploads reports whether the named backup has an uploads snapshot.
func (m *Manager) hasUploads(name string) bool {
	info, err := os.Stat(m.uploadsPath(name))
	return err == nil && info.IsDir()
}

// snapshotUploads links the current uploads into the named backup's snapshot. It
// fails on filesystems without hard links rather than copying, since a full copy
// of all audio per backup could fill the disk.
func (m *Manager) snapshotUploads(name string) error {
	tmp := m.uploadsPath(name) + tmpSuffix
	if err := linkTree(m.uploadsDir, tmp); err != nil {
		_ = os.RemoveAll(tmp)
		return err
	}
	return os.Rename(tmp, m.uploadsPath(name))
}

// remove deletes a backup and its uploads snapshot.
func (m *Manager) remove(name string) error {
	if err := os.Remove(m.FilePath(name)); err != nil {
		return err
	}
	return os.RemoveAll(m.uploadsPath(name))
}

// linkTree recreates the directory tree src at dst with hard links to its files.
// A missing src gives an empty dst. Anything but plain files and directories is
// an error: skipping it would make it vanish on restore.
func linkTree(src, dst string) error {
	if err := os.Mkdir(dst, 0o755); err != nil {
		return err
	}
	if _, err := os.Lstat(src); os.IsNotExist(err) {
		return nil
	}
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		switch {
		case d.IsDir():
			return os.MkdirAll(target, 0o755)
		case d.Type().IsRegular():
			return os.Link(path, target)
		default:
			return fmt.Errorf("%s is not a regular file or directory", path)
		}
	})
}

// swapDir replaces dir with replacement and returns a function that undoes it.
// The previous contents, if any, are kept at dir+".old" until the caller removes
// them.
func swapDir(dir, replacement string) (undo func(), err error) {
	old := dir + ".old"
	if err := os.RemoveAll(old); err != nil {
		return nil, err
	}
	if err := os.Rename(dir, old); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if err := os.Rename(replacement, dir); err != nil {
		_ = os.Rename(old, dir)
		return nil, err
	}
	return func() {
		_ = os.RemoveAll(dir)
		_ = os.Rename(old, dir)
	}, nil
}

package backup

import (
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	// Replace by rename, like the upload handlers do.
	if err := os.WriteFile(path+".tmp", []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		t.Fatal(err)
	}
}

func read(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return "<" + filepath.Base(path) + " missing>"
	}
	return string(b)
}

func newUploadsManager(t *testing.T, retain int) (m *Manager, uploads string) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "skald.db")
	db := openDB(t, dbPath)
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec("CREATE TABLE items (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	return NewManager(db, dir, dbPath, retain), filepath.Join(dir, "uploads")
}

func create(t *testing.T, m *Manager, label string) string {
	t.Helper()
	name, err := m.Create(label)
	if err != nil {
		t.Fatalf("Create(%s): %v", label, err)
	}
	return name
}

func TestRestoreBringsBackUploads(t *testing.T) {
	m, uploads := newUploadsManager(t, 7)
	art, take := filepath.Join(uploads, "episodes", "1", "artwork.png"), filepath.Join(uploads, "1", "take.wav")
	write(t, art, "old art")
	write(t, take, "take")
	name := create(t, m, "manual")

	write(t, art, "new art")
	if err := os.Remove(take); err != nil {
		t.Fatal(err)
	}
	later := filepath.Join(uploads, "2", "later.wav")
	write(t, later, "later")

	if _, err := m.Restore(name, func() {}); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if a, b := read(art), read(take); a != "old art" || b != "take" {
		t.Errorf("restored files = %q, %q; want old art, take", a, b)
	}
	if _, err := os.Stat(later); !os.IsNotExist(err) {
		t.Errorf("file added after the backup should be gone, stat err = %v", err)
	}
	for _, left := range []string{uploads + ".old", uploads + ".restoring"} {
		if _, err := os.Stat(left); !os.IsNotExist(err) {
			t.Errorf("%s left behind", filepath.Base(left))
		}
	}

	// The safety backup holds what the restore replaced.
	safety := mustList(t, m)[0]
	if got := read(filepath.Join(m.uploadsPath(safety.Name), "2", "later.wav")); got != "later" {
		t.Errorf("safety backup %s: later.wav = %q", safety.Name, got)
	}
	// And using the restored files must not disturb the backup they came from.
	write(t, art, "newest art")
	if got := read(filepath.Join(m.uploadsPath(name), "episodes", "1", "artwork.png")); got != "old art" {
		t.Errorf("backup changed after the restore: artwork = %q", got)
	}
}

func TestRestoreWithoutSnapshotKeepsUploads(t *testing.T) {
	m, uploads := newUploadsManager(t, 7)
	name := create(t, m, "manual")
	if err := os.RemoveAll(m.uploadsPath(name)); err != nil { // as made by older versions
		t.Fatal(err)
	}
	take := filepath.Join(uploads, "1", "take.wav")
	write(t, take, "take")

	if _, err := m.Restore(name, func() {}); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := read(take); got != "take" {
		t.Errorf("take.wav = %q, want it untouched", got)
	}
}

// TestUnsnapshottableUploads uses a symlink as something that can't be captured:
// the database backup must still work, and a restore that would discard the
// current uploads must refuse before changing anything.
func TestUnsnapshottableUploads(t *testing.T) {
	m, uploads := newUploadsManager(t, 7)
	take := filepath.Join(uploads, "take.wav")
	write(t, take, "take")
	good := create(t, m, "good")
	write(t, take, "newer")
	if err := os.Symlink(take, filepath.Join(uploads, "link")); err != nil {
		t.Skip("no symlinks here:", err)
	}

	if bad := create(t, m, "bad"); m.hasUploads(bad) {
		t.Error("a partial snapshot must not count as including uploads")
	}
	restart, err := m.Restore(good, func() { t.Error("ready must not be called") })
	if err == nil || restart {
		t.Errorf("Restore = %v, %v; want an error with the app still running", restart, err)
	}
	if got := read(take); got != "newer" {
		t.Errorf("take.wav = %q, want newer", got)
	}
	if err := m.db.Ping(); err != nil {
		t.Errorf("database should still be open: %v", err)
	}
}

func TestPruneRemovesUploadSnapshots(t *testing.T) {
	m, uploads := newUploadsManager(t, 1)
	write(t, filepath.Join(uploads, "take.wav"), "take")
	create(t, m, "a")
	create(t, m, "b")
	if err := m.Prune(); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(m.backupDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || len(mustList(t, m)) != 1 {
		t.Errorf("got %v, want one backup and its uploads", entries)
	}
	if got := read(filepath.Join(uploads, "take.wav")); got != "take" {
		t.Errorf("live file = %q after pruning a snapshot of it", got)
	}
}

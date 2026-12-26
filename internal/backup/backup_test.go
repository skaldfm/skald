package backup

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/skaldfm/skald/internal/database"
)

func openDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := database.Open(path, filepath.Dir(path))
	if err != nil {
		t.Fatalf("opening db: %v", err)
	}
	return db
}

func countRows(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM items").Scan(&n); err != nil {
		t.Fatalf("counting rows: %v", err)
	}
	return n
}

// TestCreateAndRestore exercises the full backup lifecycle: a verified backup is
// written, later changes are made, and Restore rolls the live DB back to the
// backed-up state while signalling that the process must restart.
func TestCreateAndRestore(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "skald.db")

	db := openDB(t, dbPath)
	if _, err := db.Exec("CREATE TABLE items (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatalf("creating table: %v", err)
	}
	if _, err := db.Exec("INSERT INTO items DEFAULT VALUES"); err != nil {
		t.Fatalf("seeding row: %v", err)
	}

	m := NewManager(db, dir, dbPath, 7)

	name, err := m.Create("manual")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	// Create must leave a verified, listable backup behind.
	if _, err := m.List(); err != nil {
		t.Fatalf("List: %v", err)
	}

	// Mutate the live DB after the backup point.
	if _, err := db.Exec("INSERT INTO items DEFAULT VALUES"); err != nil {
		t.Fatalf("second insert: %v", err)
	}
	if n := countRows(t, db); n != 2 {
		t.Fatalf("expected 2 rows before restore, got %d", n)
	}

	readyCalls := 0
	restart, err := m.Restore(name, func() {
		readyCalls++
		if err := db.Ping(); err != nil {
			t.Errorf("database must still be usable in ready: %v", err)
		}
	})
	if readyCalls != 1 {
		t.Errorf("ready called %d times, want 1", readyCalls)
	}
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if !restart {
		t.Fatal("Restore should report restart=true once the DB has been closed")
	}

	// Restore closes the live handle; reopen and confirm we're back to the
	// single row that existed when the backup was taken.
	db2 := openDB(t, dbPath)
	defer db2.Close()
	if n := countRows(t, db2); n != 1 {
		t.Fatalf("expected 1 row after restore, got %d", n)
	}
}

// TestRestorePrunesSafetyBackups verifies that Restore prunes back to the
// retention count after taking its pre-restore safety backup, so repeated
// restores can't let pre-restore copies accumulate past retention.
func TestRestorePrunesSafetyBackups(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "skald.db")
	db := openDB(t, dbPath)
	if _, err := db.Exec("CREATE TABLE items (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatalf("creating table: %v", err)
	}

	m := NewManager(db, dir, dbPath, 2) // retain only 2

	// Distinct labels keep the per-second timestamp from collapsing files by name.
	var restoreFrom string
	for _, label := range []string{"a", "b", "c"} {
		n, err := m.Create(label)
		if err != nil {
			t.Fatalf("Create(%s): %v", label, err)
		}
		restoreFrom = n
	}
	if got := len(mustList(t, m)); got != 3 {
		t.Fatalf("expected 3 backups before restore (Create doesn't prune), got %d", got)
	}

	if _, err := m.Restore(restoreFrom, func() {}); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	// 3 existing + 1 pre-restore = 4, pruned back to retain (2).
	if got := len(mustList(t, m)); got != 2 {
		t.Fatalf("expected 2 backups after restore prune, got %d", got)
	}
}

func mustList(t *testing.T, m *Manager) []Info {
	t.Helper()
	l, err := m.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	return l
}

// TestRestoreRejectsBadName guards the filename validation without closing the DB.
func TestRestoreRejectsBadName(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "skald.db")
	db := openDB(t, dbPath)
	defer db.Close()

	m := NewManager(db, dir, dbPath, 7)

	restart, err := m.Restore("not-a-backup.txt", func() {})
	if err == nil {
		t.Fatal("expected error for non-.db filename")
	}
	if restart {
		t.Fatal("restart must be false when the DB was never closed")
	}
}

// TestRestoreOldestAtFullRetention restores the backup that the pre-restore
// safety copy pushes past retention. Pruning before the copy used to delete it.
func TestRestoreOldestAtFullRetention(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "skald.db")
	db := openDB(t, dbPath)
	if _, err := db.Exec("CREATE TABLE items (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatalf("creating table: %v", err)
	}

	m := NewManager(db, dir, dbPath, 2)
	oldest, err := m.Create("a")
	if err != nil {
		t.Fatalf("Create(a): %v", err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(m.FilePath(oldest), old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO items DEFAULT VALUES"); err != nil {
		t.Fatalf("inserting row: %v", err)
	}
	if _, err := m.Create("b"); err != nil {
		t.Fatalf("Create(b): %v", err)
	}

	if _, err := m.Restore(oldest, func() {}); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if _, err := os.Stat(m.FilePath(oldest)); err != nil {
		t.Errorf("restored backup should survive the prune: %v", err)
	}

	db2 := openDB(t, dbPath)
	defer db2.Close()
	if n := countRows(t, db2); n != 0 {
		t.Fatalf("expected 0 rows after restore, got %d", n)
	}
}

// TestCreatePreMigrationSkipsDuplicates covers a restart loop on a failing
// migration: unchanged data must not pile up copies, changed data must be saved.
func TestCreatePreMigrationSkipsDuplicates(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "skald.db")
	db := openDB(t, dbPath)
	defer func() { _ = db.Close() }()
	if _, err := db.Exec("CREATE TABLE items (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatalf("creating table: %v", err)
	}
	m := NewManager(db, dir, dbPath, 2)

	create := func() {
		t.Helper()
		if err := m.CreatePreMigration(); err != nil {
			t.Fatalf("CreatePreMigration: %v", err)
		}
	}

	create()
	// Backup names have one-second resolution, so move the first one aside rather
	// than sleeping.
	first := mustList(t, m)[0].Name
	if err := os.Rename(m.uploadsPath(first), m.uploadsPath("first.db")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(m.FilePath(first), m.FilePath("first.db")); err != nil {
		t.Fatal(err)
	}

	create()
	if got := mustList(t, m); len(got) != 1 || got[0].Name != "first.db" {
		t.Fatalf("unchanged database: got %v, want only first.db", got)
	}

	// Where uploads can't be snapshotted at all, duplicates must still go.
	if err := os.RemoveAll(m.uploadsPath("first.db")); err != nil {
		t.Fatal(err)
	}
	uploads := m.uploadsDir
	m.uploadsDir = dbPath // not a directory, so linking fails
	create()
	if got := mustList(t, m); len(got) != 1 || got[0].Name != "first.db" {
		t.Fatalf("without snapshots: got %v, want only first.db", got)
	}
	m.uploadsDir = uploads

	if _, err := db.Exec("INSERT INTO items DEFAULT VALUES"); err != nil {
		t.Fatalf("inserting row: %v", err)
	}
	create()
	if got := len(mustList(t, m)); got != 2 {
		t.Fatalf("changed database: got %d backups, want 2", got)
	}
}

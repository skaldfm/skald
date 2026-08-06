package database

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"sort"
	"strings"
)

// HasPending reports whether any migration file has not yet been applied. It is
// used to decide whether a pre-migration backup is warranted: taking one on
// every boot instead means a restart loop churns the whole retained history.
// A missing schema_migrations table means a fresh database, which needs no
// pre-migration backup of an empty schema.
func HasPending(db *sql.DB, fsys fs.FS) (bool, error) {
	var table string
	err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name='schema_migrations'`).Scan(&table)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("checking migrations table: %w", err)
	}

	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return false, fmt.Errorf("reading migrations directory: %w", err)
	}

	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".up.sql") {
			continue
		}
		version := strings.TrimSuffix(e.Name(), ".up.sql")
		var exists string
		err := db.QueryRow("SELECT version FROM schema_migrations WHERE version = ?", version).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil
		}
		if err != nil {
			return false, fmt.Errorf("checking migration %s: %w", version, err)
		}
	}
	return false, nil
}

func Migrate(db *sql.DB, fsys fs.FS) error {
	// Create migrations tracking table
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version TEXT PRIMARY KEY,
		applied_at DATETIME DEFAULT CURRENT_TIMESTAMP
	)`)
	if err != nil {
		return fmt.Errorf("creating migrations table: %w", err)
	}

	// Read migration files
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return fmt.Errorf("reading migrations directory: %w", err)
	}

	var files []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".up.sql") {
			files = append(files, e.Name())
		}
	}
	sort.Strings(files)

	// Apply pending migrations
	for _, file := range files {
		version := strings.TrimSuffix(file, ".up.sql")

		var exists string
		err := db.QueryRow("SELECT version FROM schema_migrations WHERE version = ?", version).Scan(&exists)
		if err == nil {
			continue // Already applied
		}
		if !errors.Is(err, sql.ErrNoRows) {
			// A real error (locked DB, I/O) must not be mistaken for "not
			// applied" — that would re-run the migration and fail on CREATE.
			return fmt.Errorf("checking migration %s: %w", version, err)
		}

		slog.Info("applying migration", "file", file)

		content, err := fs.ReadFile(fsys, file)
		if err != nil {
			return fmt.Errorf("reading migration %s: %w", file, err)
		}

		tx, err := db.Begin()
		if err != nil {
			return fmt.Errorf("beginning transaction for %s: %w", file, err)
		}

		if _, err := tx.Exec(string(content)); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("executing migration %s: %w", file, err)
		}

		if _, err := tx.Exec("INSERT INTO schema_migrations (version) VALUES (?)", version); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("recording migration %s: %w", file, err)
		}

		if err := tx.Commit(); err != nil {
			return fmt.Errorf("committing migration %s: %w", file, err)
		}

		slog.Info("applied migration", "file", file)
	}

	return nil
}

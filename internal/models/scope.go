package models

import (
	"database/sql"
	"strings"
)

// inList returns the "?,?,?" placeholders and matching args for an IN (...)
// clause. An empty list yields IN (), which SQLite accepts and never matches.
func inList(ids []int64) (string, []any) {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return strings.TrimSuffix(strings.Repeat("?,", len(ids)), ","), args
}

// queryIDSet runs a query returning a single ID column and collects it as a set.
func queryIDSet(db *sql.DB, query string, args ...any) (map[int64]bool, error) {
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	ids := make(map[int64]bool)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids[id] = true
	}
	return ids, rows.Err()
}

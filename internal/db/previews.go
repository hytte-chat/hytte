package db

import (
	"database/sql"
	"errors"
	"time"
)

// Secret returns the named 32-byte server secret, creating it on first use.
func (d *DB) Secret(name string) ([]byte, error) { return d.secret(name) }

// GetPreview reads a cached link preview (see internal/unfurl).
func (d *DB) GetPreview(key string) (data []byte, ok bool, fetched time.Time, found bool, err error) {
	var at int64
	err = d.sql.QueryRow(`SELECT data, ok, fetched_at FROM link_previews WHERE url_hash = ?`, key).Scan(&data, &ok, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, time.Time{}, false, nil
	}
	if err != nil {
		return nil, false, time.Time{}, false, err
	}
	return data, ok, time.Unix(at, 0), true, nil
}

// PutPreview caches a link preview and drops entries older than two days.
func (d *DB) PutPreview(key string, data []byte, ok bool) error {
	now := time.Now().Unix()
	if _, err := d.sql.Exec(`DELETE FROM link_previews WHERE fetched_at < ?`, now-2*86400); err != nil {
		return err
	}
	_, err := d.sql.Exec(`INSERT INTO link_previews (url_hash, data, ok, fetched_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (url_hash) DO UPDATE SET data = excluded.data, ok = excluded.ok, fetched_at = excluded.fetched_at`,
		key, data, ok, now)
	return err
}

package db

import (
	"database/sql"
	"errors"
)

// Config is a generic key/value store for application settings that don't fit
// the enum-validated server_settings table (e.g. SMTP host, port, credentials,
// and from-address).

// ConfigGet returns the stored value for key, or "" (ok=false) if unset.
func (d *DB) ConfigGet(key string) (string, bool, error) {
	var v string
	err := d.sql.QueryRow(`SELECT value FROM config WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return v, true, nil
}

// ConfigSet stores value for key (upsert).
func (d *DB) ConfigSet(key, value string) error {
	_, err := d.sql.Exec(`INSERT INTO config (key, value) VALUES (?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// ConfigAll returns every stored config key/value pair.
func (d *DB) ConfigAll() (map[string]string, error) {
	rows, err := d.sql.Query(`SELECT key, value FROM config`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

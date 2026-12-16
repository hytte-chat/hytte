package db

import "time"

// RecordUpload tracks an encrypted upload's owner, optional channel, and size
// for per-user quotas and channel-deletion cleanup (HYT-08c).
func (d *DB) RecordUpload(name string, userID, channelID, size int64) error {
	var ch any
	if channelID > 0 {
		ch = channelID
	}
	_, err := d.sql.Exec(`INSERT INTO uploads (name, user_id, channel_id, size, created_at) VALUES (?, ?, ?, ?, ?)`,
		name, userID, ch, size, time.Now().Unix())
	return err
}

// UserUploadBytes returns the total bytes currently stored by userID.
func (d *DB) UserUploadBytes(userID int64) (int64, error) {
	var total int64
	err := d.sql.QueryRow(`SELECT COALESCE(SUM(size), 0) FROM uploads WHERE user_id = ?`, userID).Scan(&total)
	return total, err
}

// ChannelUploads returns the stored filenames associated with channelID.
func (d *DB) ChannelUploads(channelID int64) ([]string, error) {
	rows, err := d.sql.Query(`SELECT name FROM uploads WHERE channel_id = ?`, channelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

// DeleteChannelUploads removes upload metadata rows for channelID.
func (d *DB) DeleteChannelUploads(channelID int64) error {
	_, err := d.sql.Exec(`DELETE FROM uploads WHERE channel_id = ?`, channelID)
	return err
}

// UserStorageRow summarizes upload usage for one user (Phase 3.5).
type UserStorageRow struct {
	UserID   int64  `json:"userId"`
	Username string `json:"username"`
	Files    int    `json:"files"`
	Bytes    int64  `json:"bytes"`
}

// ChannelStorageRow summarizes upload usage for one conversation (Phase 3.5).
type ChannelStorageRow struct {
	ChannelID int64  `json:"channelId"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Files     int    `json:"files"`
	Bytes     int64  `json:"bytes"`
}

// StorageSummary holds tracked upload totals and breakdowns.
type StorageSummary struct {
	TotalFiles int                 `json:"totalFiles"`
	TotalBytes int64               `json:"totalBytes"`
	ByUser     []UserStorageRow    `json:"byUser"`
	ByChannel  []ChannelStorageRow `json:"byChannel"`
}

// StorageStats returns tracked upload totals grouped by user and channel.
func (d *DB) StorageStats() (StorageSummary, error) {
	var out StorageSummary
	out.ByUser = []UserStorageRow{}
	out.ByChannel = []ChannelStorageRow{}

	if err := d.sql.QueryRow(`SELECT COUNT(*), COALESCE(SUM(size), 0) FROM uploads`).Scan(&out.TotalFiles, &out.TotalBytes); err != nil {
		return out, err
	}

	urows, err := d.sql.Query(`
		SELECT u.id, u.username, COUNT(up.name), COALESCE(SUM(up.size), 0)
		FROM uploads up JOIN users u ON u.id = up.user_id
		GROUP BY u.id, u.username
		ORDER BY SUM(up.size) DESC`)
	if err != nil {
		return out, err
	}
	for urows.Next() {
		var r UserStorageRow
		if err := urows.Scan(&r.UserID, &r.Username, &r.Files, &r.Bytes); err != nil {
			urows.Close()
			return out, err
		}
		out.ByUser = append(out.ByUser, r)
	}
	urows.Close()
	if err := urows.Err(); err != nil {
		return out, err
	}

	crows, err := d.sql.Query(`
		SELECT COALESCE(c.id, 0), COALESCE(c.name, ''), COALESCE(c.kind, 'unassigned'),
		       COUNT(up.name), COALESCE(SUM(up.size), 0)
		FROM uploads up LEFT JOIN channels c ON c.id = up.channel_id
		GROUP BY COALESCE(c.id, 0), COALESCE(c.name, ''), COALESCE(c.kind, 'unassigned')
		ORDER BY SUM(up.size) DESC`)
	if err != nil {
		return out, err
	}
	for crows.Next() {
		var r ChannelStorageRow
		if err := crows.Scan(&r.ChannelID, &r.Name, &r.Kind, &r.Files, &r.Bytes); err != nil {
			crows.Close()
			return out, err
		}
		out.ByChannel = append(out.ByChannel, r)
	}
	crows.Close()
	return out, crows.Err()
}

// AllUploadNames returns the set of all tracked upload filenames.
func (d *DB) AllUploadNames() (map[string]bool, error) {
	rows, err := d.sql.Query(`SELECT name FROM uploads`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out[n] = true
	}
	return out, rows.Err()
}

// PruneOldUploads deletes tracked upload rows older than cutoffUnix and returns
// their stored filenames so the caller can remove them from disk.
func (d *DB) PruneOldUploads(cutoffUnix int64) ([]string, error) {
	rows, err := d.sql.Query(`SELECT name FROM uploads WHERE created_at < ?`, cutoffUnix)
	if err != nil {
		return nil, err
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return nil, err
		}
		names = append(names, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(names) > 0 {
		if _, err := d.sql.Exec(`DELETE FROM uploads WHERE created_at < ?`, cutoffUnix); err != nil {
			return nil, err
		}
	}
	return names, nil
}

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

package db

import (
	"errors"
	"time"
)

var ErrBadRetention = errors.New("retention must be 0 (off) or between 1 hour and 365 days")

const (
	MinRetentionSeconds = 3600
	MaxRetentionSeconds = 365 * 86400
)

// PrunedChannel summarizes messages and uploads removed by a retention sweep.
type PrunedChannel struct {
	ChannelID      int64
	CutoffMs       int64
	DeletedMsgs    int64
	DeletedUploads []string
}

// SetChannelRetention sets disappearing-message retention for channelID (0 = off).
func (d *DB) SetChannelRetention(channelID, seconds int64) error {
	if seconds != 0 && (seconds < MinRetentionSeconds || seconds > MaxRetentionSeconds) {
		return ErrBadRetention
	}
	res, err := d.sql.Exec(`UPDATE channels SET retention_seconds = ? WHERE id = ? AND archived = 0`, seconds, channelID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// PruneExpiredMessages deletes unpinned messages (and tracked uploads) older
// than each channel's retention_seconds at now.
func (d *DB) PruneExpiredMessages(now time.Time) ([]PrunedChannel, error) {
	rows, err := d.sql.Query(`SELECT id, retention_seconds FROM channels WHERE retention_seconds > 0 AND archived = 0`)
	if err != nil {
		return nil, err
	}
	type target struct {
		id  int64
		sec int64
	}
	var targets []target
	for rows.Next() {
		var t target
		if err := rows.Scan(&t.id, &t.sec); err != nil {
			rows.Close()
			return nil, err
		}
		targets = append(targets, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	nowMs := now.UnixMilli()
	var results []PrunedChannel
	for _, t := range targets {
		cutoffMs := nowMs - t.sec*1000
		cutoffSec := cutoffMs / 1000

		tx, err := d.sql.Begin()
		if err != nil {
			return results, err
		}
		// Reports keep no copy of what disappears: the ciphertext snapshot
		// always goes; a resolved report loses the text too (an open one
		// keeps what the reporter chose to show the admins until resolved).
		if _, err := tx.Exec(`
			UPDATE reports SET envelope = '',
				content = CASE WHEN resolved_at IS NULL THEN content ELSE '' END
			WHERE message_id IN (SELECT id FROM messages WHERE channel_id = ? AND created_at < ?)`,
			t.id, cutoffMs); err != nil {
			tx.Rollback()
			return results, err
		}
		// L-13: pinned messages disappear too (their pins cascade).
		res, err := tx.Exec(`
			DELETE FROM messages
			WHERE channel_id = ?
			  AND created_at < ?`,
			t.id, cutoffMs,
		)
		if err != nil {
			tx.Rollback()
			return results, err
		}
		deletedMsgs, _ := res.RowsAffected()

		urows, err := tx.Query(`SELECT name FROM uploads WHERE channel_id = ? AND created_at < ?`, t.id, cutoffSec)
		if err != nil {
			tx.Rollback()
			return results, err
		}
		var upNames []string
		for urows.Next() {
			var n string
			if err := urows.Scan(&n); err != nil {
				urows.Close()
				tx.Rollback()
				return results, err
			}
			upNames = append(upNames, n)
		}
		urows.Close()
		if len(upNames) > 0 {
			if _, err := tx.Exec(`DELETE FROM uploads WHERE channel_id = ? AND created_at < ?`, t.id, cutoffSec); err != nil {
				tx.Rollback()
				return results, err
			}
		}
		if err := tx.Commit(); err != nil {
			return results, err
		}
		if deletedMsgs > 0 || len(upNames) > 0 {
			results = append(results, PrunedChannel{
				ChannelID:      t.id,
				CutoffMs:       cutoffMs,
				DeletedMsgs:    deletedMsgs,
				DeletedUploads: upNames,
			})
		}
	}
	return results, nil
}

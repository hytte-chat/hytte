package db

import (
	"database/sql"
	"errors"
	"regexp"
	"time"
)

// MaxPrefsBytes caps a user's sealed preferences blob.
const MaxPrefsBytes = 64 << 10

var (
	// ErrBadPrefs: not a self-sealed ("S1:<keyId>:<base64>") blob, or too big.
	ErrBadPrefs = errors.New("invalid preferences")
	// ErrPrefsConflict: another device saved first; reload and retry.
	ErrPrefsConflict = errors.New("preferences changed on another device")
)

var sealedSelfRE = regexp.MustCompile(`^S1:[1-9][0-9]{0,18}:[A-Za-z0-9+/]+={0,2}$`)

// Prefs is a user's sealed client preferences. Version 0 means none saved.
type Prefs struct {
	Data    string `json:"data"`
	Version int64  `json:"version"`
}

// GetPrefs returns userID's preferences (zero Prefs if none were saved).
func (d *DB) GetPrefs(userID int64) (Prefs, error) {
	var p Prefs
	err := d.sql.QueryRow(`SELECT data, version FROM user_prefs WHERE user_id = ?`, userID).Scan(&p.Data, &p.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return Prefs{}, nil
	}
	return p, err
}

// SetPrefs stores data as userID's preferences if base is the version
// stored now (0 for none). It returns the new version, or ErrPrefsConflict
// with the stored preferences when another device saved meanwhile.
func (d *DB) SetPrefs(userID int64, data string, base int64) (Prefs, error) {
	if len(data) > MaxPrefsBytes || !sealedSelfRE.MatchString(data) || base < 0 {
		return Prefs{}, ErrBadPrefs
	}
	now := time.Now().UnixMilli()
	var res sql.Result
	var err error
	if base == 0 {
		res, err = d.sql.Exec(`INSERT INTO user_prefs (user_id, data, version, updated_at) VALUES (?, ?, 1, ?)
			ON CONFLICT(user_id) DO NOTHING`, userID, data, now)
	} else {
		res, err = d.sql.Exec(`UPDATE user_prefs SET data = ?, version = version + 1, updated_at = ?
			WHERE user_id = ? AND version = ?`, data, now, userID, base)
	}
	if err != nil {
		return Prefs{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		cur, err := d.GetPrefs(userID)
		if err != nil {
			return Prefs{}, err
		}
		return cur, ErrPrefsConflict
	}
	return Prefs{Data: data, Version: base + 1}, nil
}

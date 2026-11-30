package db

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

var (
	ErrInvalidUsername = errors.New("username must be 1-32 characters: letters, digits, '_' or '-'")
	ErrWeakPassword    = errors.New("password must be 8-72 bytes long")
	ErrUserExists      = errors.New("username is already taken")
	ErrBadCredentials  = errors.New("invalid username or password")
)

var usernameRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

// dummyHash is compared against when a username doesn't exist so a failed
// login takes the same time whether or not the user is real.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("hytte-dummy-password"), bcrypt.DefaultCost)

// User is an authenticated account.
type User struct {
	ID       int64
	Username string
}

func validatePassword(pw string) error {
	// bcrypt silently ignores bytes past 72; reject instead of truncating.
	if len(pw) < 8 || len(pw) > 72 {
		return ErrWeakPassword
	}
	return nil
}

// ValidUsername reports whether name is an acceptable username.
func ValidUsername(name string) bool { return usernameRE.MatchString(name) }

// CreateUser registers a new user and returns it.
func (d *DB) CreateUser(username, password string) (User, error) {
	username = strings.TrimSpace(username)
	if !ValidUsername(username) {
		return User{}, ErrInvalidUsername
	}
	if err := validatePassword(password); err != nil {
		return User{}, err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return User{}, err
	}
	res, err := d.sql.Exec(
		`INSERT INTO users (username, password_hash, created_at) VALUES (?, ?, ?)`,
		username, string(hash), time.Now().Unix(),
	)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return User{}, ErrUserExists
		}
		return User{}, fmt.Errorf("creating user: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return User{}, err
	}
	return User{ID: id, Username: username}, nil
}

// AuthenticateUser checks a username/password pair. On any mismatch it returns
// ErrBadCredentials without revealing which part was wrong.
func (d *DB) AuthenticateUser(username, password string) (User, error) {
	var u User
	var hash string
	err := d.sql.QueryRow(
		`SELECT id, username, password_hash FROM users WHERE username = ?`,
		strings.TrimSpace(username),
	).Scan(&u.ID, &u.Username, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(password))
		return User{}, ErrBadCredentials
	}
	if err != nil {
		return User{}, err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return User{}, ErrBadCredentials
	}
	return u, nil
}

// ChangePassword verifies oldPassword and replaces it with newPassword.
func (d *DB) ChangePassword(userID int64, oldPassword, newPassword string) error {
	var hash string
	err := d.sql.QueryRow(`SELECT password_hash FROM users WHERE id = ?`, userID).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(oldPassword)) != nil {
		return ErrBadCredentials
	}
	if err := validatePassword(newPassword); err != nil {
		return err
	}
	newHash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	_, err = d.sql.Exec(`UPDATE users SET password_hash = ? WHERE id = ?`, string(newHash), userID)
	return err
}

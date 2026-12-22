package db

import (
	"database/sql"
	"errors"
	"sort"
	"strings"
	"time"
)

// User groups (1.3): a handle (@backend) that mentions its members. Groups
// and their members are public to everyone on the server, like the people
// list; mentions stay inside the encrypted messages.

const (
	MaxGroups            = 500
	MaxGroupMembers      = 1000
	MaxGroupName         = 64
	MaxGroupDescription  = 250
	maxGroupMembersBatch = 200
)

var (
	ErrBadGroup       = errors.New("a group needs a handle of 1-32 letters, digits, '_' or '-', and a name")
	ErrGroupHandle    = errors.New("that handle is taken by a person or another group")
	ErrGroupReserved  = errors.New("that handle is reserved")
	ErrTooManyGroups  = errors.New("this server has the most user groups there can be")
	ErrGroupTooLarge  = errors.New("a group can have at most 1000 members")
	ErrGroupForbidden = errors.New("only the group's creator or an admin can change it")
)

// reservedHandles mean something else in a mention.
var reservedHandles = map[string]bool{"channel": true, "all": true, "here": true, "everyone": true}

// Group is a user group with its members' usernames (sorted).
type Group struct {
	ID          int64    `json:"id"`
	Handle      string   `json:"handle"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	CreatedBy   string   `json:"createdBy,omitempty"`
	CreatedAt   int64    `json:"createdAt"`
	Members     []string `json:"members"`

	CreatorID int64 `json:"-"`
}

func cleanGroupText(name, description string) (string, string, error) {
	name = strings.TrimSpace(name)
	description = strings.TrimSpace(description)
	if name == "" || len([]rune(name)) > MaxGroupName || len([]rune(description)) > MaxGroupDescription ||
		strings.ContainsAny(name, "\r\n") {
		return "", "", ErrBadGroup
	}
	return name, description, nil
}

// CreateGroup adds a group made by creator with the given members.
func (d *DB) CreateGroup(handle, name, description string, creator int64, members []int64) (Group, error) {
	handle = strings.TrimSpace(handle)
	if !ValidUsername(handle) {
		return Group{}, ErrBadGroup
	}
	if reservedHandles[strings.ToLower(handle)] {
		return Group{}, ErrGroupReserved
	}
	name, description, err := cleanGroupText(name, description)
	if err != nil {
		return Group{}, err
	}
	if len(members) > MaxGroupMembers {
		return Group{}, ErrGroupTooLarge
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return Group{}, err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM user_groups`).Scan(&n); err != nil {
		return Group{}, err
	}
	if n >= MaxGroups {
		return Group{}, ErrTooManyGroups
	}
	res, err := tx.Exec(`INSERT INTO user_groups (handle, name, description, created_by, created_at) VALUES (?, ?, ?, ?, ?)`,
		handle, name, description, creator, time.Now().Unix())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return Group{}, ErrGroupHandle
		}
		return Group{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Group{}, err
	}
	if err := addGroupMembers(tx, id, members); err != nil {
		return Group{}, err
	}
	if err := tx.Commit(); err != nil {
		return Group{}, err
	}
	return d.GetGroup(id)
}

// addGroupMembers adds existing, not deleted users (others are skipped).
func addGroupMembers(tx *sql.Tx, id int64, members []int64) error {
	for _, uid := range members {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO user_group_members (group_id, user_id)
			SELECT ?, id FROM users WHERE id = ? AND deleted = 0`, id, uid); err != nil {
			return err
		}
	}
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM user_group_members WHERE group_id = ?`, id).Scan(&n); err != nil {
		return err
	}
	if n > MaxGroupMembers {
		return ErrGroupTooLarge
	}
	return nil
}

// GetGroup returns group id (ErrNotFound if there is none).
func (d *DB) GetGroup(id int64) (Group, error) {
	gs, err := d.groups(`WHERE g.id = ?`, id)
	if err != nil {
		return Group{}, err
	}
	if len(gs) == 0 {
		return Group{}, ErrNotFound
	}
	return gs[0], nil
}

// Groups returns every group, by handle.
func (d *DB) Groups() ([]Group, error) { return d.groups(``) }

func (d *DB) groups(where string, args ...any) ([]Group, error) {
	rows, err := d.sql.Query(`SELECT g.id, g.handle, g.name, g.description, COALESCE(u.username, ''), COALESCE(g.created_by, 0), g.created_at
		FROM user_groups g LEFT JOIN users u ON u.id = g.created_by AND u.deleted = 0 `+where+` ORDER BY g.handle`, args...)
	if err != nil {
		return nil, err
	}
	out := []Group{}
	byID := map[int64]int{}
	for rows.Next() {
		var g Group
		if err := rows.Scan(&g.ID, &g.Handle, &g.Name, &g.Description, &g.CreatedBy, &g.CreatorID, &g.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		g.Members = []string{}
		byID[g.ID] = len(out)
		out = append(out, g)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}
	q := `SELECT m.group_id, u.username FROM user_group_members m JOIN users u ON u.id = m.user_id WHERE u.deleted = 0`
	var margs []any
	if len(out) == 1 {
		q += ` AND m.group_id = ?`
		margs = append(margs, out[0].ID)
	}
	mrows, err := d.sql.Query(q, margs...)
	if err != nil {
		return nil, err
	}
	defer mrows.Close()
	for mrows.Next() {
		var gid int64
		var name string
		if err := mrows.Scan(&gid, &name); err != nil {
			return nil, err
		}
		if i, ok := byID[gid]; ok {
			out[i].Members = append(out[i].Members, name)
		}
	}
	for i := range out {
		sort.Slice(out[i].Members, func(a, b int) bool {
			return strings.ToLower(out[i].Members[a]) < strings.ToLower(out[i].Members[b])
		})
	}
	return out, mrows.Err()
}

// UpdateGroup changes a group's name and description.
func (d *DB) UpdateGroup(id int64, name, description string) (Group, error) {
	name, description, err := cleanGroupText(name, description)
	if err != nil {
		return Group{}, err
	}
	res, err := d.sql.Exec(`UPDATE user_groups SET name = ?, description = ? WHERE id = ?`, name, description, id)
	if err != nil {
		return Group{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Group{}, ErrNotFound
	}
	return d.GetGroup(id)
}

// SetGroupMembers adds and removes members of group id.
func (d *DB) SetGroupMembers(id int64, add, remove []int64) (Group, error) {
	if len(add) > maxGroupMembersBatch || len(remove) > maxGroupMembersBatch {
		return Group{}, ErrGroupTooLarge
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return Group{}, err
	}
	defer tx.Rollback()
	var exists bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM user_groups WHERE id = ?)`, id).Scan(&exists); err != nil {
		return Group{}, err
	}
	if !exists {
		return Group{}, ErrNotFound
	}
	for _, uid := range remove {
		if _, err := tx.Exec(`DELETE FROM user_group_members WHERE group_id = ? AND user_id = ?`, id, uid); err != nil {
			return Group{}, err
		}
	}
	if err := addGroupMembers(tx, id, add); err != nil {
		return Group{}, err
	}
	if err := tx.Commit(); err != nil {
		return Group{}, err
	}
	return d.GetGroup(id)
}

// DeleteGroup removes group id and its memberships.
func (d *DB) DeleteGroup(id int64) error {
	res, err := d.sql.Exec(`DELETE FROM user_groups WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// GroupHandlesOf returns the handles of the groups userID is in.
func (d *DB) GroupHandlesOf(userID int64) ([]string, error) {
	rows, err := d.sql.Query(`SELECT g.handle FROM user_groups g JOIN user_group_members m ON m.group_id = g.id
		WHERE m.user_id = ? ORDER BY g.handle`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

package chat

import (
	"errors"

	"hyttechat.com/hytte/internal/db"
)

// ErrBotGroups: bot accounts don't create or manage user groups.
var ErrBotGroups = errors.New("bots can't manage user groups")

// Groups returns every user group.
func (c *Chat) Groups() ([]db.Group, error) { return c.db.Groups() }

// CreateGroup makes a group owned by userID. The "groups" server setting
// decides whether everyone or only admins may (D2).
func (c *Chat) CreateGroup(userID int64, handle, name, description string, memberNames []string) (db.Group, error) {
	if len(memberNames) > maxNamesPerRequest {
		return db.Group{}, ErrTooMany
	}
	f, err := c.db.Flags(userID)
	if err != nil {
		return db.Group{}, err
	}
	if f.Bot {
		return db.Group{}, ErrBotGroups
	}
	if err := c.adminsOnly(userID, func(s db.ServerSettings) bool { return s.Groups != "everyone" }); err != nil {
		return db.Group{}, err
	}
	ids, err := c.db.UserIDs(memberNames)
	if err != nil {
		return db.Group{}, err
	}
	return c.db.CreateGroup(handle, name, description, userID, ids)
}

// manageable returns group id if userID may change it: its creator or an
// admin.
func (c *Chat) manageable(userID, id int64) (db.Group, error) {
	g, err := c.db.GetGroup(id)
	if err != nil {
		return db.Group{}, err
	}
	f, err := c.db.Flags(userID)
	if err != nil {
		return db.Group{}, err
	}
	if f.Bot {
		return db.Group{}, ErrBotGroups
	}
	if !f.Admin && g.CreatorID != userID {
		return db.Group{}, db.ErrGroupForbidden
	}
	return g, nil
}

// UpdateGroup renames a group or changes its description.
func (c *Chat) UpdateGroup(userID, id int64, name, description string) (db.Group, error) {
	if _, err := c.manageable(userID, id); err != nil {
		return db.Group{}, err
	}
	return c.db.UpdateGroup(id, name, description)
}

// SetGroupMembers adds and removes members by username. Anyone may remove
// themselves (leave); everything else needs the creator or an admin.
func (c *Chat) SetGroupMembers(userID, id int64, add, remove []string) (db.Group, error) {
	if len(add) > maxNamesPerRequest || len(remove) > maxNamesPerRequest {
		return db.Group{}, ErrTooMany
	}
	addIDs, err := c.db.UserIDs(add)
	if err != nil {
		return db.Group{}, err
	}
	removeIDs, err := c.removableIDs(remove)
	if err != nil {
		return db.Group{}, err
	}
	leaving := len(addIDs) == 0 && len(removeIDs) == 1 && removeIDs[0] == userID
	if !leaving {
		if _, err := c.manageable(userID, id); err != nil {
			return db.Group{}, err
		}
	}
	return c.db.SetGroupMembers(id, addIDs, removeIDs)
}

// removableIDs resolves names to remove, including disabled accounts.
func (c *Chat) removableIDs(names []string) ([]int64, error) {
	out := make([]int64, 0, len(names))
	for _, n := range names {
		u, err := c.db.UserByName(n)
		if err != nil {
			return nil, err
		}
		out = append(out, u.ID)
	}
	return out, nil
}

// DeleteGroup deletes a group (creator or admin).
func (c *Chat) DeleteGroup(userID, id int64) (db.Group, error) {
	g, err := c.manageable(userID, id)
	if err != nil {
		return db.Group{}, err
	}
	return g, c.db.DeleteGroup(id)
}

// Audit records a change in the admin audit log.
func (c *Chat) Audit(actor, action, target, detail string) {
	_ = c.db.Audit(actor, action, target, detail)
}

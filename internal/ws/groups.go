package ws

import (
	"strings"

	"hyttechat.com/hytte/internal/db"
)

// User groups (1.3). Groups and their members are public metadata, sent to
// everyone in hello and whenever they change.

type groupEvent struct {
	Type  string   `json:"type"` // "group"
	Group db.Group `json:"group"`
}

type groupRemovedEvent struct {
	Type string `json:"type"` // "groupRemoved"
	ID   int64  `json:"id"`
}

func (c *Client) handleGroupPacket(typ string, decode func(any) bool) bool {
	ch := c.hub.chat
	switch typ {
	case "createGroup", "updateGroup", "groupMembers", "deleteGroup":
	default:
		return false
	}
	if !c.hub.limiter.allow(c.UserID, "groups", 30, 10) {
		c.sendError("changing user groups too quickly — slow down")
		return true
	}
	var in struct {
		ID          int64    `json:"id"`
		Handle      string   `json:"handle"`
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Members     []string `json:"members"`
		Add         []string `json:"add"`
		Remove      []string `json:"remove"`
	}
	if !decode(&in) {
		return true
	}
	var (
		g   db.Group
		err error
	)
	switch typ {
	case "createGroup":
		g, err = ch.CreateGroup(c.UserID, in.Handle, in.Name, in.Description, in.Members)
		if err == nil {
			ch.Audit(c.Username, "group create", "@"+g.Handle, strings.Join(g.Members, ", "))
		}
	case "updateGroup":
		g, err = ch.UpdateGroup(c.UserID, in.ID, in.Name, in.Description)
		if err == nil {
			ch.Audit(c.Username, "group update", "@"+g.Handle, g.Name)
		}
	case "groupMembers":
		g, err = ch.SetGroupMembers(c.UserID, in.ID, in.Add, in.Remove)
		if err == nil {
			detail := ""
			if len(in.Add) > 0 {
				detail = "added " + strings.Join(in.Add, ", ")
			}
			if len(in.Remove) > 0 {
				detail = strings.TrimSpace(detail + " removed " + strings.Join(in.Remove, ", "))
			}
			ch.Audit(c.Username, "group members", "@"+g.Handle, detail)
		}
	case "deleteGroup":
		g, err = ch.DeleteGroup(c.UserID, in.ID)
		if err == nil {
			ch.Audit(c.Username, "group delete", "@"+g.Handle, "")
			c.hub.Broadcast(groupRemovedEvent{Type: "groupRemoved", ID: g.ID})
			return true
		}
	}
	if err != nil {
		c.fail("Changing the user group", err)
		return true
	}
	c.hub.Broadcast(groupEvent{Type: "group", Group: g})
	return true
}

// GroupsChanged re-announces every group (after an account was deleted or
// renamed, which changes member lists).
func (h *Hub) GroupsChanged() {
	gs, err := h.chat.Groups()
	if err != nil {
		return
	}
	for _, g := range gs {
		h.Broadcast(groupEvent{Type: "group", Group: g})
	}
}

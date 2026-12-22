package client

import (
	"encoding/json"
	"sort"
	"strings"
)

// Group is a user group (1.3): a handle such as @backend that mentions its
// members. Groups are public on the server, like the people list.
type Group struct {
	ID          int64    `json:"id"`
	Handle      string   `json:"handle"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	CreatedBy   string   `json:"createdBy,omitempty"`
	Members     []string `json:"members"`
}

// Groups returns the server's user groups, by handle.
func (c *Client) Groups() []Group {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Group, 0, len(c.st.groups))
	for _, g := range c.st.groups {
		g.Members = append([]string(nil), g.Members...)
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Handle) < strings.ToLower(out[j].Handle) })
	return out
}

// Group returns the group with handle (case-insensitive).
func (c *Client) Group(handle string) (Group, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, g := range c.st.groups {
		if strings.EqualFold(g.Handle, handle) {
			g.Members = append([]string(nil), g.Members...)
			return g, true
		}
	}
	return Group{}, false
}

func (c *Client) onGroupEvent(typ string, data []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if typ == "groupRemoved" {
		var ev struct {
			ID int64 `json:"id"`
		}
		if json.Unmarshal(data, &ev) == nil {
			delete(c.st.groups, ev.ID)
		}
		return
	}
	var ev struct {
		Group Group `json:"group"`
	}
	if json.Unmarshal(data, &ev) == nil && ev.Group.ID > 0 {
		c.st.groups[ev.Group.ID] = ev.Group
	}
}

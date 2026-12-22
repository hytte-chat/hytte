package client

import (
	"context"
	"encoding/json"

	"hyttechat.com/hytte/pkg/e2e"
)

// Sidebar sections and favourites (1.3) are kept on the server sealed to
// this account's identity ("sidebar-prefs"), as the web client writes
// them (static/js/prefs.js). This package reads them; editing them is left
// to the web client.

// FavouritesSection is the ID of the Favourites section.
const FavouritesSection = "fav"

// SidebarSection is a named group of conversations, in the user's order.
type SidebarSection struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Channels []int64 `json:"ids"`
	Sort     string  `json:"sort"` // manual, alpha or recent
}

// SidebarPrefs is the user's sidebar layout. Favourites is always first.
type SidebarPrefs struct {
	Sections []SidebarSection `json:"sections"`
}

// Favourites lists the favourite conversations.
func (p *SidebarPrefs) Favourites() []int64 {
	if p == nil {
		return nil
	}
	for _, s := range p.Sections {
		if s.ID == FavouritesSection {
			return s.Channels
		}
	}
	return nil
}

// SidebarPrefs loads and decrypts the sidebar layout. An account that never
// saved one, or one sealed to an earlier identity key, gets an empty layout.
func (c *Client) SidebarPrefs(ctx context.Context) (*SidebarPrefs, error) {
	data, err := c.await(ctx, "prefs", func() error {
		return c.send(ctx, "getPrefs", map[string]any{})
	})
	if err != nil {
		return nil, err
	}
	var ev struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(data, &ev); err != nil {
		return nil, err
	}
	return c.openPrefs(ev.Data), nil
}

func (c *Client) openPrefs(sealed string) *SidebarPrefs {
	out := &SidebarPrefs{Sections: []SidebarSection{{ID: FavouritesSection, Name: "Favourites", Channels: []int64{}}}}
	ident := c.Identity()
	if sealed == "" || ident == nil {
		return out
	}
	plain, err := e2e.OpenForSelf(ident.DH, ident.PubDH, ident.KeyID, "sidebar-prefs", sealed)
	if err != nil {
		return out
	}
	var raw SidebarPrefs
	if json.Unmarshal([]byte(plain), &raw) != nil {
		return out
	}
	seen := map[int64]bool{}
	var custom []SidebarSection
	for _, s := range raw.Sections {
		var ids []int64
		for _, id := range s.Channels {
			if id > 0 && !seen[id] && len(seen) < 500 {
				seen[id] = true
				ids = append(ids, id)
			}
		}
		if s.ID == FavouritesSection {
			out.Sections[0].Channels = ids
			continue
		}
		if s.ID == "" || len(custom) >= 30 {
			continue
		}
		s.Name = clip(s.Name, 40)
		if s.Name == "" {
			s.Name = "Section"
		}
		s.Channels = ids
		custom = append(custom, s)
	}
	out.Sections = append(out.Sections, custom...)
	return out
}

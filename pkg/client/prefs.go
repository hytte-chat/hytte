package client

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"strings"
	"unicode/utf8"

	"hyttechat.com/hytte/pkg/e2e"
)

// Sidebar sections and favourites (1.3) are kept on the server sealed to
// this account's identity ("sidebar-prefs") with a version counter. This
// is the same data model and the same operations as the web client
// (static/js/prefs.js): a change is a list of operations, and a save that
// lost a race against another device is replayed on that device's version
// instead of overwriting it.

// FavouritesSection is the ID of the Favourites section.
const FavouritesSection = "fav"

// Section sort orders.
const (
	SortManual = "manual"
	SortAlpha  = "alpha"
	SortRecent = "recent"
)

// Limits of the sidebar layout (as in the web client).
const (
	MaxSidebarSections = 30  // custom sections, Favourites not counted
	MaxSidebarEntries  = 500 // conversations placed in sections
	MaxSectionName     = 40  // characters
)

// SidebarSection is a named group of conversations, in the user's order.
type SidebarSection struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Channels  []int64 `json:"ids"`
	Sort      string  `json:"sort"` // SortManual, SortAlpha or SortRecent
	Collapsed bool    `json:"c"`
}

// SidebarPrefs is the user's sidebar layout. Favourites is always first; a
// conversation is in at most one section.
type SidebarPrefs struct {
	V        int              `json:"v"`
	Sections []SidebarSection `json:"sections"`
	// Collapsed state of the built-in Channels and Direct messages groups.
	Collapsed struct {
		Channels bool `json:"channels"`
		DMs      bool `json:"dms"`
	} `json:"c"`
}

// Favourites lists the favourite conversations.
func (p *SidebarPrefs) Favourites() []int64 {
	if s := p.Section(FavouritesSection); s != nil {
		return s.Channels
	}
	return nil
}

// Section returns the section with this id, or nil.
func (p *SidebarPrefs) Section(id string) *SidebarSection {
	if p == nil {
		return nil
	}
	for i := range p.Sections {
		if p.Sections[i].ID == id {
			return &p.Sections[i]
		}
	}
	return nil
}

// SectionOf returns the id of the section holding channel, or "".
func (p *SidebarPrefs) SectionOf(channel int64) string {
	if p == nil {
		return ""
	}
	for _, s := range p.Sections {
		for _, id := range s.Channels {
			if id == channel {
				return s.ID
			}
		}
	}
	return ""
}

func (p *SidebarPrefs) count() int {
	n := 0
	for _, s := range p.Sections {
		n += len(s.Channels)
	}
	return n
}

func (p *SidebarPrefs) clone() *SidebarPrefs {
	out := *p
	out.Sections = make([]SidebarSection, len(p.Sections))
	for i, s := range p.Sections {
		s.Channels = append([]int64{}, s.Channels...)
		out.Sections[i] = s
	}
	return &out
}

func defaultPrefs() *SidebarPrefs {
	return &SidebarPrefs{V: 1, Sections: []SidebarSection{{ID: FavouritesSection, Name: "Favourites", Channels: []int64{}, Sort: SortManual}}}
}

var (
	sectionIDRE = regexp.MustCompile(`^[a-z0-9]{1,16}$`)
	ctrlRE      = regexp.MustCompile(`[\x00-\x1f\x7f]`)
	spacesRE    = regexp.MustCompile(`\s+`)
)

// cleanSectionName matches the web client: no control characters, spaces
// collapsed, at most 40 characters (UTF-16 units there; runes here, which
// agree for all but astral characters).
func cleanSectionName(n string) string {
	if !utf8.ValidString(n) {
		n = strings.ToValidUTF8(n, "")
	}
	n = strings.TrimSpace(spacesRE.ReplaceAllString(ctrlRE.ReplaceAllString(n, " "), " "))
	return clip(n, MaxSectionName)
}

func validSort(s string) bool { return s == SortManual || s == SortAlpha || s == SortRecent }

// normalize makes any decoded layout valid, as the web client's normalize.
func normalizePrefs(raw *SidebarPrefs) *SidebarPrefs {
	out := defaultPrefs()
	if raw == nil {
		return out
	}
	seen := map[int64]bool{}
	ids := map[string]bool{}
	var fav *SidebarSection
	var custom []SidebarSection
	for _, s := range raw.Sections {
		if !sectionIDRE.MatchString(s.ID) || ids[s.ID] {
			continue
		}
		if s.ID != FavouritesSection && len(custom) >= MaxSidebarSections {
			continue
		}
		ids[s.ID] = true
		list := []int64{}
		for _, id := range s.Channels {
			if id > 0 && !seen[id] && len(seen) < MaxSidebarEntries {
				seen[id] = true
				list = append(list, id)
			}
		}
		sec := SidebarSection{ID: s.ID, Name: cleanSectionName(s.Name), Channels: list, Sort: s.Sort, Collapsed: s.Collapsed}
		if !validSort(sec.Sort) {
			sec.Sort = SortManual
		}
		if s.ID == FavouritesSection {
			sec.Name = "Favourites"
			fav = &sec
			continue
		}
		if sec.Name == "" {
			sec.Name = "Section"
		}
		custom = append(custom, sec)
	}
	if fav != nil {
		out.Sections[0] = *fav
	}
	out.Sections = append(out.Sections, custom...)
	out.Collapsed = raw.Collapsed
	return out
}

// SidebarOp is one change to the sidebar layout. Make them with the
// functions below; an invalid one changes nothing.
type SidebarOp struct {
	Op    string `json:"op"`
	Ch    int64  `json:"ch,omitempty"`
	To    string `json:"to,omitempty"`
	Index *int   `json:"index,omitempty"`
	ID    string `json:"id,omitempty"`
	Name  string `json:"name,omitempty"`
	Sort  string `json:"sort,omitempty"`
	Key   string `json:"key,omitempty"`
	On    bool   `json:"on,omitempty"`
}

// PlaceChannel moves a conversation into section to ("" = no section,
// back to Channels or Direct messages), at the end.
func PlaceChannel(ch int64, to string) SidebarOp { return SidebarOp{Op: "place", Ch: ch, To: to} }

// PlaceChannelAt moves a conversation into section to at position index.
func PlaceChannelAt(ch int64, to string, index int) SidebarOp {
	return SidebarOp{Op: "place", Ch: ch, To: to, Index: &index}
}

// AddSection creates a section (id from NewSectionID).
func AddSection(id, name string) SidebarOp { return SidebarOp{Op: "addSection", ID: id, Name: name} }

// RenameSection renames a custom section.
func RenameSection(id, name string) SidebarOp {
	return SidebarOp{Op: "renameSection", ID: id, Name: name}
}

// DeleteSection deletes a custom section; its conversations go back to
// Channels or Direct messages.
func DeleteSection(id string) SidebarOp { return SidebarOp{Op: "deleteSection", ID: id} }

// MoveSection puts a custom section at position index (1 = first after
// Favourites).
func MoveSection(id string, index int) SidebarOp {
	return SidebarOp{Op: "moveSection", ID: id, Index: &index}
}

// SortSection sets a section's order: SortManual, SortAlpha or SortRecent.
func SortSection(id, sort string) SidebarOp { return SidebarOp{Op: "sort", ID: id, Sort: sort} }

// CollapseSection collapses or expands a section, or the built-in groups
// "channels" and "dms".
func CollapseSection(key string, on bool) SidebarOp {
	return SidebarOp{Op: "collapse", Key: key, On: on}
}

// NewSectionID returns a random section id.
func NewSectionID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	out := make([]byte, len(b))
	const digits = "0123456789abcdefghijklmnopqrstuvwxyz"
	for i, x := range b {
		out[i] = digits[int(x)%36]
	}
	return string(out)
}

// ApplySidebarOps returns p with ops applied, without saving anything.
func ApplySidebarOps(p *SidebarPrefs, ops ...SidebarOp) *SidebarPrefs {
	st := normalizePrefs(p)
	for _, op := range ops {
		st = applyOp(st, op)
	}
	return st
}

func applyOp(state *SidebarPrefs, op SidebarOp) *SidebarPrefs {
	st := normalizePrefs(state).clone()
	switch op.Op {
	case "place":
		if op.Ch <= 0 {
			return st
		}
		var to *SidebarSection
		if op.To != "" {
			if to = st.Section(op.To); to == nil {
				return st
			}
		}
		cur := st.SectionOf(op.Ch)
		if to != nil && cur == "" && st.count() >= MaxSidebarEntries {
			return st
		}
		for i := range st.Sections {
			s := &st.Sections[i]
			for k, id := range s.Channels {
				if id == op.Ch {
					s.Channels = append(s.Channels[:k], s.Channels[k+1:]...)
					break
				}
			}
		}
		if to != nil {
			at := len(to.Channels)
			if op.Index != nil && *op.Index >= 0 && *op.Index < at {
				at = *op.Index
			}
			to.Channels = append(to.Channels[:at], append([]int64{op.Ch}, to.Channels[at:]...)...)
		}
	case "addSection":
		name := cleanSectionName(op.Name)
		if name == "" || !sectionIDRE.MatchString(op.ID) || op.ID == FavouritesSection || st.Section(op.ID) != nil {
			return st
		}
		if len(st.Sections)-1 >= MaxSidebarSections {
			return st
		}
		st.Sections = append(st.Sections, SidebarSection{ID: op.ID, Name: name, Channels: []int64{}, Sort: SortManual})
	case "renameSection":
		if s := st.Section(op.ID); s != nil && s.ID != FavouritesSection && cleanSectionName(op.Name) != "" {
			s.Name = cleanSectionName(op.Name)
		}
	case "deleteSection":
		if op.ID == FavouritesSection {
			return st
		}
		for i, s := range st.Sections {
			if s.ID == op.ID {
				st.Sections = append(st.Sections[:i], st.Sections[i+1:]...)
				break
			}
		}
	case "moveSection":
		i := -1
		for k, s := range st.Sections {
			if s.ID == op.ID {
				i = k
			}
		}
		if i <= 0 || op.Index == nil {
			return st
		}
		j := int(math.Max(1, math.Min(float64(len(st.Sections)-1), float64(*op.Index))))
		moved := st.Sections[i]
		st.Sections = append(st.Sections[:i], st.Sections[i+1:]...)
		st.Sections = append(st.Sections[:j], append([]SidebarSection{moved}, st.Sections[j:]...)...)
	case "collapse":
		switch op.Key {
		case "channels":
			st.Collapsed.Channels = op.On
		case "dms":
			st.Collapsed.DMs = op.On
		default:
			if s := st.Section(op.Key); s != nil {
				s.Collapsed = op.On
			}
		}
	case "sort":
		if s := st.Section(op.ID); s != nil && validSort(op.Sort) {
			s.Sort = op.Sort
		}
	}
	return st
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

// ErrPrefsBusy means the layout kept changing on other devices while
// saving; try again.
var ErrPrefsBusy = errors.New("client: sidebar layout changed on another device while saving, try again")

// UpdateSidebar applies ops to the current sidebar layout, saves it and
// returns it. If another device saved first, ops are replayed on its
// version. Handlers.Prefs also fires with the result.
func (c *Client) UpdateSidebar(ctx context.Context, ops ...SidebarOp) (*SidebarPrefs, error) {
	ident := c.Identity()
	if ident == nil {
		return nil, ErrNoIdentity
	}
	c.prefsSave.Lock()
	defer c.prefsSave.Unlock()
	c.mu.Lock()
	known := c.prefsKnown
	c.mu.Unlock()
	if !known {
		if _, err := c.SidebarPrefs(ctx); err != nil {
			return nil, err
		}
	}
	for attempt := 0; attempt < 5; attempt++ {
		c.mu.Lock()
		base, version := c.prefsData, c.prefsVersion
		c.mu.Unlock()
		next := ApplySidebarOps(c.openPrefs(base), ops...)
		plain, err := json.Marshal(next)
		if err != nil {
			return nil, err
		}
		sealed, err := e2e.SealForSelf(ident.DH, ident.PubDH, ident.KeyID, "sidebar-prefs", string(plain))
		if err != nil {
			return nil, err
		}
		var rb [8]byte
		_, _ = rand.Read(rb[:])
		rid := hex.EncodeToString(rb[:])
		data, err := c.await(ctx, "prefsSave:"+rid, func() error {
			return c.send(ctx, "setPrefs", map[string]any{"data": sealed, "version": version, "rid": rid})
		})
		if err != nil {
			return nil, err
		}
		var ev struct {
			Type string `json:"type"`
			Data string `json:"data"`
		}
		if err := json.Unmarshal(data, &ev); err != nil {
			return nil, err
		}
		if ev.Type == "prefs" {
			return c.openPrefs(ev.Data), nil
		}
		// prefsConflict: the event handler already took its version.
	}
	return nil, ErrPrefsBusy
}

// onPrefsEvent keeps the newest sealed layout and its version, and wakes a
// save waiting for this rid.
func (c *Client) onPrefsEvent(typ string, data json.RawMessage) {
	var ev struct {
		Data    string `json:"data"`
		Version int64  `json:"version"`
		RID     string `json:"rid"`
	}
	if json.Unmarshal(data, &ev) != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.prefsKnown || ev.Version >= c.prefsVersion {
		c.prefsData, c.prefsVersion, c.prefsKnown = ev.Data, ev.Version, true
	}
	if ev.RID != "" {
		c.resolveLocked("prefsSave:"+ev.RID, data)
	}
	if typ == "prefs" {
		c.resolveLocked("prefs", data)
	}
}

func (c *Client) openPrefs(sealed string) *SidebarPrefs {
	ident := c.Identity()
	if sealed == "" || ident == nil {
		return defaultPrefs()
	}
	plain, err := e2e.OpenForSelf(ident.DH, ident.PubDH, ident.KeyID, "sidebar-prefs", sealed)
	if err != nil {
		return defaultPrefs()
	}
	var raw SidebarPrefs
	if json.Unmarshal([]byte(plain), &raw) != nil {
		return defaultPrefs()
	}
	return normalizePrefs(&raw)
}

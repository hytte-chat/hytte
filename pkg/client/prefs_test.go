package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"hyttechat.com/hytte/pkg/e2e"
)

func TestSidebarPrefs(t *testing.T) {
	id, _ := e2e.GenerateIdentity()
	id.KeyID = 7
	c, err := New(Config{Server: "http://127.0.0.1:1", Identity: id})
	if err != nil {
		t.Fatal(err)
	}
	seal := func(s string) string {
		out, err := e2e.SealForSelf(id.DH, id.PubDH, id.KeyID, "sidebar-prefs", s)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	// As the web client writes it (prefs.js), sections in any order.
	p := c.openPrefs(seal(`{"v":1,"sections":[{"id":"s1","name":"Work","ids":[3,4,3],"sort":"alpha"},{"id":"fav","name":"x","ids":[2,3]},{"id":"s2","name":"","ids":[-1]}],"c":{}}`))
	// A conversation belongs to the first section that lists it (prefs.js).
	if fav := p.Favourites(); len(fav) != 1 || fav[0] != 2 {
		t.Fatalf("favourites = %v", fav)
	}
	if len(p.Sections) != 3 || p.Sections[0].ID != "fav" || p.Sections[1].Name != "Work" || len(p.Sections[1].Channels) != 2 || p.Sections[1].Channels[1] != 4 || p.Sections[2].Name != "Section" {
		t.Fatalf("sections = %+v", p.Sections)
	}
	// Nothing saved, garbage, another identity's blob: just Favourites.
	other, _ := e2e.GenerateIdentity()
	foreign, _ := e2e.SealForSelf(other.DH, other.PubDH, 7, "sidebar-prefs", `{"sections":[{"id":"fav","ids":[9]}]}`)
	for _, sealed := range []string{"", "junk", seal("not json"), foreign} {
		if p := c.openPrefs(sealed); len(p.Sections) != 1 || len(p.Favourites()) != 0 {
			t.Fatalf("%q: %+v", sealed, p.Sections)
		}
	}
}

// The same cases run against the web client's prefs.js
// (internal/server/jstest/prefs.test.mjs), so both clients merge alike.
func TestSidebarOpsMatchWebClient(t *testing.T) {
	raw, err := os.ReadFile("testdata/sidebar_ops.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name  string          `json:"name"`
		Start *SidebarPrefs   `json:"start"`
		Ops   []SidebarOp     `json:"ops"`
		Want  json.RawMessage `json:"want"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		got, _ := json.Marshal(ApplySidebarOps(tc.Start, tc.Ops...))
		var a, b any
		_ = json.Unmarshal(got, &a)
		_ = json.Unmarshal(tc.Want, &b)
		if !reflect.DeepEqual(a, b) {
			t.Errorf("%s:\n got  %s\n want %s", tc.Name, got, tc.Want)
		}
	}
}

func TestSidebarOpsHelpers(t *testing.T) {
	id := NewSectionID()
	if !sectionIDRE.MatchString(id) || len(id) != 8 {
		t.Fatalf("section id %q", id)
	}
	p := ApplySidebarOps(nil, AddSection(id, "Work"), PlaceChannel(4, id), PlaceChannelAt(5, id, 0), PlaceChannel(6, FavouritesSection),
		SortSection(id, SortRecent), CollapseSection("channels", true), MoveSection(id, 1), RenameSection(id, "Jobs"))
	if s := p.Section(id); s == nil || s.Name != "Jobs" || s.Sort != SortRecent || len(s.Channels) != 2 || s.Channels[0] != 5 {
		t.Fatalf("section = %+v", s)
	}
	if p.SectionOf(6) != FavouritesSection || p.SectionOf(99) != "" || !p.Collapsed.Channels {
		t.Fatalf("prefs = %+v", p)
	}
	// The input is never changed.
	q := ApplySidebarOps(p, DeleteSection(id))
	if p.Section(id) == nil || q.Section(id) != nil || q.SectionOf(4) != "" {
		t.Fatal("delete changed the input or kept the section")
	}
	// Limits: 30 custom sections.
	for i := 0; i < MaxSidebarSections+3; i++ {
		q = ApplySidebarOps(q, AddSection(NewSectionID(), "S"))
	}
	if len(q.Sections) != MaxSidebarSections+1 {
		t.Fatalf("%d sections", len(q.Sections))
	}
}

// A save that loses the race against another device (prefsConflict) is
// replayed on that device's version, keeping both changes.
func TestUpdateSidebarReplaysOnConflict(t *testing.T) {
	id, _ := e2e.GenerateIdentity()
	id.KeyID = 3
	c, err := New(Config{Server: "http://127.0.0.1:1", Identity: id})
	if err != nil {
		t.Fatal(err)
	}
	other, _ := json.Marshal(ApplySidebarOps(nil, PlaceChannel(9, FavouritesSection)))
	otherSealed, _ := e2e.SealForSelf(id.DH, id.PubDH, id.KeyID, "sidebar-prefs", string(other))

	type setPrefs struct {
		Data    string `json:"data"`
		Version int64  `json:"version"`
		RID     string `json:"rid"`
	}
	var saves []setPrefs
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		for {
			var in struct {
				Type    string   `json:"type"`
				Content setPrefs `json:"content"`
			}
			if err := wsjson.Read(r.Context(), ws, &in); err != nil {
				return
			}
			switch in.Type {
			case "getPrefs":
				_ = wsjson.Write(r.Context(), ws, map[string]any{"type": "prefs", "data": "", "version": 0})
			case "setPrefs":
				saves = append(saves, in.Content)
				if len(saves) == 1 { // another device saved version 1 first
					_ = wsjson.Write(r.Context(), ws, map[string]any{"type": "prefsConflict", "data": otherSealed, "version": 1, "rid": in.Content.RID})
					continue
				}
				_ = wsjson.Write(r.Context(), ws, map[string]any{"type": "prefs", "data": in.Content.Data, "version": in.Content.Version + 1, "rid": in.Content.RID})
			}
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	c.conn = &wsConn{ws: ws}
	go func() {
		for {
			var ev struct {
				Type string `json:"type"`
			}
			_, data, err := ws.Read(ctx)
			if err != nil {
				return
			}
			_ = json.Unmarshal(data, &ev)
			c.dispatch(ev.Type, data)
		}
	}()

	p, err := c.UpdateSidebar(ctx, PlaceChannel(4, FavouritesSection))
	if err != nil {
		t.Fatal(err)
	}
	if len(saves) != 2 || saves[0].Version != 0 || saves[1].Version != 1 {
		t.Fatalf("saves = %+v", saves)
	}
	if fav := p.Favourites(); len(fav) != 2 || fav[0] != 9 || fav[1] != 4 {
		t.Fatalf("favourites = %v, want the other device's 9 and our 4", fav)
	}
	if got := c.openPrefs(saves[1].Data).Favourites(); len(got) != 2 {
		t.Fatalf("replayed save = %v", got)
	}
}

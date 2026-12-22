package client

import (
	"testing"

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

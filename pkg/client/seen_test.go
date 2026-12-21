package client

import (
	"path/filepath"
	"strconv"
	"testing"
)

// The replay guard catches a replayed / rolled-back envelope after a restart.
func TestSeenPersistsAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seen.json")
	c1, err := New(Config{Server: "https://chat.example.com", SeenPath: path})
	if err != nil {
		t.Fatal(err)
	}
	c1.mu.Lock()
	if !c1.checkSeenLocked("u1", 10, 0) || !c1.checkSeenLocked("u1", 10, 2) {
		t.Fatal("first sighting / edit refused")
	}
	c1.mu.Unlock()
	c1.FlushSeen()

	c2, err := New(Config{Server: "https://chat.example.com", SeenPath: path})
	if err != nil {
		t.Fatal(err)
	}
	c2.mu.Lock()
	defer c2.mu.Unlock()
	if c2.checkSeenLocked("u1", 11, 2) {
		t.Error("replay as another message accepted after restart")
	}
	if c2.checkSeenLocked("u1", 10, 1) {
		t.Error("rolled-back edit accepted after restart")
	}
	if !c2.checkSeenLocked("u1", 10, 3) {
		t.Error("newer edit refused")
	}
}

func TestSeenBounded(t *testing.T) {
	c, _ := New(Config{Server: "https://chat.example.com"})
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := 0; i < seenMax+5; i++ {
		c.checkSeenLocked(string(rune('a'+i%26))+strconv.Itoa(i), i, 0)
	}
	if len(c.st.seen) != seenMax {
		t.Fatalf("size = %d", len(c.st.seen))
	}
	if _, ok := c.st.seen["a0"]; ok {
		t.Error("oldest entry kept")
	}
}

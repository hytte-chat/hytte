package client

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// seenMax bounds the replay guard: oldest entries go first.
const seenMax = 5000

type seenFileEntry struct {
	ID  int   `json:"id"`
	Seq int   `json:"seq"`
	At  int64 `json:"at"`
}

// checkSeen applies the replay guard for envelope uuid seen as message id
// with seq: false if the UUID was first seen as another message, or with a
// higher seq (a rolled-back edit). Caller holds c.mu.
func (c *Client) checkSeenLocked(uuid string, id, seq int) bool {
	st := c.st
	prev, ok := st.seen[uuid]
	if ok && (prev.id != id || seq < prev.seq) {
		return false
	}
	if !ok || seq >= prev.seq {
		st.seenClock++
		st.seen[uuid] = seenUUID{id: id, seq: seq, at: st.seenClock}
		if len(st.seen) > seenMax {
			var oldest string
			var at int64 = -1
			for k, v := range st.seen {
				if at < 0 || v.at < at {
					oldest, at = k, v.at
				}
			}
			delete(st.seen, oldest)
		}
		c.saveSeenSoonLocked()
	}
	return true
}

// loadSeen reads Config.SeenPath (missing file: empty).
func (c *Client) loadSeen() error {
	if c.cfg.SeenPath == "" {
		return nil
	}
	data, err := os.ReadFile(c.cfg.SeenPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var m map[string]seenFileEntry
	if err := json.Unmarshal(data, &m); err != nil {
		c.logf("hytte: ignoring unreadable %s: %v", c.cfg.SeenPath, err)
		return nil
	}
	for k, v := range m {
		c.st.seen[k] = seenUUID{id: v.ID, seq: v.Seq, at: v.At}
		if v.At > c.st.seenClock {
			c.st.seenClock = v.At
		}
	}
	return nil
}

// saveSeenSoonLocked writes the replay guard a moment later, batching
// bursts (history pages). Caller holds c.mu.
func (c *Client) saveSeenSoonLocked() {
	if c.cfg.SeenPath == "" || c.seenTimer != nil {
		return
	}
	c.seenTimer = time.AfterFunc(2*time.Second, func() { c.FlushSeen() })
}

// FlushSeen writes the replay guard now (call before exiting).
func (c *Client) FlushSeen() {
	if c.cfg.SeenPath == "" {
		return
	}
	c.mu.Lock()
	if c.seenTimer != nil {
		c.seenTimer.Stop()
		c.seenTimer = nil
	}
	m := make(map[string]seenFileEntry, len(c.st.seen))
	for k, v := range c.st.seen {
		m[k] = seenFileEntry{ID: v.id, Seq: v.seq, At: v.at}
	}
	c.mu.Unlock()
	c.seenWrite.Lock()
	defer c.seenWrite.Unlock()
	if err := writeSeen(c.cfg.SeenPath, m); err != nil {
		c.logf("hytte: saving %s: %v", c.cfg.SeenPath, err)
	}
}

func writeSeen(path string, m map[string]seenFileEntry) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

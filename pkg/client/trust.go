package client

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// TrustStore pins users' identity keys on first sight (TOFU), like the
// browser's key pins. A user whose key later changes is "changed" until
// approved: the client then neither shares channel keys with them nor wraps
// new channel keys for them (HYT-01b).
type TrustStore interface {
	// Observe records name's current identity key and reports whether it
	// differs from a pinned key that hasn't been approved.
	Observe(name, dh, sign string) (changed bool)
	// Approve pins name's key (dh, sign), clearing a change warning.
	Approve(name, dh, sign string) error
}

// KeyHistoryTrust is implemented by TrustStores that pin a user's whole key
// history by key bytes (H-3). The client only trusts keys returned as
// trusted for signatures and channel-key unwrapping. Stores that don't
// implement it get the strict fallback: only the pinned current key counts.
type KeyHistoryTrust interface {
	// ObserveKeys records every key the server reports for name (oldest
	// first; the last is current). It returns the IDs of keys whose bytes
	// are pinned and approved, and whether name has an unapproved change:
	// a new or byte-swapped key at any position.
	ObserveKeys(name string, keys []IdentityKey) (trusted map[int64]bool, changed bool)
	// ApproveKeys pins all of name's keys as currently reported.
	ApproveKeys(name string, keys []IdentityKey) error
}

type pinnedKey struct {
	DH   string `json:"dh"`
	Sign string `json:"sign"`
	// Untrusted marks a key seen while migrating a legacy (current-key-only)
	// pin: remembered so it doesn't warn on every load, but never trusted.
	Untrusted bool `json:"untrusted,omitempty"`
}

type pin struct {
	DH      string `json:"dh"`
	Sign    string `json:"sign"`
	Changed bool   `json:"changed,omitempty"`
	// Keys pins every key ID to its bytes. Empty in pin files written
	// before H-3: such pins trust only {DH, Sign}.
	Keys map[int64]pinnedKey `json:"keys,omitempty"`
}

func (p pin) equal(o pin) bool {
	if p.DH != o.DH || p.Sign != o.Sign || p.Changed != o.Changed || len(p.Keys) != len(o.Keys) {
		return false
	}
	for id, k := range p.Keys {
		if o.Keys[id] != k {
			return false
		}
	}
	return true
}

// MemoryTrust is a TrustStore that forgets its pins when the process ends.
type MemoryTrust struct {
	mu   sync.Mutex
	pins map[string]pin
}

// NewMemoryTrust returns an empty in-memory TrustStore.
func NewMemoryTrust() *MemoryTrust { return &MemoryTrust{pins: map[string]pin{}} }

// NewMemoryTrustFrom returns an in-memory TrustStore preloaded from pin JSON
// in the format FileTrust writes (and ExportPins returns), so ephemeral
// clients such as CI bots can start from known pins instead of TOFU (L-8).
func NewMemoryTrustFrom(data []byte) (*MemoryTrust, error) {
	t := NewMemoryTrust()
	if len(data) > 0 {
		if err := json.Unmarshal(data, &t.pins); err != nil {
			return nil, err
		}
	}
	return t, nil
}

// ExportPins returns the store's pins as JSON for NewMemoryTrustFrom.
func (t *MemoryTrust) ExportPins() ([]byte, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return json.Marshal(t.pins)
}

func (t *MemoryTrust) Observe(name, dh, sign string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return observe(t.pins, name, dh, sign)
}

func (t *MemoryTrust) Approve(name, dh, sign string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	approve(t.pins, name, []IdentityKey{{DH: dh, Sign: sign}})
	return nil
}

func (t *MemoryTrust) ObserveKeys(name string, keys []IdentityKey) (map[int64]bool, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return observeKeys(t.pins, name, keys)
}

func (t *MemoryTrust) ApproveKeys(name string, keys []IdentityKey) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	approve(t.pins, name, keys)
	return nil
}

func observe(pins map[string]pin, name, dh, sign string) bool {
	p, ok := pins[name]
	if !ok {
		pins[name] = pin{DH: dh, Sign: sign}
		return false
	}
	if p.DH == dh && p.Sign == sign {
		return p.Changed
	}
	p.Changed = true
	pins[name] = p
	return true
}

// observeKeys implements KeyHistoryTrust over a pin map.
func observeKeys(pins map[string]pin, name string, keys []IdentityKey) (map[int64]bool, bool) {
	trusted := map[int64]bool{}
	if len(keys) == 0 {
		return trusted, pins[name].Changed
	}
	cur := keys[len(keys)-1]
	p, ok := pins[name]
	if !ok {
		// First sight: pin the whole history.
		p = pin{DH: cur.DH, Sign: cur.Sign, Keys: map[int64]pinnedKey{}}
		for _, k := range keys {
			p.Keys[k.ID] = pinnedKey{DH: k.DH, Sign: k.Sign}
			trusted[k.ID] = true
		}
		pins[name] = p
		return trusted, false
	}
	if len(p.Keys) == 0 {
		// Legacy pin (current key only): trust only keys with those
		// exact bytes; remember the others as untrusted without warning,
		// so a server can't retroactively inject "historic" keys.
		p.Keys = map[int64]pinnedKey{}
		for _, k := range keys {
			if k.DH == p.DH && k.Sign == p.Sign {
				p.Keys[k.ID] = pinnedKey{DH: k.DH, Sign: k.Sign}
			} else if k.ID != cur.ID {
				p.Keys[k.ID] = pinnedKey{DH: k.DH, Sign: k.Sign, Untrusted: true}
			}
		}
	}
	for _, k := range keys {
		pk, seen := p.Keys[k.ID]
		switch {
		case !seen || pk.DH != k.DH || pk.Sign != k.Sign:
			// A new key at any position, or swapped bytes: warn.
			p.Changed = true
		case !pk.Untrusted:
			trusted[k.ID] = true
		}
	}
	if cur.DH != p.DH || cur.Sign != p.Sign {
		p.Changed = true
	}
	pins[name] = p
	return trusted, p.Changed
}

// approve accepts name's current key, keeping earlier pins. Other keys not
// already pinned with the same bytes are remembered as untrusted, so
// approving a changed current key never also trusts an injected historic key.
func approve(pins map[string]pin, name string, keys []IdentityKey) {
	if len(keys) == 0 {
		return
	}
	cur := keys[len(keys)-1]
	p := pin{DH: cur.DH, Sign: cur.Sign, Keys: map[int64]pinnedKey{}}
	if old, ok := pins[name]; ok {
		for id, k := range old.Keys {
			p.Keys[id] = k
		}
	}
	for _, k := range keys {
		if k.ID == 0 {
			// Approve(name, dh, sign) via the plain TrustStore interface:
			// re-trust any entry with those bytes.
			for id, pk := range p.Keys {
				if pk.DH == k.DH && pk.Sign == k.Sign {
					pk.Untrusted = false
					p.Keys[id] = pk
				}
			}
			continue
		}
		pk, seen := p.Keys[k.ID]
		switch {
		case k.ID == cur.ID:
			p.Keys[k.ID] = pinnedKey{DH: k.DH, Sign: k.Sign}
		case !seen || pk.DH != k.DH || pk.Sign != k.Sign:
			p.Keys[k.ID] = pinnedKey{DH: k.DH, Sign: k.Sign, Untrusted: true}
		}
	}
	pins[name] = p
}

// FileTrust is a TrustStore persisted as JSON (mode 0600).
type FileTrust struct {
	mu   sync.Mutex
	path string
	pins map[string]pin
}

// OpenFileTrust loads (or starts) the pin file at path.
func OpenFileTrust(path string) (*FileTrust, error) {
	t := &FileTrust{path: path, pins: map[string]pin{}}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &t.pins); err != nil {
			return nil, err
		}
	}
	return t, nil
}

func (t *FileTrust) Observe(name, dh, sign string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	before, had := t.pins[name]
	changed := observe(t.pins, name, dh, sign)
	if !had || !before.equal(t.pins[name]) {
		_ = t.save()
	}
	return changed
}

func (t *FileTrust) Approve(name, dh, sign string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	approve(t.pins, name, []IdentityKey{{DH: dh, Sign: sign}})
	return t.save()
}

func (t *FileTrust) ObserveKeys(name string, keys []IdentityKey) (map[int64]bool, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	before, had := t.pins[name]
	trusted, changed := observeKeys(t.pins, name, keys)
	if !had || !before.equal(t.pins[name]) {
		_ = t.save()
	}
	return trusted, changed
}

func (t *FileTrust) ApproveKeys(name string, keys []IdentityKey) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	approve(t.pins, name, keys)
	return t.save()
}

func (t *FileTrust) save() error {
	data, err := json.MarshalIndent(t.pins, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(t.path), 0o700); err != nil {
		return err
	}
	tmp := t.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, t.path)
}

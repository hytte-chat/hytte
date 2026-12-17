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

type pin struct {
	DH      string `json:"dh"`
	Sign    string `json:"sign"`
	Changed bool   `json:"changed,omitempty"`
}

// MemoryTrust is a TrustStore that forgets its pins when the process ends.
type MemoryTrust struct {
	mu   sync.Mutex
	pins map[string]pin
}

// NewMemoryTrust returns an empty in-memory TrustStore.
func NewMemoryTrust() *MemoryTrust { return &MemoryTrust{pins: map[string]pin{}} }

func (t *MemoryTrust) Observe(name, dh, sign string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return observe(t.pins, name, dh, sign)
}

func (t *MemoryTrust) Approve(name, dh, sign string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pins[name] = pin{DH: dh, Sign: sign}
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
	if !had || before != t.pins[name] {
		_ = t.save()
	}
	return changed
}

func (t *FileTrust) Approve(name, dh, sign string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pins[name] = pin{DH: dh, Sign: sign}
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

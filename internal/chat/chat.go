// Package chat provides the shared team chat: an append-only, newest-at-the-
// bottom message log that the web UI reads from and mutates through the
// websocket hub. Storage is delegated to the SQLite layer in package db.
package chat

import (
	"github.com/patrickhener/hytte/internal/db"
)

// Message is a single chat message in its wire format.
type Message = db.Message

// Chat is the message log backed by the database.
type Chat struct {
	db *db.DB
}

// New returns a Chat backed by database.
func New(database *db.DB) *Chat {
	return &Chat{db: database}
}

// AddEntry stores a message authored by userID and returns it for broadcast.
func (c *Chat) AddEntry(userID int64, content string) (Message, error) {
	return c.db.AddMessage(userID, content)
}

// DeleteEntry removes message id if it belongs to userID.
func (c *Chat) DeleteEntry(id int, userID int64) error {
	return c.db.DeleteMessage(id, userID)
}

// EditEntry replaces the content of message id if it belongs to userID.
func (c *Chat) EditEntry(id int, userID int64, content string) (Message, error) {
	return c.db.EditMessage(id, userID, content)
}

// React toggles userID's emoji reaction on message id.
func (c *Chat) React(id int, emoji string, userID int64) (Message, error) {
	return c.db.ToggleReaction(id, emoji, userID)
}

// Clear empties the chat log.
func (c *Chat) Clear() error {
	return c.db.ClearMessages()
}

// GetEntries returns all messages, oldest first.
func (c *Chat) GetEntries() ([]Message, error) {
	return c.db.GetMessages()
}

// Download returns the chat log as JSON for export.
func (c *Chat) Download() ([]byte, error) {
	return c.db.DownloadMessages()
}

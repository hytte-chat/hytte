package db

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Bot slash commands (1.3). A bot publishes the commands it understands;
// clients offer them in the composer of conversations the bot is in. The
// list is public metadata. Invocations are sealed to the bot (pkg/e2e
// SealTo), relayed by the hub and never stored.

const (
	MaxBotCommands       = 50
	MaxBotCommandDesc    = 100
	MaxBotCommandUsage   = 100
	MaxBotCommandNameLen = 32
)

var (
	ErrBadBotCommand      = errors.New("a command name is 1–32 of a–z, 0–9, - and _; descriptions and usage are at most 100 characters")
	ErrTooManyBotCommands = errors.New("a bot can register at most 50 commands")

	botCommandName = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
)

// BotCommand is one slash command of a bot.
type BotCommand struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Usage       string `json:"usage,omitempty"`
}

func cleanCommandText(s string, max int) (string, bool) {
	s = strings.Join(strings.Fields(s), " ")
	return s, utf8.ValidString(s) && utf8.RuneCountInString(s) <= max
}

// SetBotCommands replaces botID's command list (empty clears it) and
// returns the stored list.
func (d *DB) SetBotCommands(botID int64, cmds []BotCommand) ([]BotCommand, error) {
	if isBot, err := d.IsBot(botID); err != nil {
		return nil, err
	} else if !isBot {
		return nil, ErrNotBot
	}
	if len(cmds) > MaxBotCommands {
		return nil, ErrTooManyBotCommands
	}
	seen := map[string]bool{}
	out := make([]BotCommand, 0, len(cmds))
	for _, c := range cmds {
		c.Name = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(c.Name), "/"))
		var ok1, ok2 bool
		c.Description, ok1 = cleanCommandText(c.Description, MaxBotCommandDesc)
		c.Usage, ok2 = cleanCommandText(c.Usage, MaxBotCommandUsage)
		if !botCommandName.MatchString(c.Name) || !ok1 || !ok2 || seen[c.Name] {
			return nil, ErrBadBotCommand
		}
		seen[c.Name] = true
		out = append(out, c)
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM bot_commands WHERE bot_id = ?`, botID); err != nil {
		return nil, err
	}
	for i, c := range out {
		if _, err := tx.Exec(`INSERT INTO bot_commands (bot_id, name, description, usage, position) VALUES (?, ?, ?, ?, ?)`,
			botID, c.Name, c.Description, c.Usage, i); err != nil {
			return nil, err
		}
	}
	return out, tx.Commit()
}

// BotCommands maps each active bot's username to its commands.
func (d *DB) BotCommands() (map[string][]BotCommand, error) {
	rows, err := d.sql.Query(`
		SELECT u.username, c.name, c.description, c.usage
		FROM bot_commands c JOIN users u ON u.id = c.bot_id
		WHERE u.is_bot = 1 AND u.disabled = 0 AND u.deleted = 0
		ORDER BY u.username, c.position`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]BotCommand{}
	for rows.Next() {
		var bot string
		var c BotCommand
		if err := rows.Scan(&bot, &c.Name, &c.Description, &c.Usage); err != nil {
			return nil, err
		}
		out[bot] = append(out[bot], c)
	}
	return out, rows.Err()
}

// BotCommandsOf lists botID's commands in their order.
func (d *DB) BotCommandsOf(botID int64) ([]BotCommand, error) {
	rows, err := d.sql.Query(`SELECT name, description, usage FROM bot_commands WHERE bot_id = ? ORDER BY position`, botID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BotCommand{}
	for rows.Next() {
		var c BotCommand
		if err := rows.Scan(&c.Name, &c.Description, &c.Usage); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// HasEpochKey reports whether userID's current identity holds the key of
// channelID's current epoch: an active member who can read new messages.
// A bot waiting for a member's approval in a private conversation (H-1)
// has none.
func (d *DB) HasEpochKey(userID, channelID int64) (bool, error) {
	var n int
	err := d.sql.QueryRow(`
		SELECT COUNT(*) FROM channel_keys k
		JOIN channels c ON c.id = k.channel_id AND c.key_epoch = k.epoch
		JOIN users u ON u.identity_key_id = k.recipient_key_id
		WHERE u.id = ? AND k.channel_id = ?`, userID, channelID).Scan(&n)
	return n > 0, err
}

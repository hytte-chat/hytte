package chat

import (
	"errors"
	"strconv"
	"strings"

	"hyttechat.com/hytte/internal/db"
	"hyttechat.com/hytte/pkg/e2e"
)

// Bot slash commands and interactive messages (1.3, D3). Commands, button
// clicks and ephemeral replies are sealed notes (pkg/e2e SealTo): signed by
// the sender, encrypted to one identity key, relayed by the hub and never
// stored. The server checks who may reach whom; the recipient checks the
// signature against its pinned key for the sender.

// BotError is a refusal that names the bot or person ("deploybot is
// offline"); its text is shown to the user as is.
type BotError struct{ msg string }

func (e *BotError) Error() string { return e.msg }

func botErr(name, why string) error { return &BotError{msg: name + " " + why} }

var (
	ErrBotsCantInvoke = errors.New("bots can't run slash commands or click bot buttons")
	ErrNotBotMessage  = errors.New("only messages from bots have buttons")
	ErrBadSealedNote  = errors.New("invalid sealed note: reload and try again")
)

// sealedFor checks a note's size and that it is sealed to keyID. Its
// contents can't be checked here.
func sealedFor(sealed string, keyID int64) error {
	if keyID <= 0 || len(sealed) > e2e.MaxSealedNote || !strings.HasPrefix(sealed, "T1:") {
		return ErrBadSealedNote
	}
	id, rest, ok := strings.Cut(sealed[3:], ":")
	if n, err := strconv.ParseInt(id, 10, 64); !ok || err != nil || n != keyID || rest == "" {
		return ErrBadSealedNote
	}
	return nil
}

// botHere checks that bot may be reached in ch: a member that holds the
// current epoch key. A bot waiting for a member's approval in a private
// conversation (H-1) has no key yet, so it can't be.
func (c *Chat) botHere(bot db.UserInfo, ch Channel) error {
	if !ch.HasMember(bot.ID) {
		return botErr(bot.Name, "isn't in this conversation")
	}
	ok, err := c.db.HasEpochKey(bot.ID, ch.ID)
	if err != nil {
		return err
	}
	if !ok {
		return botErr(bot.Name, "is waiting for a member to approve it in this conversation")
	}
	return nil
}

func (c *Chat) human(userID int64) error {
	if isBot, err := c.db.IsBot(userID); err != nil {
		return err
	} else if isBot {
		return ErrBotsCantInvoke
	}
	return nil
}

func (c *Chat) botByName(name string) (db.UserInfo, error) {
	ids, err := c.db.UserIDs([]string{strings.TrimPrefix(strings.TrimSpace(name), "@")})
	if errors.Is(err, db.ErrNotFound) {
		return db.UserInfo{}, botErr(name, "isn't a bot on this server")
	}
	if err != nil {
		return db.UserInfo{}, err
	}
	u, err := c.db.User(ids[0])
	if err != nil {
		return db.UserInfo{}, err
	}
	if !u.Bot {
		return db.UserInfo{}, botErr(u.Name, "isn't a bot")
	}
	return u, nil
}

// threadIn checks that parent is 0 or a thread root in ch.
func (c *Chat) threadIn(ch Channel, parent int) error {
	if parent == 0 {
		return nil
	}
	root, err := c.db.GetMessage(parent)
	if err != nil || root.Channel != ch.ID || root.Parent != 0 {
		return ErrForbidden
	}
	return nil
}

// BotCommand checks that userID may send a command sealed to botName in
// channelID (thread parent, or 0). It returns the bot to relay it to.
func (c *Chat) BotCommand(userID int64, botName string, channelID int64, parent int, sealed string) (db.UserInfo, Channel, error) {
	if err := c.human(userID); err != nil {
		return db.UserInfo{}, Channel{}, err
	}
	ch, err := c.Channel(channelID, userID)
	if err != nil {
		return db.UserInfo{}, Channel{}, err
	}
	bot, err := c.botByName(botName)
	if err != nil {
		return db.UserInfo{}, Channel{}, err
	}
	if err := c.botHere(bot, ch); err != nil {
		return db.UserInfo{}, Channel{}, err
	}
	if err := c.threadIn(ch, parent); err != nil {
		return db.UserInfo{}, Channel{}, err
	}
	key, err := c.db.CurrentKeyID(bot.ID)
	if err != nil {
		return db.UserInfo{}, Channel{}, err
	}
	return bot, ch, sealedFor(sealed, key)
}

// BotInteraction checks that userID may send a button click or selection,
// sealed to the author of message msgID, which must be a bot that is still
// in the conversation.
func (c *Chat) BotInteraction(userID int64, msgID int, sealed string) (db.UserInfo, Message, Channel, error) {
	if err := c.human(userID); err != nil {
		return db.UserInfo{}, Message{}, Channel{}, err
	}
	m, ch, err := c.message(msgID, userID)
	if err != nil {
		return db.UserInfo{}, Message{}, Channel{}, err
	}
	bot, err := c.db.User(m.AuthorID())
	if err != nil || !bot.Bot {
		return db.UserInfo{}, Message{}, Channel{}, ErrNotBotMessage
	}
	if err := c.botHere(bot, ch); err != nil {
		return db.UserInfo{}, Message{}, Channel{}, err
	}
	key, err := c.db.CurrentKeyID(bot.ID)
	if err != nil {
		return db.UserInfo{}, Message{}, Channel{}, err
	}
	return bot, m, ch, sealedFor(sealed, key)
}

// BotEphemeral checks that bot botID may send toName a reply only they see
// in channelID: both must be in it. It returns the recipient.
func (c *Chat) BotEphemeral(botID int64, toName string, channelID int64, parent int, sealed string) (db.UserInfo, Channel, error) {
	bot, err := c.db.User(botID)
	if err != nil {
		return db.UserInfo{}, Channel{}, err
	}
	if !bot.Bot {
		return db.UserInfo{}, Channel{}, db.ErrNotBot
	}
	ch, err := c.Channel(channelID, botID)
	if err != nil {
		return db.UserInfo{}, Channel{}, err
	}
	if err := c.botHere(bot, ch); err != nil {
		return db.UserInfo{}, Channel{}, err
	}
	if err := c.threadIn(ch, parent); err != nil {
		return db.UserInfo{}, Channel{}, err
	}
	ids, err := c.db.UserIDs([]string{toName})
	if err != nil || !ch.HasMember(ids[0]) {
		return db.UserInfo{}, Channel{}, ErrForbidden
	}
	to, err := c.db.User(ids[0])
	if err != nil {
		return db.UserInfo{}, Channel{}, err
	}
	key, err := c.db.CurrentKeyID(to.ID)
	if err != nil {
		return db.UserInfo{}, Channel{}, err
	}
	return to, ch, sealedFor(sealed, key)
}

// BotCommands maps each active bot to its slash commands.
func (c *Chat) BotCommands() (map[string][]db.BotCommand, error) { return c.db.BotCommands() }

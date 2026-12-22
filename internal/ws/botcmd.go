package ws

import (
	"errors"

	"hyttechat.com/hytte/internal/chat"
	"hyttechat.com/hytte/internal/db"
)

// Bot slash commands and interactive messages (1.3, D3). The hub relays
// sealed notes between a person and a bot; it never stores or reads them.
// chat.Bot* decides who may reach whom.

type botCommandsEvent struct {
	Type     string          `json:"type"` // "botCommands"
	Bot      string          `json:"bot"`
	Commands []db.BotCommand `json:"commands"`
}

// botRelayEvent is a sealed note on its way: botCommand and botInteraction
// go to a bot, botEphemeral to a person.
type botRelayEvent struct {
	Type    string `json:"type"`
	From    string `json:"from"`
	Channel int64  `json:"channel"`
	Parent  int    `json:"parent,omitempty"`
	Message int    `json:"message,omitempty"` // botInteraction: the bot's message
	Sealed  string `json:"sealed"`
}

// BotCommandsChanged announces a bot's new command list to everyone.
func (h *Hub) BotCommandsChanged(bot string, cmds []db.BotCommand) {
	if cmds == nil {
		cmds = []db.BotCommand{}
	}
	h.Broadcast(botCommandsEvent{Type: "botCommands", Bot: bot, Commands: cmds})
}

// connected reports whether userID has an open socket.
func (h *Hub) connected(userID int64) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	_, ok := h.presence[userID]
	return ok
}

func (c *Client) handleBotPacket(typ string, decode func(any) bool) bool {
	switch typ {
	case "botCommand", "botInteraction", "botEphemeral":
	default:
		return false
	}
	var in struct {
		Bot     string `json:"bot"`
		To      string `json:"to"`
		Channel int64  `json:"channel"`
		Parent  int    `json:"parent"`
		Message int    `json:"message"`
		Sealed  string `json:"sealed"`
	}
	if !decode(&in) {
		return true
	}
	ch := c.hub.chat
	switch typ {
	case "botCommand":
		if !c.hub.limiter.allow(c.UserID, "botcmd", 20, 5) {
			c.sendError("running bot commands too quickly — slow down")
			return true
		}
		bot, channel, err := ch.BotCommand(c.UserID, in.Bot, in.Channel, in.Parent, in.Sealed)
		if err != nil {
			c.failBot("Bot command", err)
			return true
		}
		if !c.hub.connected(bot.ID) {
			c.sendError(bot.Name + " is offline")
			return true
		}
		c.hub.SendUser(bot.ID, botRelayEvent{Type: "botCommand", From: c.Username, Channel: channel.ID, Parent: in.Parent, Sealed: in.Sealed})

	case "botInteraction":
		if !c.hub.limiter.allow(c.UserID, "botui", 30, 10) {
			c.sendError("clicking bot buttons too quickly — slow down")
			return true
		}
		bot, m, channel, err := ch.BotInteraction(c.UserID, in.Message, in.Sealed)
		if err != nil {
			c.failBot("Bot button", err)
			return true
		}
		if !c.hub.connected(bot.ID) {
			c.sendError(bot.Name + " is offline")
			return true
		}
		c.hub.SendUser(bot.ID, botRelayEvent{Type: "botInteraction", From: c.Username, Channel: channel.ID, Parent: m.Parent, Message: m.ID, Sealed: in.Sealed})

	case "botEphemeral":
		if !c.hub.limiter.allow(c.UserID, "botreply", 120, 30) {
			c.sendError("sending ephemeral replies too quickly — slow down")
			return true
		}
		to, channel, err := ch.BotEphemeral(c.UserID, in.To, in.Channel, in.Parent, in.Sealed)
		if err != nil {
			c.failBot("Ephemeral reply", err)
			return true
		}
		// Not stored: someone offline never sees it.
		c.hub.SendUser(to.ID, botRelayEvent{Type: "botEphemeral", From: c.Username, Channel: channel.ID, Parent: in.Parent, Sealed: in.Sealed})
	}
	return true
}

func (c *Client) failBot(what string, err error) {
	var be *chat.BotError
	switch {
	case errors.As(err, &be), errors.Is(err, chat.ErrBotsCantInvoke), errors.Is(err, chat.ErrNotBotMessage),
		errors.Is(err, chat.ErrBadSealedNote), errors.Is(err, db.ErrNotBot):
		c.sendError(err.Error())
	default:
		c.fail(what, err)
	}
}

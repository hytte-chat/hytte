package server

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"hyttechat.com/hytte/internal/db"
)

// CreateBot creates a bot account from the command line (`hytte --create-bot NAME`)
// with an initial scoped bearer token and optional initial channel memberships.
func CreateBot(cfg Config, username string, channelNames []string) error {
	database, err := openDB(cfg)
	if err != nil {
		return err
	}
	defer database.Close()

	var chanIDs []int64
	if len(channelNames) > 0 {
		chanIDs, err = database.ResolveChannelNames(channelNames)
		if err != nil {
			return err
		}
	}
	u, rawToken, _, err := database.CreateBot(username, "", "cli", 0, chanIDs)
	if err != nil {
		return err
	}
	detail := ""
	if len(channelNames) > 0 {
		detail = "channels=" + strings.Join(channelNames, ",")
	}
	if err := database.Audit("(command line)", "create-bot", u.Username, detail); err != nil {
		return err
	}

	scheme := "http"
	if cfg.TLS {
		scheme = "https"
	}
	serverURL := fmt.Sprintf("%s://%s", scheme, displayAddr(cfg.Bind, cfg.Port))
	if cfg.Domain != "" {
		serverURL = "https://" + cfg.Domain
	}
	fmt.Printf("Created bot %q. Save this bearer token now (shown once):\n\n  %s\n\n"+
		"Initialize the bot's local E2E identity keys with:\n\n"+
		"  hytte-bot init --server %s --token %s\n\n",
		u.Username, rawToken, serverURL, rawToken)
	if len(chanIDs) == 0 {
		fmt.Println("Note: this bot has no channel memberships yet. Add it to channels in Admin -> Bots (or pass --bot-channels).")
	}
	return nil
}

func bearerBotToken(r *http.Request) (string, bool) {
	hdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(hdr) <= 7 || !strings.EqualFold(hdr[:7], "Bearer ") {
		return "", false
	}
	tok := strings.TrimSpace(hdr[7:])
	if !strings.HasPrefix(tok, db.BotTokenPrefix) {
		return "", false
	}
	return tok, true
}

// botRoutes registers the bot self-service identity endpoints (/bot/me, /bot/keys).
// onCommandsChanged (may be nil) announces a bot's new command list.
func botRoutes(mux *http.ServeMux, auth *authHandlers, database *db.DB, onKeysChanged func(userID int64), onCommandsChanged func(bot string, cmds []db.BotCommand)) {
	requireBot := func(next func(w http.ResponseWriter, r *http.Request, s db.Session)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			s, _, ok := auth.currentSession(r)
			if !ok {
				jsonError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			if !s.IsBot {
				jsonError(w, http.StatusForbidden, "bot bearer token required")
				return
			}
			next(w, r, s)
		}
	}

	mux.HandleFunc("GET /bot/me", requireBot(func(w http.ResponseWriter, r *http.Request, s db.Session) {
		info, err := database.BotDetails(s.ID)
		if err != nil {
			jsonError(w, http.StatusNotFound, "bot not found")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":       info.ID,
			"username": info.Username,
			"fullName": info.FullName,
			"keyId":    info.KeyID,
			"pubDH":    info.PubDH,
			"pubSign":  info.PubSign,
		})
	}))

	mux.HandleFunc("POST /bot/keys", requireBot(func(w http.ResponseWriter, r *http.Request, s db.Session) {
		if !auth.rateLimitIP(w, r, "bot-keys", 20, 10) {
			return
		}
		var in struct {
			PubDH   string `json:"pubDH"`
			PubSign string `json:"pubSign"`
			Replace bool   `json:"replace"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		keyID, changed, err := database.RegisterBotKeys(s.ID, strings.TrimSpace(in.PubDH), strings.TrimSpace(in.PubSign), in.Replace)
		if err != nil {
			switch {
			case errors.Is(err, db.ErrBotKeysExist):
				jsonError(w, http.StatusConflict, err.Error()+" (pass replace=true / --force to rotate)")
			case errors.Is(err, db.ErrBadAccount):
				jsonError(w, http.StatusBadRequest, "invalid 32-byte X25519/Ed25519 public keys")
			case errors.Is(err, db.ErrDisabled):
				jsonError(w, http.StatusForbidden, err.Error())
			default:
				jsonError(w, http.StatusInternalServerError, "failed to register bot keys")
			}
			return
		}
		if changed {
			_ = database.Audit(s.Username, "bot-keys", s.Username, fmt.Sprintf("keyId=%d", keyID))
			if onKeysChanged != nil {
				onKeysChanged(s.ID)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":       s.ID,
			"username": s.Username,
			"keyId":    keyID,
			"changed":  changed,
		})
	}))

	// Slash commands (1.3): the bot's full list, replaced on every PUT.
	mux.HandleFunc("GET /bot/commands", requireBot(func(w http.ResponseWriter, r *http.Request, s db.Session) {
		cmds, err := database.BotCommandsOf(s.ID)
		if err != nil {
			jsonError(w, http.StatusInternalServerError, "failed to read commands")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"commands": cmds})
	}))
	mux.HandleFunc("PUT /bot/commands", requireBot(func(w http.ResponseWriter, r *http.Request, s db.Session) {
		if !auth.rateLimitIP(w, r, "bot-commands", 20, 10) {
			return
		}
		var in struct {
			Commands []db.BotCommand `json:"commands"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		cmds, err := database.SetBotCommands(s.ID, in.Commands)
		if err != nil {
			if errors.Is(err, db.ErrBadBotCommand) || errors.Is(err, db.ErrTooManyBotCommands) {
				jsonError(w, http.StatusBadRequest, err.Error())
			} else {
				jsonError(w, http.StatusInternalServerError, "failed to save commands")
			}
			return
		}
		if onCommandsChanged != nil {
			onCommandsChanged(s.Username, cmds)
		}
		writeJSON(w, http.StatusOK, map[string]any{"commands": cmds})
	}))
}

// ── Admin -> Bots HTTP Handlers ─────────────────────────────────────────────

func (h *adminHandlers) botCreate(w http.ResponseWriter, r *http.Request, s db.Session) {
	var in struct {
		Username  string  `json:"username"`
		FullName  string  `json:"fullName"`
		TokenName string  `json:"tokenName"`
		Channels  []int64 `json:"channels"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	u, rawToken, tokInfo, err := h.db.CreateBot(in.Username, in.FullName, in.TokenName, s.ID, in.Channels)
	if err != nil {
		h.fail(w, "Creating bot", err)
		return
	}
	h.audit(s, "create-bot", u.Username, fmt.Sprintf("channels=%d", len(in.Channels)))
	h.hub.UserChanged(u.ID)
	for _, cid := range in.Channels {
		if ch, err := h.db.GetChannel(cid); err == nil {
			h.hub.ChannelUpdated(ch)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":       u.ID,
		"username": u.Username,
		"token":    rawToken,
		"tokenId":  tokInfo.ID,
	})
}

func (h *adminHandlers) botChannels(w http.ResponseWriter, r *http.Request, s db.Session) {
	var in struct {
		UserID   int64   `json:"userId"`
		Channels []int64 `json:"channels"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	botInfo, err := h.db.BotDetails(in.UserID)
	if err != nil {
		h.fail(w, "Updating bot channels", err)
		return
	}
	added, removed, err := h.db.SetBotChannels(in.UserID, in.Channels, s.ID)
	if err != nil {
		h.fail(w, "Updating bot channels", err)
		return
	}
	h.audit(s, "bot-channels", botInfo.Username, fmt.Sprintf("added=%d removed=%d", len(added), len(removed)))
	for _, cid := range added {
		if ch, err := h.db.GetChannel(cid); err == nil {
			h.hub.ChannelUpdated(ch)
		}
	}
	for _, cid := range removed {
		if ch, err := h.db.GetChannel(cid); err == nil {
			h.hub.ChannelUpdated(ch)
			h.hub.SendUser(in.UserID, map[string]any{"type": "channelRemoved", "id": cid})
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *adminHandlers) botTokenCreate(w http.ResponseWriter, r *http.Request, s db.Session) {
	var in struct {
		UserID int64  `json:"userId"`
		Name   string `json:"name"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	botInfo, err := h.db.BotDetails(in.UserID)
	if err != nil {
		h.fail(w, "Creating bot token", err)
		return
	}
	rawToken, tokInfo, err := h.db.CreateBotToken(in.UserID, in.Name, s.ID)
	if err != nil {
		h.fail(w, "Creating bot token", err)
		return
	}
	h.audit(s, "create-bot-token", botInfo.Username, tokInfo.Name)
	writeJSON(w, http.StatusOK, map[string]any{
		"token":   rawToken,
		"tokenId": tokInfo.ID,
		"name":    tokInfo.Name,
	})
}

func (h *adminHandlers) botTokenRevoke(w http.ResponseWriter, r *http.Request, s db.Session) {
	var in struct {
		ID int64 `json:"id"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	tokHash, botName, err := h.db.RevokeBotToken(in.ID)
	if err != nil {
		h.fail(w, "Revoking bot token", err)
		return
	}
	h.audit(s, "revoke-bot-token", botName, fmt.Sprintf("id=%d", in.ID))
	h.hub.DisconnectSession(tokHash)
	w.WriteHeader(http.StatusNoContent)
}

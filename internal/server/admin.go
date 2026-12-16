package server

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"hyttechat.com/hytte/internal/chat"
	"hyttechat.com/hytte/internal/db"
	"hyttechat.com/hytte/internal/mail"
	"hyttechat.com/hytte/internal/ws"
)

// Admin & moderation (Phase 10). Admins act on accounts, channels, server
// settings and reported messages; every action lands in the audit log.

var errLocked = errors.New("this setting is set by a command-line flag")

// settingsStore is the server settings (D10.3): stored in the database and
// changed in the admin panel; a flag given at startup sets and locks one.
type settingsStore struct {
	db     *db.DB
	locked map[string]string
}

// newSettingsStore applies the settings the flags lock.
func newSettingsStore(database *db.DB, locked map[string]string) (*settingsStore, error) {
	for k, v := range locked {
		if err := database.SetSetting(k, v); err != nil {
			return nil, fmt.Errorf("setting %s: %w", k, err)
		}
	}
	return &settingsStore{db: database, locked: locked}, nil
}

func (s *settingsStore) get() db.ServerSettings {
	v, err := s.db.Settings()
	if err != nil {
		log.Printf("Loading server settings: %v", err)
	}
	return v
}

func (s *settingsStore) set(name, value string) error {
	if _, ok := s.locked[name]; ok {
		return errLocked
	}
	return s.db.SetSetting(name, value)
}

// lockedSettings maps the flags given at startup to the settings they lock.
func lockedSettings(cfg Config) map[string]string {
	out := map[string]string{}
	if cfg.RegistrationFlag {
		out[db.SettingRegistration] = onOff(cfg.OpenRegistration)
	}
	if cfg.RequireMFAFlag {
		out[db.SettingRequireMFA] = onOff(cfg.RequireMFA)
	}
	return out
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

// mfaMissing reports whether the server requires MFA and userID has none:
// they may sign in, but only to set it up.
func (a *authHandlers) mfaMissing(userID int64) bool {
	if a.settings == nil || !a.settings.get().RequireMFA {
		return false
	}
	st, err := a.db.MFA(userID)
	if err != nil {
		log.Printf("Loading MFA status: %v", err)
		return true
	}
	return !st.Enabled()
}

// requireMFASetUp wraps a chat endpoint: refused until required MFA is set up.
func (a *authHandlers) requireMFASetUp(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s, ok := sessionFrom(r); ok && a.mfaMissing(s.ID) {
			http.Error(w, "two-factor authentication required", http.StatusForbidden)
			return
		}
		h(w, r)
	}
}

// MakeAdmin promotes username to admin (D10.1: `hytte --make-admin NAME`).
func MakeAdmin(cfg Config, username string) error {
	database, err := openDB(cfg)
	if err != nil {
		return err
	}
	defer database.Close()
	u, err := database.UserByName(username)
	if err != nil {
		return fmt.Errorf("user %q: %w", username, err)
	}
	if err := database.SetAdmin(u.ID, true); err != nil {
		return err
	}
	if err := database.Audit("(command line)", "promote", u.Username, ""); err != nil {
		return err
	}
	fmt.Printf("%q is now an admin.\n", u.Username)
	return nil
}

// MakeOwner promotes username to instance owner (--make-owner, HYT-14).
func MakeOwner(cfg Config, username string) error {
	database, err := openDB(cfg)
	if err != nil {
		return err
	}
	defer database.Close()
	u, err := database.UserByName(username)
	if err != nil {
		return fmt.Errorf("user %q: %w", username, err)
	}
	if err := database.SetOwner(u.ID); err != nil {
		return err
	}
	if err := database.Audit("(command line)", "make-owner", u.Username, ""); err != nil {
		return err
	}
	fmt.Printf("%q is now an owner.\n", u.Username)
	return nil
}

// ── HTTP ────────────────────────────────────────────────────────────────────

type adminHandlers struct {
	auth      *authHandlers
	db        *db.DB
	chat      *chat.Chat
	hub       *ws.Hub
	notify    *notifier
	settings  *settingsStore
	mail      *mailStore
	avatarDir string
	uploadDir string
	setupURL  func(r *http.Request, token string) string
}

func adminRoutes(mux *http.ServeMux, h *adminHandlers) {
	mux.HandleFunc("GET /admin/state", h.auth.requireAuth(h.admin(h.state), false))
	mux.HandleFunc("POST /admin/user", h.auth.requireAuth(h.admin(h.user), false))
	mux.HandleFunc("POST /admin/channel", h.auth.requireAuth(h.admin(h.channel), false))
	mux.HandleFunc("POST /admin/setting", h.auth.requireAuth(h.admin(h.setting), false))
	mux.HandleFunc("POST /admin/report", h.auth.requireAuth(h.admin(h.report), false))
	mux.HandleFunc("POST /admin/smtp", h.auth.requireAuth(h.admin(h.smtpSave), false))
	mux.HandleFunc("POST /admin/smtp/test", h.auth.requireAuth(h.admin(h.smtpTest), false))
}

// admin lets only admins through; POSTs need the CSRF token.
func (h *adminHandlers) admin(next func(w http.ResponseWriter, r *http.Request, s db.Session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s, _ := sessionFrom(r)
		if r.Method != http.MethodGet && !checkCSRF(r, s) {
			jsonError(w, http.StatusForbidden, "invalid CSRF token")
			return
		}
		ok, err := h.db.IsAdmin(s.ID)
		if err != nil && !errors.Is(err, db.ErrNotFound) {
			log.Printf("Checking admin: %v", err)
		}
		if !ok || h.auth.mfaMissing(s.ID) {
			jsonError(w, http.StatusForbidden, "admins only")
			return
		}
		next(w, r, s)
	}
}

func (h *adminHandlers) fail(w http.ResponseWriter, what string, err error) {
	switch {
	case errors.Is(err, db.ErrNotFound):
		jsonError(w, http.StatusNotFound, what+": not found")
	case errors.Is(err, db.ErrLastAdmin), errors.Is(err, db.ErrProtected), errors.Is(err, errLocked),
		errors.Is(err, db.ErrInvalidChannelName), errors.Is(err, db.ErrChannelExists),
		errors.Is(err, db.ErrInvalidUsername), errors.Is(err, db.ErrUserExists),
		errors.Is(err, db.ErrBadEmail), errors.Is(err, errBadSMTP):
		jsonError(w, http.StatusBadRequest, err.Error())
	default:
		log.Printf("Admin: %s failed: %v", what, err)
		jsonError(w, http.StatusInternalServerError, what+" failed")
	}
}

func (h *adminHandlers) audit(s db.Session, action, target, detail string) {
	if err := h.db.Audit(s.Username, action, target, detail); err != nil {
		log.Printf("Audit log: %v", err)
	}
}

// state is everything the admin panel shows.
func (h *adminHandlers) state(w http.ResponseWriter, r *http.Request, s db.Session) {
	users, err := h.db.AdminUsers()
	if err != nil {
		h.fail(w, "Loading users", err)
		return
	}
	channels, err := h.db.AdminChannels()
	if err != nil {
		h.fail(w, "Loading channels", err)
		return
	}
	reports, err := h.db.Reports(50)
	if err != nil {
		h.fail(w, "Loading reports", err)
		return
	}
	audit, err := h.db.AuditLog(200)
	if err != nil {
		h.fail(w, "Loading the audit log", err)
		return
	}
	locked := []string{}
	for k := range h.settings.locked {
		locked = append(locked, k)
	}
	isOwner, _ := h.db.IsOwner(s.ID)
	smtp := smtpView{Port: 587, TLS: mail.TLSStartTLS}
	if h.mail != nil {
		smtp = h.mail.view()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"users":    users,
		"channels": channels,
		"settings": h.settings.get(),
		"locked":   locked,
		"reports":  reports,
		"audit":    audit,
		"isOwner":  isOwner,
		"smtp":     smtp,
	})
}

// sendSetupLink emails link to email (best-effort) when SMTP is configured and
// builds the JSON payload returned by create and setup-link actions.
func (h *adminHandlers) sendSetupLink(r *http.Request, email, username, link string) (map[string]any, string) {
	res := map[string]any{"link": link}
	if email == "" {
		return res, ""
	}
	res["email"] = email
	if h.mail == nil || !h.mail.configured() {
		res["emailed"] = false
		return res, ""
	}
	if err := h.mail.sendInvite(r.Context(), email, username, link); err != nil {
		log.Printf("Sending setup link email for %s: %v", username, err)
		res["emailed"] = false
		res["emailError"] = err.Error()
		return res, "email failed"
	}
	res["emailed"] = true
	return res, "emailed"
}

func (h *adminHandlers) user(w http.ResponseWriter, r *http.Request, s db.Session) {
	var in struct {
		ID     int64  `json:"id"`
		Name   string `json:"name"`  // action "create"
		Email  string `json:"email"` // action "create", "email", or optional on "setup-link"
		Action string `json:"action"`
		Auth   string `json:"auth"` // step-up auth key for role changes & admin-on-admin actions (HYT-14)
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.Action == "create" {
		email := strings.TrimSpace(in.Email)
		if email != "" && !db.ValidEmail(email) {
			h.fail(w, "Creating the user", db.ErrBadEmail)
			return
		}
		u, token, err := h.db.CreatePendingUser(in.Name)
		if err != nil {
			h.fail(w, "Creating the user", err)
			return
		}
		if email != "" {
			if err := h.db.SetEmail(u.ID, email); err != nil {
				h.fail(w, "Saving email", err)
				return
			}
		}
		res, detail := h.sendSetupLink(r, email, u.Username, h.setupURL(r, token))
		h.audit(s, "create user", u.Username, detail)
		h.hub.UserChanged(u.ID)
		writeJSON(w, http.StatusOK, res)
		return
	}

	target, err := h.db.User(in.ID)
	if err != nil {
		h.fail(w, "Finding the user", err)
		return
	}
	if target.Deleted {
		h.fail(w, "Finding the user", db.ErrNotFound)
		return
	}
	self := in.ID == s.ID
	// HYT-14: regular admins cannot target an owner.
	if targetOwner, _ := h.db.IsOwner(in.ID); targetOwner && !self {
		if actorOwner, _ := h.db.IsOwner(s.ID); !actorOwner {
			jsonError(w, http.StatusForbidden, "only an owner can manage an owner account")
			return
		}
	}
	// HYT-14: require password step-up for role changes and any action targeting an admin.
	if in.Action == "promote" || in.Action == "demote" || target.Admin {
		if h.auth != nil && !h.auth.stepUp(w, r, s.ID, in.Auth) {
			return
		}
	}
	switch in.Action {
	case "promote", "demote":
		if self && in.Action == "demote" {
			jsonError(w, http.StatusBadRequest, "ask another admin to remove your admin role")
			return
		}
		if err := h.db.SetAdmin(in.ID, in.Action == "promote"); err != nil {
			h.fail(w, "Changing the role", err)
			return
		}
		h.hub.UserChanged(in.ID)
		h.hub.SendUser(in.ID, roleEvent(in.Action == "promote"))

	case "disable", "enable":
		if self {
			jsonError(w, http.StatusBadRequest, "you can't disable your own account")
			return
		}
		if err := h.db.SetDisabled(in.ID, in.Action == "disable"); err != nil {
			h.fail(w, "Changing the account", err)
			return
		}
		if in.Action == "disable" {
			if h.auth != nil && h.auth.mfa != nil {
				h.auth.mfa.purgeUser(in.ID)
			}
			h.hub.AccountRemoved(in.ID, nil, nil)
		}

	case "reset-mfa":
		if self {
			jsonError(w, http.StatusBadRequest, "use Settings → Two-factor authentication to manage your own 2FA")
			return
		}
		if err := h.db.ResetMFA(in.ID); err != nil {
			h.fail(w, "Resetting MFA", err)
			return
		}
		if h.auth != nil && h.auth.mfa != nil {
			h.auth.mfa.purgeUser(in.ID)
		}
		h.hub.DisconnectUser(in.ID)

	case "setup-link":
		// Instead of a password reset (Phase 4): the user sets a new
		// password; with their recovery key they keep their identity.
		if email := strings.TrimSpace(in.Email); email != "" {
			if err := h.db.SetEmail(in.ID, email); err != nil {
				h.fail(w, "Saving email", err)
				return
			}
		}
		email, _ := h.db.UserEmail(in.ID)
		token, err := h.db.NewSetupToken(in.ID)
		if err != nil {
			h.fail(w, "Creating the setup link", err)
			return
		}
		if ts, err := h.db.RecordSetupNotice(in.ID, s.Username); err != nil {
			log.Printf("Recording setup notice for %s: %v", target.Name, err)
		} else {
			h.hub.SendUser(in.ID, setupNoticeEvent(ts, s.Username))
		}
		if h.notify != nil {
			h.notify.securityAlert(in.ID, fmt.Sprintf("An admin (@%s) generated a password setup link for your account.", s.Username))
		}
		res, detail := h.sendSetupLink(r, email, target.Name, h.setupURL(r, token))
		h.audit(s, in.Action, target.Name, detail)
		writeJSON(w, http.StatusOK, res)
		return

	case "email":
		if err := h.db.SetEmail(in.ID, in.Email); err != nil {
			h.fail(w, "Saving email", err)
			return
		}

	case "delete":
		if self {
			jsonError(w, http.StatusBadRequest, "you can't delete your own account")
			return
		}
		before, err := h.chat.Channels(in.ID)
		if err != nil {
			h.fail(w, "Deleting the user", err)
			return
		}
		gone, err := h.db.DeleteUser(in.ID)
		if err != nil {
			h.fail(w, "Deleting the user", err)
			return
		}
		if h.auth != nil && h.auth.mfa != nil {
			h.auth.mfa.purgeUser(in.ID)
		}
		if gone.Avatar != "" {
			os.Remove(filepath.Join(h.avatarDir, filepath.Base(gone.Avatar)))
		}
		var dms, left []chat.Channel
		for _, c := range before {
			switch c.Kind {
			case db.KindDM:
				dms = append(dms, c)
			case db.KindPrivate, db.KindGroup:
				if after, err := h.chat.AnyChannel(c.ID); err == nil {
					left = append(left, after)
				}
			}
		}
		h.hub.AccountRemoved(in.ID, dms, left)
		// Browsers reload their state: messages already on screen carry the
		// old name, and keys and display names follow the account.
		h.hub.Broadcast(struct {
			Type string `json:"type"`
		}{"userDeleted"})

	default:
		jsonError(w, http.StatusBadRequest, "unknown action")
		return
	}
	h.audit(s, in.Action, target.Name, "")
	w.WriteHeader(http.StatusNoContent)
}

func roleEvent(admin bool) any {
	return struct {
		Type  string `json:"type"`
		Admin bool   `json:"admin"`
	}{"role", admin}
}

func setupNoticeEvent(ts int64, actor string) any {
	return struct {
		Type  string `json:"type"`
		TS    int64  `json:"ts"`
		Actor string `json:"actor"`
	}{"setupNotice", ts, actor}
}

func (h *adminHandlers) channel(w http.ResponseWriter, r *http.Request, s db.Session) {
	var in struct {
		ID     int64  `json:"id"`
		Action string `json:"action"`
		Name   string `json:"name"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	list, err := h.db.AdminChannels()
	if err != nil {
		h.fail(w, "Loading channels", err)
		return
	}
	var name string
	for _, c := range list {
		if c.ID == in.ID {
			name = "#" + c.Name
		}
	}
	if name == "" {
		h.fail(w, "Finding the channel", db.ErrNotFound)
		return
	}
	// Members of a live channel, for the removal events.
	before, _ := h.chat.AnyChannel(in.ID)
	detail := ""
	switch in.Action {
	case "rename":
		if err := h.db.RenameChannel(in.ID, in.Name); err != nil {
			h.fail(w, "Renaming the channel", err)
			return
		}
		detail = "to #" + in.Name
		if c, err := h.chat.AnyChannel(in.ID); err == nil {
			h.hub.ChannelUpdated(c)
		}
	case "archive":
		if err := h.db.SetArchived(in.ID, true); err != nil {
			h.fail(w, "Archiving the channel", err)
			return
		}
		if before.ID != 0 {
			h.hub.ChannelRemoved(before)
		}
	case "restore":
		if err := h.db.SetArchived(in.ID, false); err != nil {
			h.fail(w, "Restoring the channel", err)
			return
		}
		if c, err := h.chat.AnyChannel(in.ID); err == nil {
			h.hub.ChannelUpdated(c)
		}
	case "delete":
		uploads, _ := h.db.ChannelUploads(in.ID)
		if err := h.db.DeleteChannel(in.ID); err != nil {
			h.fail(w, "Deleting the channel", err)
			return
		}
		if h.uploadDir != "" {
			for _, name := range uploads {
				if uploadNameRE.MatchString(name) {
					_ = os.Remove(filepath.Join(h.uploadDir, name))
				}
			}
		}
		_ = h.db.DeleteChannelUploads(in.ID)
		if before.ID != 0 {
			h.hub.ChannelRemoved(before)
		}
	default:
		jsonError(w, http.StatusBadRequest, "unknown action")
		return
	}
	h.audit(s, in.Action+" channel", name, detail)
	w.WriteHeader(http.StatusNoContent)
}

func (h *adminHandlers) setting(w http.ResponseWriter, r *http.Request, s db.Session) {
	var in struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if !db.ValidSetting(in.Name, in.Value) {
		jsonError(w, http.StatusBadRequest, "invalid setting")
		return
	}
	if err := h.settings.set(in.Name, in.Value); err != nil {
		h.fail(w, "Changing the setting", err)
		return
	}
	h.audit(s, "setting", in.Name, in.Value)
	h.hub.Broadcast(ws.PolicyEvent(h.settings.get()))
	if in.Name == db.SettingRequireMFA && in.Value == "on" {
		// Users without MFA reconnect into the "set it up first" screen.
		users, err := h.db.AdminUsers()
		if err == nil {
			for _, u := range users {
				if !u.MFA {
					h.hub.DisconnectUser(u.ID)
				}
			}
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *adminHandlers) report(w http.ResponseWriter, r *http.Request, s db.Session) {
	var in struct {
		ID     int64  `json:"id"`
		Action string `json:"action"` // "remove" (the message) | "dismiss"
	}
	if !readJSON(w, r, &in) {
		return
	}
	rep, err := h.db.GetReport(in.ID)
	if err != nil {
		h.fail(w, "Finding the report", err)
		return
	}
	if rep.ResolvedAt != 0 {
		jsonError(w, http.StatusConflict, "report is already resolved")
		return
	}
	resolution := "dismissed"
	switch in.Action {
	case "dismiss":
	case "remove":
		resolution = "removed"
		if rep.MessageID != 0 {
			m, root, ch, err := h.chat.RemoveMessage(rep.MessageID)
			if err != nil && !errors.Is(err, db.ErrNotFound) {
				h.fail(w, "Removing the message", err)
				return
			}
			if err == nil {
				h.hub.MessageRemoved(m, root, ch)
			}
		}
	default:
		jsonError(w, http.StatusBadRequest, "unknown action")
		return
	}
	if err := h.db.ResolveReport(in.ID, s.Username, resolution); err != nil {
		h.fail(w, "Resolving the report", err)
		return
	}
	h.audit(s, "report "+resolution, "message by "+rep.Author, "in "+rep.ChannelName+", report #"+strconv.FormatInt(rep.ID, 10))
	h.hub.ReportsChanged()
	w.WriteHeader(http.StatusNoContent)
}

func (h *adminHandlers) smtpSave(w http.ResponseWriter, r *http.Request, s db.Session) {
	if ok, _ := h.db.IsOwner(s.ID); !ok {
		jsonError(w, http.StatusForbidden, "only an owner can change email settings")
		return
	}
	if h.mail == nil {
		jsonError(w, http.StatusInternalServerError, "email settings unavailable")
		return
	}
	var in smtpInput
	if !readJSON(w, r, &in) {
		return
	}
	if h.auth != nil && !h.auth.stepUp(w, r, s.ID, in.Auth) {
		return
	}
	if err := h.mail.set(in); err != nil {
		h.fail(w, "Saving email settings", err)
		return
	}
	cfg := h.mail.get()
	detail := "off"
	if cfg.Enabled {
		detail = fmt.Sprintf("on (%s:%d, %s)", cfg.Host, cfg.Port, cfg.TLS)
	}
	h.audit(s, "smtp", "email", detail)
	w.WriteHeader(http.StatusNoContent)
}

func (h *adminHandlers) smtpTest(w http.ResponseWriter, r *http.Request, s db.Session) {
	if ok, _ := h.db.IsOwner(s.ID); !ok {
		jsonError(w, http.StatusForbidden, "only an owner can test email settings")
		return
	}
	if h.mail == nil {
		jsonError(w, http.StatusInternalServerError, "email settings unavailable")
		return
	}
	if h.auth != nil && h.auth.limiter != nil && !h.auth.limiter.allow(fmt.Sprintf("smtp-test:%d", s.ID), 5, 3) {
		jsonError(w, http.StatusTooManyRequests, "sending too many test emails — slow down")
		return
	}
	var in struct {
		To string `json:"to"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	to := strings.TrimSpace(in.To)
	if to == "" || !db.ValidEmail(to) {
		h.fail(w, "Testing email", db.ErrBadEmail)
		return
	}
	if err := h.mail.sendTest(r.Context(), to); err != nil {
		if errors.Is(err, errBadSMTP) {
			h.fail(w, "Testing email", err)
			return
		}
		h.audit(s, "smtp test", "failed", "")
		jsonError(w, http.StatusBadGateway, err.Error())
		return
	}
	h.audit(s, "smtp test", "sent", "")
	w.WriteHeader(http.StatusNoContent)
}

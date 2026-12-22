package server

import (
	"context"
	"encoding/base64"
	"errors"
	"log"
	"net/http"
	"strconv"
	"sync"
	"time"

	"hyttechat.com/hytte/internal/chat"
	"hyttechat.com/hytte/internal/db"
	"hyttechat.com/hytte/internal/push"
)

// pushHold is how long a push waits while the user has an active tab
// (D8.3): if they read the message meanwhile, no push goes out.
const pushHold = 60 * time.Second

// notifier wakes the service workers of a message's readers (Phase 8).
// Every message is end-to-end encrypted, so the server can't tell which
// ones matter: it sends a content-free wake-up to everyone whose effective
// push level isn't "nothing", and the service worker decrypts and decides.
type notifier struct {
	db     *db.DB
	active func(userID int64) bool
	send   func(ctx context.Context, sub push.Subscription, v any) error
	onSent func(status string) // optional metrics hook: "ok", "gone", "error"
	hold   time.Duration
	slots  chan struct{} // concurrent requests to push services

	mu     sync.Mutex
	timers map[*time.Timer]bool
}

func newNotifier(database *db.DB, sender *push.Sender, active func(int64) bool) *notifier {
	return &notifier{
		db:     database,
		active: active,
		send:   sender.Send,
		hold:   pushHold,
		slots:  make(chan struct{}, 16),
		timers: map[*time.Timer]bool{},
	}
}

// vapidKeys loads the server's VAPID key pair, made once and kept in the
// database next to the other server secrets.
func vapidKeys(database *db.DB) (*push.Keys, error) {
	raw, err := database.Secret("vapid")
	if err != nil {
		return nil, err
	}
	return push.ParseKeys(base64.RawURLEncoding.EncodeToString(raw))
}

// vapidSubject is how a push service can reach the server's admin: its
// stable address, or the project's site for local and tunnel setups.
func vapidSubject(domain string) string {
	if domain != "" && domain != "localhost" {
		return "https://" + domain
	}
	return "https://hyttechat.com"
}

// posted is the hub's OnPost hook; it never blocks the hub.
func (n *notifier) posted(authorID int64, m chat.Message, ch chat.Channel) {
	go n.dispatch(authorID, m, ch)
}

// securityAlert sends an immediate Web Push alert to all active subscriptions
// of userID (e.g. when an admin issues a setup link, HYT-01c).
func (n *notifier) securityAlert(userID int64, text string) {
	if n == nil {
		return
	}
	go func() {
		subs, err := n.db.UserPushTargets(userID)
		if err != nil || len(subs) == 0 {
			return
		}
		n.sendAll(subs, map[string]any{"type": "security", "text": text})
	}()
}

func (n *notifier) dispatch(authorID int64, m chat.Message, ch chat.Channel) {
	targets, err := n.db.PushTargets(ch, authorID)
	if err != nil {
		log.Printf("push: listing targets: %v", err)
		return
	}
	byUser := map[int64][]db.PushTarget{}
	var order []int64
	for _, t := range targets {
		if _, ok := byUser[t.UserID]; !ok {
			order = append(order, t.UserID)
		}
		byUser[t.UserID] = append(byUser[t.UserID], t)
	}
	wake := push.WakeUp{Channel: m.Channel, ID: m.ID}
	for _, uid := range order {
		subs := byUser[uid]
		if n.active != nil && n.active(uid) {
			n.later(func() {
				if read, err := n.db.IsRead(uid, m.Channel, m.ID, m.Parent); err == nil && read {
					return
				}
				n.sendAll(subs, wake)
			})
			continue
		}
		n.sendAll(subs, wake)
	}
}

func (n *notifier) later(fn func()) {
	n.mu.Lock()
	defer n.mu.Unlock()
	var t *time.Timer
	t = time.AfterFunc(n.hold, func() {
		n.mu.Lock()
		delete(n.timers, t)
		n.mu.Unlock()
		fn()
	})
	n.timers[t] = true
}

// stop cancels pending held pushes (tests, shutdown).
func (n *notifier) stop() {
	n.mu.Lock()
	defer n.mu.Unlock()
	for t := range n.timers {
		t.Stop()
	}
	n.timers = map[*time.Timer]bool{}
}

func (n *notifier) sendAll(subs []db.PushTarget, payload any) {
	for _, t := range subs {
		n.slots <- struct{}{}
		var sub push.Subscription
		sub.Endpoint = t.Endpoint
		sub.Keys.P256dh = t.P256dh
		sub.Keys.Auth = t.Auth
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		err := n.send(ctx, sub, payload)
		cancel()
		<-n.slots
		switch {
		case errors.Is(err, push.ErrGone), errors.Is(err, push.ErrBadSubscription):
			if n.onSent != nil {
				n.onSent("gone")
			}
			if err := n.db.DropPushSubscription(t.ID); err != nil {
				log.Printf("push: dropping subscription: %v", err)
			}
		case err != nil:
			if n.onSent != nil {
				n.onSent("error")
			}
			log.Printf("push: %v", err)
		default:
			if n.onSent != nil {
				n.onSent("ok")
			}
		}
	}
}

// ── HTTP: settings, subscriptions, and the service worker's message fetch ──

type notifyHandlers struct {
	auth    *authHandlers
	db      *db.DB
	chat    *chat.Chat
	vapid   *push.Keys
	changed func(userID int64, v any) // tells the user's other tabs
}

func notifyRoutes(mux *http.ServeMux, h *notifyHandlers) {
	mux.HandleFunc("GET /notify", h.auth.requireAuth(h.get, false))
	mux.HandleFunc("POST /notify", h.save)
	mux.HandleFunc("POST /notify/channel", h.saveChannel)
	mux.HandleFunc("POST /push/subscribe", h.subscribe)
	mux.HandleFunc("POST /push/unsubscribe", h.unsubscribe)
	mux.HandleFunc("GET /push/message", h.auth.requireAuth(h.message, false))
}

type notifyState struct {
	Settings db.NotifySettings `json:"settings"`
	Channels map[int64]string  `json:"channels"`
	VAPID    string            `json:"vapid,omitempty"`
}

func (h *notifyHandlers) state(userID int64) (notifyState, error) {
	s, err := h.db.GetNotifySettings(userID)
	if err != nil {
		return notifyState{}, err
	}
	chs, err := h.db.ChannelNotify(userID)
	if err != nil {
		return notifyState{}, err
	}
	st := notifyState{Settings: s, Channels: chs}
	if h.vapid != nil {
		st.VAPID = h.vapid.Public()
	}
	return st, nil
}

func (h *notifyHandlers) get(w http.ResponseWriter, r *http.Request) {
	s, ok := sessionFrom(r)
	if !ok {
		jsonError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	st, err := h.state(s.ID)
	if err != nil {
		log.Printf("Loading notification settings: %v", err)
		jsonError(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *notifyHandlers) announce(userID int64) {
	if h.changed == nil {
		return
	}
	if st, err := h.state(userID); err == nil {
		h.changed(userID, struct {
			Type string `json:"type"`
			notifyState
		}{"notifySettings", st})
	}
}

func (h *notifyHandlers) save(w http.ResponseWriter, r *http.Request) {
	s, _, ok := h.auth.session(w, r)
	if !ok {
		return
	}
	var in db.NotifySettings
	if !readJSON(w, r, &in) {
		return
	}
	if err := h.db.SetNotifySettings(s.ID, in); err != nil {
		if errors.Is(err, db.ErrBadProfile) {
			jsonError(w, http.StatusBadRequest, "invalid notification settings")
			return
		}
		log.Printf("Saving notification settings: %v", err)
		jsonError(w, http.StatusInternalServerError, "internal error")
		return
	}
	h.announce(s.ID)
	w.WriteHeader(http.StatusNoContent)
}

func (h *notifyHandlers) saveChannel(w http.ResponseWriter, r *http.Request) {
	s, _, ok := h.auth.session(w, r)
	if !ok {
		return
	}
	var in struct {
		Channel int64  `json:"channel"`
		Level   string `json:"level"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if _, err := h.chat.Channel(in.Channel, s.ID); err != nil {
		jsonError(w, http.StatusNotFound, "conversation not found")
		return
	}
	if err := h.db.SetChannelNotify(s.ID, in.Channel, in.Level); err != nil {
		if errors.Is(err, db.ErrBadProfile) {
			jsonError(w, http.StatusBadRequest, "invalid level")
			return
		}
		jsonError(w, http.StatusInternalServerError, "internal error")
		return
	}
	h.announce(s.ID)
	w.WriteHeader(http.StatusNoContent)
}

func (h *notifyHandlers) subscribe(w http.ResponseWriter, r *http.Request) {
	s, token, ok := h.auth.session(w, r)
	if !ok {
		return
	}
	if h.vapid == nil {
		jsonError(w, http.StatusServiceUnavailable, "push is not available")
		return
	}
	var in push.Subscription
	if !readJSON(w, r, &in) {
		return
	}
	sub, err := in.Check()
	if err != nil {
		jsonError(w, http.StatusBadRequest, "not a push subscription of a known browser push service")
		return
	}
	if err := h.db.SavePushSubscription(s.ID, token, sub.Endpoint, sub.Keys.P256dh, sub.Keys.Auth); err != nil {
		log.Printf("Saving push subscription: %v", err)
		jsonError(w, http.StatusInternalServerError, "internal error")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *notifyHandlers) unsubscribe(w http.ResponseWriter, r *http.Request) {
	s, _, ok := h.auth.session(w, r)
	if !ok {
		return
	}
	var in struct {
		Endpoint string `json:"endpoint"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if err := h.db.DeletePushSubscription(s.ID, in.Endpoint); err != nil {
		jsonError(w, http.StatusInternalServerError, "internal error")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type keyOwner struct {
	db.IdentityKey
	User string `json:"user"`
}

// message gives the service worker what it needs to decrypt one message
// and apply the user's rules: the envelope, the conversation, this user's
// wrapped keys for it, the identity keys involved, and the settings.
func (h *notifyHandlers) message(w http.ResponseWriter, r *http.Request) {
	s, ok := sessionFrom(r)
	if !ok {
		jsonError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	chID, _ := strconv.ParseInt(r.URL.Query().Get("c"), 10, 64)
	id, _ := strconv.Atoi(r.URL.Query().Get("m"))
	m, err := h.db.GetMessage(id)
	if err != nil || m.Channel != chID {
		jsonError(w, http.StatusNotFound, "message not found")
		return
	}
	ch, err := h.chat.Channel(chID, s.ID)
	if err != nil {
		jsonError(w, http.StatusNotFound, "message not found")
		return
	}
	if m.Parent > 0 {
		if root, err := h.chat.Root(m.Parent); err == nil {
			m.Followers = root.Followers
		}
	}
	keys, err := h.db.KeysFor(s.ID, chID)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "internal error")
		return
	}
	owners := map[int64]keyOwner{}
	for _, k := range keys {
		if _, ok := owners[k.Sender]; ok {
			continue
		}
		if ik, name, err := h.db.IdentityKeyOwner(k.Sender); err == nil {
			owners[k.Sender] = keyOwner{ik, name}
		}
	}
	if me, err := h.chat.User(s.ID); err == nil {
		for _, k := range me.Keys {
			owners[k.ID] = keyOwner{k, me.Name}
		}
	}
	authorName := m.Author
	// User groups (1.3): the service worker counts @handle of a group the
	// recipient is in as a mention.
	groups, err := h.db.GroupHandlesOf(s.ID)
	if err != nil {
		groups = []string{}
	}
	// D10.3: with the broadcast setting on "admins", only admins'
	// @channel/@all/@here notify.
	broadcastOK := true
	if set, err := h.chat.Settings(); err == nil && set.Broadcast == "admins" {
		broadcastOK = false
	}
	if au, err := h.db.UserByName(m.Author); err == nil {
		if info, err := h.chat.User(au.ID); err == nil {
			broadcastOK = broadcastOK || info.Admin
			for _, k := range info.Keys {
				owners[k.ID] = keyOwner{k, info.Name}
			}
			if info.Nickname != "" {
				authorName = info.Nickname
			} else if info.FullName != "" {
				authorName = info.FullName
			}
		}
	}
	st, err := h.state(s.ID)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "internal error")
		return
	}
	m.Reactions = nil
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"me":          s.Username,
		"message":     m,
		"authorName":  authorName,
		"broadcastOK": broadcastOK,
		"groups":      groups,
		"channel": map[string]any{
			"id": ch.ID, "name": ch.Name, "kind": ch.Kind, "members": ch.Members,
		},
		"keys":     keys,
		"owners":   owners,
		"settings": st.Settings,
		"level":    st.Channels[ch.ID],
	})
}

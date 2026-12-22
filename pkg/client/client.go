// Package client is a high-level Go client for hytte servers. It speaks the
// same HTTP + WebSocket protocol as the browser app and uses pkg/e2e for
// byte-for-byte compatible end-to-end encryption.
//
// A Client authenticates with either a user password (plus TOTP when the
// account has MFA) or a bot bearer token, keeps a WebSocket open with
// automatic reconnects, and manages channel keys on its own: it unwraps the
// keys shared with its identity, creates or rotates a conversation's key when
// it is the first member online, and shares keys with new members who ask.
//
//	c, _ := client.New(client.Config{Server: "https://chat.example.com", BotToken: tok, Identity: id})
//	c.Handle(client.Handlers{Message: func(m *client.Message) { ... }})
//	go c.Run(ctx)
//	c.WaitReady(ctx)
//	c.Send(ctx, c.ChannelByName("deploys").ID, "Deployed ✅")
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"hyttechat.com/hytte/pkg/e2e"
)

// Errors returned by the client.
var (
	ErrNotConnected = errors.New("not connected to the hytte server")
	ErrNoKey        = errors.New("this conversation's key hasn't reached this device yet; a member who is online shares it automatically")
	ErrMFARequired  = errors.New("two-factor authentication code required")
	ErrNoIdentity   = errors.New("no unlocked E2E identity")
	ErrTimeout      = errors.New("timed out waiting for the server")
	ErrNotMember    = errors.New("not a member of this conversation")
)

// BotTokenPrefix starts every bot bearer token.
const BotTokenPrefix = "hytte_bot_"

// Config configures a Client.
type Config struct {
	// Server is the base URL, e.g. "https://chat.example.com".
	Server string
	// BotToken authenticates as a bot ("hytte_bot_..."). Leave empty for a
	// password login (Login) or a resumed session (Session).
	BotToken string
	// Identity is the bot's E2E identity (from its local key file). For
	// password logins it is filled in by Login.
	Identity *e2e.Identity
	// Session resumes an earlier password login (see Client.Session).
	Session *Session
	// Trust pins other users' identity keys (TOFU). Defaults to an in-memory
	// store, which trusts every key seen first in this process.
	Trust TrustStore
	// HTTPClient is used for every request; defaults to one with a 30s timeout.
	HTTPClient *http.Client
	// UserAgent is sent with every request (shown in the session list).
	UserAgent string
	// Logf receives diagnostic messages; nil discards them.
	Logf func(format string, args ...any)
	// NoFulfil stops this client from sharing channel keys with members
	// who ask for them. One-shot clients without persistent key pins (CI
	// bots) should set it, so a fresh trust-on-first-use run never hands
	// keys to a server-substituted identity (L-8).
	NoFulfil bool
	// RequireVerified drops new and edited messages whose signature doesn't
	// verify against a pinned key of the named author, instead of passing
	// them to Handlers.Message/Edit (with Verified=false). Bots that act on
	// what they read should set it.
	RequireVerified bool
	// SeenPath, when set, persists the replay guard (envelope UUID -> first
	// message ID and last seq) so a replayed or rolled-back message is still
	// caught after a restart. Store it next to the pins file.
	SeenPath string
	// KeyWait is how long sending waits for a conversation's key to be
	// shared with this identity (default 8s, like the browser).
	KeyWait time.Duration
}

// Session is a resumable password-login session. Persist it together with
// the unlocked identity (e.g. in the OS keyring) to skip the password.
type Session struct {
	Username   string `json:"username"`
	CookieName string `json:"cookieName"`
	Token      string `json:"token"`
	CSRF       string `json:"csrf"`
	// Bundle is the unwrapped private key bundle (PKCS#8, base64), so a
	// resumed session doesn't need the password to decrypt.
	DH    string `json:"dh"`
	Sign  string `json:"sign"`
	KeyID int64  `json:"keyId"`
}

// Client is a connected hytte account (user or bot). Its methods are safe for
// concurrent use.
type Client struct {
	cfg    Config
	base   *url.URL
	http   *http.Client
	trust  TrustStore
	logf   func(string, ...any)
	isBot  bool
	sessMu sync.RWMutex
	sess   *Session

	mu       sync.Mutex
	st       *state
	handlers Handlers
	conn     *wsConn
	ready    chan struct{} // closed on the first hello after (re)connect
	waiters  map[string]chan json.RawMessage
	sends    map[string]chan sendResult
	nonces   map[string]time.Time // bot commands/clicks seen (replay guard)
	seq      int
	stopping bool

	// Sidebar layout (prefs.go): newest sealed version seen; prefsSave
	// serializes UpdateSidebar.
	prefsData    string
	prefsVersion int64
	prefsKnown   bool
	prefsSave    sync.Mutex

	seenTimer *time.Timer
	seenWrite sync.Mutex
}

// New creates a client. Call Login (password accounts) or set BotToken +
// Identity (bots) before Run.
func New(cfg Config) (*Client, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(cfg.Server), "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("invalid server URL %q (want https://host)", cfg.Server)
	}
	if cfg.BotToken != "" && !strings.HasPrefix(cfg.BotToken, BotTokenPrefix) {
		return nil, fmt.Errorf("bot tokens start with %q", BotTokenPrefix)
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	trust := cfg.Trust
	if trust == nil {
		trust = NewMemoryTrust()
	}
	logf := cfg.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	if cfg.KeyWait <= 0 {
		cfg.KeyWait = 8 * time.Second
	}
	if cfg.UserAgent == "" {
		cfg.UserAgent = "hytte-go-client/1"
	}
	c := &Client{
		cfg: cfg, base: u, http: hc, trust: trust, logf: logf,
		isBot:   cfg.BotToken != "",
		st:      newState(),
		ready:   make(chan struct{}),
		waiters: map[string]chan json.RawMessage{},
		sends:   map[string]chan sendResult{},
	}
	if err := c.loadSeen(); err != nil {
		return nil, err
	}
	if cfg.Session != nil {
		if err := c.resume(cfg.Session); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// IsBot reports whether the client authenticates with a bot token.
func (c *Client) IsBot() bool { return c.isBot }

// Me is the logged-in username ("" before the first hello for bots).
func (c *Client) Me() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.st.me != "" {
		return c.st.me
	}
	if s := c.Session(); s != nil {
		return s.Username
	}
	return ""
}

// Identity is the client's unlocked E2E identity (nil before Login).
func (c *Client) Identity() *e2e.Identity {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg.Identity
}

// Session returns the current password-login session (nil for bots).
func (c *Client) Session() *Session {
	c.sessMu.RLock()
	defer c.sessMu.RUnlock()
	if c.sess == nil {
		return nil
	}
	cp := *c.sess
	return &cp
}

func (c *Client) resume(s *Session) error {
	dh, err1 := e2e.UnB64(s.DH)
	sign, err2 := e2e.UnB64(s.Sign)
	if err1 != nil || err2 != nil {
		return errors.New("corrupt saved session keys")
	}
	id, err := e2e.ImportIdentity(e2e.PrivateBundle{DH: dh, Sign: sign})
	if err != nil {
		return fmt.Errorf("importing saved identity: %w", err)
	}
	id.KeyID = s.KeyID
	cp := *s
	c.sessMu.Lock()
	c.sess = &cp
	c.sessMu.Unlock()
	c.mu.Lock()
	c.cfg.Identity = id
	c.mu.Unlock()
	return nil
}

// ── Login ────────────────────────────────────────────────────────────────────

type keysResponse struct {
	Salt   string  `json:"salt"`
	KDF    e2e.KDF `json:"kdf"`
	Bundle string  `json:"bundle"`
	KeyID  int64   `json:"keyId"`
	CSRF   string  `json:"csrf"`

	MFARequired bool   `json:"mfaRequired"`
	MFAToken    string `json:"mfaToken"`
	TOTP        bool   `json:"totp"`
}

// Login signs in with a password: it derives the auth key locally
// (Argon2id, never sending the password), asks totp for a code when the
// account has two-factor authentication, and unlocks the E2E identity.
// totp may be nil when MFA is not expected (ErrMFARequired is returned then).
func (c *Client) Login(ctx context.Context, username, password string, totp func(ctx context.Context) (string, error)) error {
	if c.isBot {
		return errors.New("bots authenticate with their token, not a password")
	}
	var pre struct {
		Salt string  `json:"salt"`
		KDF  e2e.KDF `json:"kdf"`
	}
	if _, err := c.postJSON(ctx, "/auth/prelogin", map[string]string{"username": username}, &pre, false); err != nil {
		return err
	}
	acc, err := e2e.DeriveAccount(password, pre.Salt, pre.KDF)
	if err != nil {
		return err
	}
	var kr keysResponse
	resp, err := c.postJSON(ctx, "/auth/login", map[string]string{"username": username, "auth": acc.Auth}, &kr, false)
	if err != nil {
		return err
	}
	if kr.MFARequired {
		if !kr.TOTP {
			return errors.New("this account only has passkeys for two-factor authentication; add an authenticator app (TOTP) to sign in from the terminal")
		}
		if totp == nil {
			return ErrMFARequired
		}
		code, err := totp(ctx)
		if err != nil {
			return err
		}
		ticket := kr.MFAToken
		kr = keysResponse{}
		resp, err = c.postJSON(ctx, "/auth/login/totp", map[string]string{"mfaToken": ticket, "code": strings.TrimSpace(code)}, &kr, false)
		if err != nil {
			return err
		}
	}
	return c.finishLogin(resp, username, acc.WrapKey, kr)
}

func (c *Client) finishLogin(resp *http.Response, username string, wrapKey []byte, kr keysResponse) error {
	var cookie *http.Cookie
	for _, ck := range resp.Cookies() {
		if strings.HasSuffix(ck.Name, "hytte-session") && ck.Value != "" {
			cookie = ck
		}
	}
	if cookie == nil {
		return errors.New("server did not start a session")
	}
	if kr.Bundle == "" || kr.KeyID <= 0 {
		return errors.New("this account has no E2E keys yet; finish setting it up in the browser first")
	}
	priv, err := e2e.UnwrapBundle(wrapKey, kr.Bundle, username)
	if err != nil {
		return fmt.Errorf("unlocking your keys: %w", err)
	}
	id, err := e2e.ImportIdentity(priv)
	if err != nil {
		return err
	}
	id.KeyID = kr.KeyID
	s := &Session{
		Username: username, CookieName: cookie.Name, Token: cookie.Value, CSRF: kr.CSRF,
		DH: e2e.B64(priv.DH), Sign: e2e.B64(priv.Sign), KeyID: kr.KeyID,
	}
	c.sessMu.Lock()
	c.sess = s
	c.sessMu.Unlock()
	c.mu.Lock()
	c.cfg.Identity = id
	c.mu.Unlock()
	return nil
}

// Logout ends a password session on the server.
func (c *Client) Logout(ctx context.Context) error {
	if c.isBot || c.Session() == nil {
		return nil
	}
	_, err := c.postJSON(ctx, "/auth/logout", map[string]any{}, nil, true)
	c.sessMu.Lock()
	c.sess = nil
	c.sessMu.Unlock()
	return err
}

// ── Bots ─────────────────────────────────────────────────────────────────────

// BotInfo is what the server knows about the authenticated bot.
type BotInfo struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	FullName string `json:"fullName"`
	KeyID    int64  `json:"keyId"`
	PubDH    string `json:"pubDH"`
	PubSign  string `json:"pubSign"`
}

// BotMe returns the bot account behind the token.
func (c *Client) BotMe(ctx context.Context) (BotInfo, error) {
	var out BotInfo
	err := c.getJSON(ctx, "/bot/me", &out)
	return out, err
}

// RegisterBotKeys publishes the public half of id as the bot's identity.
// Re-registering the same keys is a no-op; different keys need replace.
func (c *Client) RegisterBotKeys(ctx context.Context, id *e2e.Identity, replace bool) (keyID int64, err error) {
	var out struct {
		KeyID int64 `json:"keyId"`
	}
	_, err = c.postJSON(ctx, "/bot/keys", map[string]any{"pubDH": id.PubDH, "pubSign": id.PubSign, "replace": replace}, &out, true)
	if err != nil {
		return 0, err
	}
	id.KeyID = out.KeyID
	return out.KeyID, nil
}

// ── HTTP plumbing ────────────────────────────────────────────────────────────

// APIError is a non-2xx answer from the server.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("server answered HTTP %d", e.Status)
	}
	return e.Message
}

func (c *Client) url(path string) string {
	return c.base.String() + path
}

// authorize adds the bot token or the session cookie (+ CSRF) to r.
func (c *Client) authorize(r *http.Request, csrf bool) {
	r.Header.Set("User-Agent", c.cfg.UserAgent)
	if c.isBot {
		r.Header.Set("Authorization", "Bearer "+c.cfg.BotToken)
		return
	}
	if s := c.Session(); s != nil {
		r.AddCookie(&http.Cookie{Name: s.CookieName, Value: s.Token})
		if csrf {
			r.Header.Set("X-CSRF-Token", s.CSRF)
		}
	}
}

func (c *Client) do(r *http.Request) (*http.Response, error) {
	resp, err := c.http.Do(r)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		var e struct {
			Error string `json:"error"`
		}
		msg := strings.TrimSpace(string(body))
		if json.Unmarshal(body, &e) == nil && e.Error != "" {
			msg = e.Error
		}
		return nil, &APIError{Status: resp.StatusCode, Message: msg}
	}
	return resp, nil
}

func (c *Client) postJSON(ctx context.Context, path string, in, out any, authed bool) (*http.Response, error) {
	return c.sendJSON(ctx, http.MethodPost, path, in, out, authed)
}

// putJSON is an authenticated PUT.
func (c *Client) putJSON(ctx context.Context, path string, in, out any) (*http.Response, error) {
	return c.sendJSON(ctx, http.MethodPut, path, in, out, true)
}

func (c *Client) sendJSON(ctx context.Context, method, path string, in, out any, authed bool) (*http.Response, error) {
	body, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	r, err := http.NewRequestWithContext(ctx, method, c.url(path), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Content-Type", "application/json")
	if authed {
		c.authorize(r, true)
	} else {
		r.Header.Set("User-Agent", c.cfg.UserAgent)
	}
	resp, err := c.do(r)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if out != nil && resp.StatusCode != http.StatusNoContent {
		if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out); err != nil {
			return nil, fmt.Errorf("decoding %s: %w", path, err)
		}
	}
	return resp, nil
}

func (c *Client) getJSON(ctx context.Context, path string, out any) error {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url(path), nil)
	if err != nil {
		return err
	}
	c.authorize(r, false)
	resp, err := c.do(r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out)
}

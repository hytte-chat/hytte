// Package push sends Web Push notifications (RFC 8030) to the browsers
// that asked for them: the payload encrypted for the browser alone
// (RFC 8291, aes128gcm), the request signed with the site's VAPID key
// (RFC 8292). The push service in between (Google's, Mozilla's, Apple's,
// Microsoft's) sees only who it goes to, never what it says.
//
// Subscriptions belong to the session that made them: when the session
// ends (sign-out, expiry, "sign out everywhere", an admin), they go with it,
// so a stolen session can't keep listening after it was thrown out.
package push

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// WakeUp is hytte's push payload: which message arrived, nothing more.
// Every message is end-to-end encrypted, so the service worker fetches it,
// decrypts it with the device's keys and decides what to show (Phase 8).
type WakeUp struct {
	Channel int64 `json:"c"`
	ID      int   `json:"m"`
}

// Subscription is what the browser's PushManager.subscribe gave: where to
// send and the keys to encrypt for (base64url, as the browser gives them).
type Subscription struct {
	Endpoint string `json:"endpoint"`
	// ExpirationTime is what toJSON() gives along (null, or when the
	// browser lets it lapse); unused: a lapsed one answers 404 or 410.
	ExpirationTime *float64 `json:"expirationTime,omitempty"`
	Keys           struct {
		P256dh string `json:"p256dh"`
		Auth   string `json:"auth"`
	} `json:"keys"`
}

var (
	ErrBadSubscription = errors.New("push: not a subscription of a known push service")
	// ErrGone means the push service no longer knows the subscription
	// (404, 410): the browser dropped it, so it is deleted.
	ErrGone = errors.New("push: the subscription is gone")
)

// services are the push services browsers use. Only they get requests:
// the endpoint comes from the browser, and anything else would let a
// signed-in user make the server call any address (SSRF).
// A name with a leading dot stands for itself and its subdomains.
var services = []string{
	"fcm.googleapis.com",         // Chrome, Edge on Android, Brave, Vivaldi, …
	"android.googleapis.com",     // older Chrome subscriptions
	".push.services.mozilla.com", // Firefox
	".push.apple.com",            // Safari, iOS home-screen apps (web.push.apple.com)
	".notify.windows.com",        // Edge on Windows
}

// knownService reports whether host belongs to a push service.
func knownService(host string) bool {
	for _, s := range services {
		if host == strings.TrimPrefix(s, ".") || strings.HasPrefix(s, ".") && strings.HasSuffix(host, s) {
			return true
		}
	}
	return false
}

// Check returns s tidied, or ErrBadSubscription: an https endpoint of a
// known push service on its usual port, a P-256 key and a 16-byte secret.
func (s Subscription) Check() (Subscription, error) {
	s.Endpoint = strings.TrimSpace(s.Endpoint)
	u, err := url.Parse(s.Endpoint)
	if err != nil || len(s.Endpoint) > 1024 || u.Scheme != "https" || u.User != nil || u.Port() != "" || !knownService(strings.ToLower(u.Hostname())) {
		return s, ErrBadSubscription
	}
	pub, err := b64(s.Keys.P256dh)
	if err != nil {
		return s, ErrBadSubscription
	}
	if _, err := ecdh.P256().NewPublicKey(pub); err != nil {
		return s, ErrBadSubscription
	}
	if secret, err := b64(s.Keys.Auth); err != nil || len(secret) != 16 {
		return s, ErrBadSubscription
	}
	return s, nil
}

// b64 decodes base64url with or without padding, as browsers send it.
func b64(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
}

/* ---------- the site's key (VAPID) ---------- */

// Keys is the site's VAPID key pair: push services tie a subscription to
// its public key, so only this server can push to it.
type Keys struct {
	private *ecdsa.PrivateKey
}

// NewKeys makes a new key pair.
func NewKeys() (*Keys, error) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	return &Keys{k}, nil
}

// Marshal is the private key as stored: its 32 bytes, base64url.
func (k *Keys) Marshal() string {
	b, err := k.private.Bytes()
	if err != nil {
		panic(err) // a P-256 key always has them
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// ParseKeys reads what Marshal wrote.
func ParseKeys(s string) (*Keys, error) {
	d, err := b64(s)
	if err != nil {
		return nil, errors.New("push: bad key")
	}
	k, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), d)
	if err != nil {
		return nil, fmt.Errorf("push: bad key: %w", err)
	}
	return &Keys{k}, nil
}

// Public is the public key as the browser's applicationServerKey wants
// it: the uncompressed point, base64url.
func (k *Keys) Public() string {
	return base64.RawURLEncoding.EncodeToString(k.publicBytes())
}

func (k *Keys) publicBytes() []byte {
	b, err := k.private.PublicKey.Bytes()
	if err != nil {
		panic(err)
	}
	return b
}

// jwt is the VAPID token for the push service at aud (RFC 8292): ES256,
// valid for 12 hours. sub is how the service can reach the site's admin:
// its https address.
func (k *Keys) jwt(aud, sub string, now time.Time) (string, error) {
	enc := base64.RawURLEncoding
	head := enc.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`))
	claims, err := json.Marshal(map[string]any{"aud": aud, "exp": now.Add(12 * time.Hour).Unix(), "sub": sub})
	if err != nil {
		return "", err
	}
	signed := head + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signed))
	r, s, err := ecdsa.Sign(rand.Reader, k.private, sum[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return signed + "." + enc.EncodeToString(sig), nil
}

/* ---------- encryption (RFC 8291) ---------- */

// recordSize is the one record's size in the header; a notification is
// much smaller.
const recordSize = 4096

// MaxPayload is the most a payload may have: push services take 4096
// bytes of body, less the header (86) and the tag and delimiter (17).
const MaxPayload = 3993

// encrypt is payload for the browser of sub, as the body of the request.
func encrypt(sub Subscription, payload []byte) ([]byte, error) {
	if len(payload) > MaxPayload {
		return nil, errors.New("push: the message is too long")
	}
	uaRaw, err := b64(sub.Keys.P256dh)
	if err != nil {
		return nil, ErrBadSubscription
	}
	ua, err := ecdh.P256().NewPublicKey(uaRaw)
	if err != nil {
		return nil, ErrBadSubscription
	}
	secret, err := b64(sub.Keys.Auth)
	if err != nil || len(secret) != 16 {
		return nil, ErrBadSubscription
	}
	as, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	shared, err := as.ECDH(ua)
	if err != nil {
		return nil, err
	}
	asRaw := as.PublicKey().Bytes()
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	cek, nonce, err := derive(shared, secret, uaRaw, asRaw, salt)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	// One record, the last: the payload and its delimiter, 2.
	plain := append(append(make([]byte, 0, len(payload)+1), payload...), 2)
	var out bytes.Buffer
	out.Write(salt)
	binary.Write(&out, binary.BigEndian, uint32(recordSize))
	out.WriteByte(byte(len(asRaw)))
	out.Write(asRaw)
	out.Write(gcm.Seal(nil, nonce, plain, nil))
	return out.Bytes(), nil
}

// derive is RFC 8291's key schedule: the content key and the nonce from
// the shared secret, the browser's auth secret, both public keys and the
// salt. Sender and receiver compute the same.
func derive(shared, authSecret, uaPub, asPub, salt []byte) (cek, nonce []byte, err error) {
	prkKey, err := hkdf.Extract(sha256.New, shared, authSecret)
	if err != nil {
		return nil, nil, err
	}
	info := append(append([]byte("WebPush: info\x00"), uaPub...), asPub...)
	ikm, err := hkdf.Expand(sha256.New, prkKey, string(info), 32)
	if err != nil {
		return nil, nil, err
	}
	prk, err := hkdf.Extract(sha256.New, ikm, salt)
	if err != nil {
		return nil, nil, err
	}
	if cek, err = hkdf.Expand(sha256.New, prk, "Content-Encoding: aes128gcm\x00", 16); err != nil {
		return nil, nil, err
	}
	nonce, err = hkdf.Expand(sha256.New, prk, "Content-Encoding: nonce\x00", 12)
	return cek, nonce, err
}

/* ---------- sending ---------- */

// Sender sends notifications with the site's keys.
type Sender struct {
	Keys *Keys
	// Subject is the VAPID "sub": the site's https address, or a mailto:.
	Subject string
	Client  *http.Client // nil: one with a 10 s timeout that follows no redirect
	Now     func() time.Time
}

var defaultClient = &http.Client{
	Timeout:       10 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// Send pushes v (as JSON) to sub. ErrGone: the subscription is no more.
func (s *Sender) Send(ctx context.Context, sub Subscription, v any) error {
	sub, err := sub.Check()
	if err != nil {
		return err
	}
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	body, err := encrypt(sub, payload)
	if err != nil {
		return err
	}
	u, _ := url.Parse(sub.Endpoint)
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	token, err := s.Keys.jwt(u.Scheme+"://"+u.Host, s.Subject, now())
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.Endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("TTL", strconv.Itoa(24*60*60)) // a phone that is off gets it within a day
	req.Header.Set("Urgency", "high")
	req.Header.Set("Authorization", "vapid t="+token+", k="+s.Keys.Public())
	client := s.Client
	if client == nil {
		client = defaultClient
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
	switch {
	case res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusGone:
		return ErrGone
	case res.StatusCode < 200 || res.StatusCode > 299:
		return fmt.Errorf("push: %s answered %s", u.Host, res.Status)
	}
	return nil
}

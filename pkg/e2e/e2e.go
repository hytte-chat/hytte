// Package e2e implements hytte's end-to-end encryption protocol in pure Go,
// byte-for-byte compatible with the browser WebCrypto implementation in
// internal/server/static/js/e2e.js:
//
//   - Account KDF: Argon2id -> HKDF-SHA256 ("hytte/auth/v1", "hytte/wrap/v1")
//   - Identity keys: X25519 (PKCS#8 + raw 32B public) & Ed25519 (PKCS#8 + raw 32B public)
//   - Key bundle wrap/unwrap ("hytte/bundle/v1|<lower(username)>"), recovery keys, PRF wrap keys
//   - Self-sealed records ("S1:<keyId>:<b64>")
//   - Channel key generation & ECDH+HKDF+AES-256-GCM wrapping ("hytte/chkey/v1|...")
//   - E2: v3 (and v2 decrypt) signed AEAD message envelopes
//   - Reaction & poll HMAC-SHA256 tags and encrypted reaction emoji
//   - Random-key AES-256-GCM file encryption ("hytte/file/v1")
//   - 60-digit Signal-style iterated SHA-512 safety numbers
package e2e

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/hkdf"
)

const (
	EnvelopePrefix = "E2:"
	ivSize         = 12
	gcmTagSize     = 16
	keySize        = 32
)

var (
	ErrUnsafeKDF        = errors.New("unsafe password KDF parameters refused")
	ErrCiphertextShort  = errors.New("ciphertext too short")
	ErrBadBundle        = errors.New("invalid or unknown key bundle")
	ErrBadRecoveryKey   = errors.New("a recovery key has 52 letters and digits")
	ErrBadEnvelope      = errors.New("not a valid E2: encrypted message envelope")
	ErrSealedOtherKey   = errors.New("sealed for another identity key")
	ErrInvalidPublicKey = errors.New("invalid 32-byte public key")
)

// KDF describes Argon2id password derivation parameters.
type KDF struct {
	Alg string `json:"alg"`
	M   int    `json:"m"` // memory in KiB
	T   int    `json:"t"` // iterations
	P   int    `json:"p"` // parallelism
}

// DefaultKDF matches DEFAULT_KDF in e2e.js (Argon2id, 64 MiB, 3 passes).
var DefaultKDF = KDF{Alg: "argon2id", M: 65536, T: 3, P: 1}

// CheckKDF rejects parameters weaker than MIN_KDF (m=19456, t=2) or outside
// safe resource bounds, matching checkKDF in e2e.js.
func CheckKDF(k KDF) error {
	if k.Alg != "argon2id" || k.M < 19456 || k.M > 1048576 || k.T < 2 || k.T > 20 || k.P < 1 || k.P > 8 {
		return ErrUnsafeKDF
	}
	return nil
}

// ── Encoding & Symmetric Primitives ─────────────────────────────────────────

// B64 encodes bytes as standard base64 (matching btoa in e2e.js).
func B64(b []byte) string {
	return base64.StdEncoding.EncodeToString(b)
}

// UnB64 decodes standard base64 bytes.
func UnB64(s string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(s)
}

func randomBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return nil, err
	}
	return b, nil
}

// ChannelKeyCommit is a public commitment to one epoch's raw channel key
// (M-5). The rotating member publishes it with the epoch; recipients check
// every later share against it, so a member answering a key request first
// with a different key can't cut the newcomer off or read what they send.
func ChannelKeyCommit(raw []byte, channel int64, epoch int) (string, error) {
	b, err := HKDFBits(raw, fmt.Sprintf("hytte/chkey-commit/v1|%d|%d", channel, epoch), 32)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

// HKDFBits derives nBytes from ikm with SHA-256, empty salt, and info string.
func HKDFBits(ikm []byte, info string, nBytes int) ([]byte, error) {
	if nBytes <= 0 {
		nBytes = keySize
	}
	r := hkdf.New(sha256.New, ikm, nil, []byte(info))
	out := make([]byte, nBytes)
	if _, err := io.ReadFull(r, out); err != nil {
		return nil, err
	}
	return out, nil
}

// Seal encrypts plain with AES-256-GCM and optional aad, returning iv(12) || ct || tag(16).
func Seal(key, plain []byte, aad string) ([]byte, error) {
	iv, err := randomBytes(ivSize)
	if err != nil {
		return nil, err
	}
	return sealWithIV(key, iv, plain, aad)
}

func sealWithIV(key, iv, plain []byte, aad string) ([]byte, error) {
	if len(key) != keySize {
		return nil, fmt.Errorf("invalid AES-256 key length %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	var aadBytes []byte
	if aad != "" {
		aadBytes = []byte(aad)
	}
	out := make([]byte, ivSize, ivSize+len(plain)+gcmTagSize)
	copy(out, iv)
	return gcm.Seal(out, iv, plain, aadBytes), nil
}

// Open decrypts iv(12) || ct || tag(16) with AES-256-GCM and optional aad.
func Open(key, data []byte, aad string) ([]byte, error) {
	if len(data) < ivSize+gcmTagSize {
		return nil, ErrCiphertextShort
	}
	if len(key) != keySize {
		return nil, fmt.Errorf("invalid AES-256 key length %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	var aadBytes []byte
	if aad != "" {
		aadBytes = []byte(aad)
	}
	plain, err := gcm.Open(nil, data[:ivSize], data[ivSize:], aadBytes)
	if err != nil {
		return nil, err
	}
	if plain == nil {
		plain = []byte{}
	}
	return plain, nil
}

// ── Accounts & Identity Keys ────────────────────────────────────────────────

// DerivedAccount holds the base64 auth secret and 32-byte wrap key derived from a password.
type DerivedAccount struct {
	Auth    string
	WrapKey []byte
}

// NewSalt returns 16 random bytes encoded in base64.
func NewSalt() (string, error) {
	b, err := randomBytes(16)
	if err != nil {
		return "", err
	}
	return B64(b), nil
}

// DeriveAccount derives the server login secret (Auth) and local bundle
// wrapping key (WrapKey) from password, saltB64, and kdf.
func DeriveAccount(password, saltB64 string, kdf KDF) (DerivedAccount, error) {
	if err := CheckKDF(kdf); err != nil {
		return DerivedAccount{}, err
	}
	salt, err := UnB64(saltB64)
	if err != nil {
		return DerivedAccount{}, fmt.Errorf("decoding salt: %w", err)
	}
	master := argon2.IDKey([]byte(password), salt, uint32(kdf.T), uint32(kdf.M), uint8(kdf.P), keySize)
	authBytes, err := HKDFBits(master, "hytte/auth/v1", keySize)
	if err != nil {
		return DerivedAccount{}, err
	}
	wrapKey, err := HKDFBits(master, "hytte/wrap/v1", keySize)
	if err != nil {
		return DerivedAccount{}, err
	}
	return DerivedAccount{
		Auth:    B64(authBytes),
		WrapKey: wrapKey,
	}, nil
}

// PrivateBundle holds PKCS#8 DER-encoded X25519 and Ed25519 private keys,
// matching WebCrypto's `subtle.exportKey("pkcs8", ...)` format in e2e.js.
type PrivateBundle struct {
	DH   []byte
	Sign []byte
}

// Identity holds a parsed, ready-to-use X25519 + Ed25519 keypair along with its
// PKCS#8 private bytes and base64 32-byte raw public keys.
type Identity struct {
	KeyID   int64 // server-assigned identity_keys.id (0 until registered/loaded)
	DH      *ecdh.PrivateKey
	Sign    ed25519.PrivateKey
	Priv    PrivateBundle
	PubDH   string // base64 raw 32-byte X25519 public key
	PubSign string // base64 raw 32-byte Ed25519 public key
}

// GenerateIdentity creates a fresh X25519 + Ed25519 identity keypair.
func GenerateIdentity() (*Identity, error) {
	dhPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	signPub, signPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	dhPKCS8, err := x509.MarshalPKCS8PrivateKey(dhPriv)
	if err != nil {
		return nil, err
	}
	signPKCS8, err := x509.MarshalPKCS8PrivateKey(signPriv)
	if err != nil {
		return nil, err
	}
	return &Identity{
		DH:      dhPriv,
		Sign:    signPriv,
		Priv:    PrivateBundle{DH: dhPKCS8, Sign: signPKCS8},
		PubDH:   B64(dhPriv.PublicKey().Bytes()),
		PubSign: B64(signPub),
	}, nil
}

// ImportIdentity parses PKCS#8 DER-encoded X25519 and Ed25519 private keys
// (produced either by Go or by WebCrypto in browsers).
func ImportIdentity(priv PrivateBundle) (*Identity, error) {
	dhAny, err := x509.ParsePKCS8PrivateKey(priv.DH)
	if err != nil {
		return nil, fmt.Errorf("parsing X25519 PKCS#8 key: %w", err)
	}
	dhKey, ok := dhAny.(*ecdh.PrivateKey)
	if !ok || dhKey.Curve() != ecdh.X25519() {
		return nil, errors.New("key is not an X25519 private key")
	}
	signAny, err := x509.ParsePKCS8PrivateKey(priv.Sign)
	if err != nil {
		return nil, fmt.Errorf("parsing Ed25519 PKCS#8 key: %w", err)
	}
	signKey, ok := signAny.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("key is not an Ed25519 private key")
	}
	signPub := signKey.Public().(ed25519.PublicKey)
	return &Identity{
		DH:      dhKey,
		Sign:    signKey,
		Priv:    PrivateBundle{DH: bytes.Clone(priv.DH), Sign: bytes.Clone(priv.Sign)},
		PubDH:   B64(dhKey.PublicKey().Bytes()),
		PubSign: B64(signPub),
	}, nil
}

func bundleAAD(username string) string {
	return "hytte/bundle/v1|" + strings.ToLower(username)
}

type innerBundleJSON struct {
	V    int    `json:"v"`
	DH   string `json:"dh"`
	Sign string `json:"sign"`
}

type outerBundleJSON struct {
	V    int    `json:"v"`
	Data string `json:"data"`
}

// WrapBundle seals priv under wrapKey bound to username, returning the JSON
// bundle string stored in users.key_bundle / users.recovery_bundle.
func WrapBundle(wrapKey []byte, priv PrivateBundle, username string) (string, error) {
	inner, err := json.Marshal(innerBundleJSON{
		V:    1,
		DH:   B64(priv.DH),
		Sign: B64(priv.Sign),
	})
	if err != nil {
		return "", err
	}
	sealed, err := Seal(wrapKey, inner, bundleAAD(username))
	if err != nil {
		return "", err
	}
	outer, err := json.Marshal(outerBundleJSON{
		V:    1,
		Data: B64(sealed),
	})
	if err != nil {
		return "", err
	}
	return string(outer), nil
}

// UnwrapBundle opens a wrapped key_bundle / recovery_bundle for username.
func UnwrapBundle(wrapKey []byte, bundle, username string) (PrivateBundle, error) {
	var outer outerBundleJSON
	if err := json.Unmarshal([]byte(bundle), &outer); err != nil || outer.V != 1 || outer.Data == "" {
		return PrivateBundle{}, ErrBadBundle
	}
	ct, err := UnB64(outer.Data)
	if err != nil {
		return PrivateBundle{}, ErrBadBundle
	}
	plain, err := Open(wrapKey, ct, bundleAAD(username))
	if err != nil {
		return PrivateBundle{}, err
	}
	var inner innerBundleJSON
	if err := json.Unmarshal(plain, &inner); err != nil || inner.V != 1 {
		return PrivateBundle{}, ErrBadBundle
	}
	dhDER, err := UnB64(inner.DH)
	if err != nil {
		return PrivateBundle{}, ErrBadBundle
	}
	signDER, err := UnB64(inner.Sign)
	if err != nil {
		return PrivateBundle{}, ErrBadBundle
	}
	return PrivateBundle{DH: dhDER, Sign: signDER}, nil
}

// RegistrationPayload matches the JSON object sent to /auth/register,
// /auth/setup, and /auth/change-password.
type RegistrationPayload struct {
	Salt    string `json:"salt"`
	KDF     KDF    `json:"kdf"`
	Auth    string `json:"auth"`
	Bundle  string `json:"bundle"`
	PubDH   string `json:"pubDH"`
	PubSign string `json:"pubSign"`
}

// AccountFor builds a RegistrationPayload for username and password from id.
func AccountFor(username, password string, id *Identity, kdf *KDF) (RegistrationPayload, error) {
	params := DefaultKDF
	if kdf != nil {
		params = *kdf
	}
	salt, err := NewSalt()
	if err != nil {
		return RegistrationPayload{}, err
	}
	acc, err := DeriveAccount(password, salt, params)
	if err != nil {
		return RegistrationPayload{}, err
	}
	bundle, err := WrapBundle(acc.WrapKey, id.Priv, username)
	if err != nil {
		return RegistrationPayload{}, err
	}
	return RegistrationPayload{
		Salt:    salt,
		KDF:     params,
		Auth:    acc.Auth,
		Bundle:  bundle,
		PubDH:   id.PubDH,
		PubSign: id.PubSign,
	}, nil
}

// SignSetupPoP signs the proof-of-possession token used during recovery-key
// account setup ("hytte/setup-pop/v1|<token>").
func SignSetupPoP(signPriv ed25519.PrivateKey, token string) string {
	sig := ed25519.Sign(signPriv, []byte("hytte/setup-pop/v1|"+token))
	return B64(sig)
}

// ── Recovery Key & PRF Wrap Key ─────────────────────────────────────────────

const b32Alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"

// NewRecoveryKey generates a 52-character base32 recovery key grouped by 4s.
func NewRecoveryKey() (string, error) {
	raw, err := randomBytes(32)
	if err != nil {
		return "", err
	}
	return formatRecoveryKey(raw), nil
}

func formatRecoveryKey(raw []byte) string {
	var bits uint
	var val uint32
	var chars []byte
	for _, b := range raw {
		val = (val << 8) | uint32(b)
		bits += 8
		for bits >= 5 {
			chars = append(chars, b32Alphabet[(val>>(bits-5))&31])
			bits -= 5
		}
	}
	if bits > 0 {
		chars = append(chars, b32Alphabet[(val<<(5-bits))&31])
	}
	var groups []string
	for i := 0; i < len(chars); i += 4 {
		end := i + 4
		if end > len(chars) {
			end = len(chars)
		}
		groups = append(groups, string(chars[i:end]))
	}
	return strings.Join(groups, "-")
}

// ParseRecoveryKey decodes a 52-character base32 recovery key into 32 bytes.
func ParseRecoveryKey(s string) ([]byte, error) {
	var clean []byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		if (c >= 'A' && c <= 'Z') || (c >= '2' && c <= '7') {
			clean = append(clean, c)
		}
	}
	if len(clean) != 52 {
		return nil, ErrBadRecoveryKey
	}
	var bits uint
	var val uint32
	out := make([]byte, 0, 33)
	for _, c := range clean {
		idx := strings.IndexByte(b32Alphabet, c)
		if idx < 0 {
			return nil, ErrBadRecoveryKey
		}
		val = (val << 5) | uint32(idx)
		bits += 5
		if bits >= 8 {
			out = append(out, byte((val>>(bits-8))&0xff))
			bits -= 8
		}
	}
	if len(out) < 32 {
		return nil, ErrBadRecoveryKey
	}
	return out[:32], nil
}

// RecoveryWrapKey derives the 32-byte AES-256-GCM wrap key from a recovery key string.
func RecoveryWrapKey(recoveryKey string) ([]byte, error) {
	raw, err := ParseRecoveryKey(recoveryKey)
	if err != nil {
		return nil, err
	}
	return HKDFBits(raw, "hytte/recovery/v1", keySize)
}

// PRFWrapKey derives the 32-byte AES-256-GCM wrap key from a WebAuthn PRF output.
func PRFWrapKey(prfOutput []byte) ([]byte, error) {
	if len(prfOutput) < 32 {
		return nil, errors.New("PRF output too short")
	}
	return HKDFBits(prfOutput, "hytte/prf/v1", keySize)
}

// ── Channel Keys & Self-Sealed Data ─────────────────────────────────────────

// ChannelKey holds a 32-byte symmetric conversation key and its derived
// reaction/poll HMAC key.
type ChannelKey struct {
	Raw      []byte
	ReactKey []byte
}

// NewChannelKey generates a random 32-byte raw channel key.
func NewChannelKey() ([]byte, error) {
	return randomBytes(keySize)
}

// DeriveChannelKey prepares a ChannelKey from its 32-byte raw secret.
func DeriveChannelKey(raw []byte) (*ChannelKey, error) {
	if len(raw) != keySize {
		return nil, fmt.Errorf("invalid channel key length %d", len(raw))
	}
	rk, err := HKDFBits(raw, "hytte/react/v1", keySize)
	if err != nil {
		return nil, err
	}
	return &ChannelKey{
		Raw:      bytes.Clone(raw),
		ReactKey: rk,
	}, nil
}

// WrapContext binds a wrapped channel key to its conversation, epoch, and
// sender/recipient identity key IDs.
type WrapContext struct {
	Channel   int64
	Epoch     int
	Sender    int64
	Recipient int64
}

func wrapInfo(ctx WrapContext) string {
	return fmt.Sprintf("hytte/chkey/v1|%d|%d|%d|%d", ctx.Channel, ctx.Epoch, ctx.Sender, ctx.Recipient)
}

func sharedKey(myDH *ecdh.PrivateKey, peerPubB64, info string) ([]byte, error) {
	rawPub, err := UnB64(peerPubB64)
	if err != nil || len(rawPub) != keySize {
		return nil, ErrInvalidPublicKey
	}
	peerPub, err := ecdh.X25519().NewPublicKey(rawPub)
	if err != nil {
		return nil, ErrInvalidPublicKey
	}
	shared, err := myDH.ECDH(peerPub)
	if err != nil {
		return nil, err
	}
	return HKDFBits(shared, info, keySize)
}

// WrapChannelKey encrypts raw (32 bytes) for recipientPubDH using X25519 + HKDF + AES-GCM.
func WrapChannelKey(myDH *ecdh.PrivateKey, recipientPubDH string, raw []byte, ctx WrapContext) (string, error) {
	if len(raw) != keySize {
		return "", fmt.Errorf("invalid channel key length %d", len(raw))
	}
	info := wrapInfo(ctx)
	k, err := sharedKey(myDH, recipientPubDH, info)
	if err != nil {
		return "", err
	}
	sealed, err := Seal(k, raw, info)
	if err != nil {
		return "", err
	}
	return B64(sealed), nil
}

// UnwrapChannelKey decrypts a base64 wrapped channel key from senderPubDH.
func UnwrapChannelKey(myDH *ecdh.PrivateKey, senderPubDH, wrapped string, ctx WrapContext) ([]byte, error) {
	info := wrapInfo(ctx)
	k, err := sharedKey(myDH, senderPubDH, info)
	if err != nil {
		return nil, err
	}
	ct, err := UnB64(wrapped)
	if err != nil {
		return nil, err
	}
	raw, err := Open(k, ct, info)
	if err != nil {
		return nil, err
	}
	if len(raw) != keySize {
		return nil, fmt.Errorf("unwrapped channel key has length %d", len(raw))
	}
	return raw, nil
}

// SelfKey derives an identity-bound 32-byte AES-256-GCM key for purpose.
func SelfKey(myDH *ecdh.PrivateKey, myPubDH string, keyID int64, purpose string) ([]byte, error) {
	return sharedKey(myDH, myPubDH, fmt.Sprintf("hytte/self/v1|%s|%d", purpose, keyID))
}

// SealForSelf encrypts text into an "S1:<keyID>:<b64>" string readable only by keyID.
func SealForSelf(myDH *ecdh.PrivateKey, myPubDH string, keyID int64, purpose, text string) (string, error) {
	k, err := SelfKey(myDH, myPubDH, keyID, purpose)
	if err != nil {
		return "", err
	}
	ct, err := Seal(k, []byte(text), purpose)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("S1:%d:%s", keyID, B64(ct)), nil
}

// OpenForSelf decrypts an "S1:<keyID>:<b64>" string sealed by keyID.
func OpenForSelf(myDH *ecdh.PrivateKey, myPubDH string, keyID int64, purpose, sealed string) (string, error) {
	if !strings.HasPrefix(sealed, "S1:") {
		return "", ErrSealedOtherKey
	}
	rest := sealed[3:]
	idStr, b64Data, ok := strings.Cut(rest, ":")
	if !ok || b64Data == "" {
		return "", ErrSealedOtherKey
	}
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || id != keyID {
		return "", ErrSealedOtherKey
	}
	k, err := SelfKey(myDH, myPubDH, keyID, purpose)
	if err != nil {
		return "", err
	}
	ct, err := UnB64(b64Data)
	if err != nil {
		return "", err
	}
	plain, err := Open(k, ct, purpose)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// ── Messages (E2: v3 & v2 Envelopes) ────────────────────────────────────────

// Attachment describes an encrypted uploaded file embedded in a message
// payload, in the browser's compact wire form ({u, k, n, m, s} in app.js).
type Attachment struct {
	URL  string `json:"u"` // "/uploads/<32 hex>"
	Key  string `json:"k"` // base64 AES-256-GCM file key
	Name string `json:"n"`
	Type string `json:"m"` // MIME type
	Size int64  `json:"s"` // plaintext size in bytes
	// Voice marks a recorded voice message (1.3).
	Voice *VoiceMeta `json:"voice,omitempty"`
}

// VoiceMeta describes a voice message: D is its length in seconds, W a
// base64 waveform (64 loudness bytes) for display.
type VoiceMeta struct {
	D float64 `json:"d"`
	W string  `json:"w,omitempty"`
}

// Quote is a quote-reply's reference to an earlier message (1.3): its ID,
// author and send time, with a short excerpt as the quoter saw it. Show the
// real message when it can be loaded from the same conversation.
type Quote struct {
	ID int    `json:"id"`
	A  string `json:"a"`
	TS int64  `json:"ts,omitempty"`
	X  string `json:"x,omitempty"`
}

// Forward is a forwarded message (1.3): its author, text and time, where it
// came from, and the forwarder's comment. Text ("t") holds a readable
// fallback for older clients.
type Forward struct {
	A    string `json:"a"`
	T    string `json:"t"`
	TS   int64  `json:"ts,omitempty"`
	From string `json:"from,omitempty"`
	C    string `json:"c,omitempty"`
}

// PollOption is one choice inside an encrypted poll payload.
type PollOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// PollPayload is the decrypted poll definition inside a message payload.
type PollPayload struct {
	Question  string       `json:"question"`
	Options   []PollOption `json:"options"`
	Multi     bool         `json:"multi"`
	Anonymous bool         `json:"anonymous"`
	ClosesAt  int64        `json:"closesAt"`
}

// MessagePayload is the standard JSON payload encrypted inside an E2: envelope.
type MessagePayload struct {
	Text        string                `json:"t"`
	Attachments []Attachment          `json:"a"`
	Previews    []json.RawMessage     `json:"p,omitempty"`
	Images      map[string]Attachment `json:"i,omitempty"`
	Poll        *PollPayload          `json:"poll,omitempty"`
	UI          *UI                   `json:"ui,omitempty"`
	Quote       *Quote                `json:"q,omitempty"`
	Forward     *Forward              `json:"f,omitempty"`
}

// Envelope is the parsed metadata of an "E2:<base64>" wire message.
type Envelope struct {
	V   int    `json:"v"`
	E   int    `json:"e"`
	K   int64  `json:"k"`
	U   string `json:"u,omitempty"`
	Q   int    `json:"q,omitempty"`
	IV  string `json:"iv"`
	CT  string `json:"ct"`
	Sig string `json:"sig"`
}

func msgAADv1(channel int64, epoch, parent int, senderKey int64) string {
	return fmt.Sprintf("hytte/msg/v1|%d|%d|%d|%d", channel, epoch, parent, senderKey)
}

func msgAADv2(channel int64, epoch, parent int, senderKey int64, uuid string, seq int) string {
	return fmt.Sprintf("hytte/msg/v2|%d|%d|%d|%d|%s|%d", channel, epoch, parent, senderKey, uuid, seq)
}

func signedMessageInput(aad string, iv, ct []byte) []byte {
	out := make([]byte, 0, len(aad)+1+len(iv)+len(ct))
	out = append(out, aad...)
	out = append(out, 0)
	out = append(out, iv...)
	out = append(out, ct...)
	return out
}

// NewUUID generates a random v4-formatted UUID string.
func NewUUID() (string, error) {
	b, err := randomBytes(16)
	if err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%s-%s-%s-%s-%s",
		hex.EncodeToString(b[0:4]),
		hex.EncodeToString(b[4:6]),
		hex.EncodeToString(b[6:8]),
		hex.EncodeToString(b[8:10]),
		hex.EncodeToString(b[10:16])), nil
}

// EncryptParams configures E2: v3 message encryption.
type EncryptParams struct {
	Key       *ChannelKey
	SignKey   ed25519.PrivateKey
	Channel   int64
	Epoch     int
	Parent    int
	SenderKey int64
	Payload   any    // MessagePayload or any JSON-serializable map/struct
	UUID      string // optional (generated if empty; preserved across edits)
	Seq       int    // 0 for new message, incremented on each edit
}

// EncryptMessage encrypts and signs Payload into an "E2:..." v3 envelope string.
func EncryptMessage(p EncryptParams) (string, error) {
	if p.Key == nil || len(p.Key.Raw) != keySize {
		return "", errors.New("missing channel key")
	}
	if len(p.SignKey) != ed25519.PrivateKeySize {
		return "", errors.New("missing Ed25519 signing key")
	}
	uuid := p.UUID
	if uuid == "" {
		var err error
		uuid, err = NewUUID()
		if err != nil {
			return "", err
		}
	}
	seq := p.Seq
	if seq < 0 {
		seq = 0
	}
	plain, err := json.Marshal(p.Payload)
	if err != nil {
		return "", err
	}
	iv, err := randomBytes(ivSize)
	if err != nil {
		return "", err
	}
	aad := msgAADv2(p.Channel, p.Epoch, p.Parent, p.SenderKey, uuid, seq)
	sealed, err := sealWithIV(p.Key.Raw, iv, plain, aad)
	if err != nil {
		return "", err
	}
	ct := sealed[ivSize:]
	sig := ed25519.Sign(p.SignKey, signedMessageInput(aad, iv, ct))

	// Serialize with deterministic field order matching e2e.js.
	type v3Env struct {
		V   int    `json:"v"`
		E   int    `json:"e"`
		K   int64  `json:"k"`
		U   string `json:"u"`
		Q   int    `json:"q"`
		IV  string `json:"iv"`
		CT  string `json:"ct"`
		Sig string `json:"sig"`
	}
	envJSON, err := json.Marshal(v3Env{
		V:   3,
		E:   p.Epoch,
		K:   p.SenderKey,
		U:   uuid,
		Q:   seq,
		IV:  B64(iv),
		CT:  B64(ct),
		Sig: B64(sig),
	})
	if err != nil {
		return "", err
	}
	return EnvelopePrefix + B64(envJSON), nil
}

// ParseEnvelope parses and validates the outer JSON structure of an "E2:..." string.
func ParseEnvelope(content string) (*Envelope, error) {
	if !strings.HasPrefix(content, EnvelopePrefix) {
		return nil, ErrBadEnvelope
	}
	raw, err := UnB64(content[len(EnvelopePrefix):])
	if err != nil {
		return nil, ErrBadEnvelope
	}
	// Reject non-integer "q" or malformed fields strictly like e2e.js.
	var env Envelope
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&env); err != nil {
		return nil, ErrBadEnvelope
	}
	if (env.V != 2 && env.V != 3) || env.E < 1 || env.K < 1 || env.IV == "" || env.CT == "" || env.Sig == "" {
		return nil, ErrBadEnvelope
	}
	if env.V == 3 && (env.U == "" || len(env.U) > 64 || env.Q < 0) {
		return nil, ErrBadEnvelope
	}
	return &env, nil
}

// DecryptParams configures E2: v2/v3 message decryption and signature checking.
type DecryptParams struct {
	Content string
	Key     *ChannelKey
	Channel int64
	Parent  int
	SignPub string // base64 raw 32-byte Ed25519 public key of envelope sender ("" if unknown)
}

// DecryptedMessage holds the verified plaintext payload and envelope metadata.
type DecryptedMessage struct {
	Payload   MessagePayload
	RawJSON   json.RawMessage
	Verified  bool
	UUID      string
	Seq       int
	Epoch     int
	SenderKey int64
}

// DecryptMessage opens an E2: v2 or v3 envelope and verifies its Ed25519 signature.
func DecryptMessage(p DecryptParams) (*DecryptedMessage, error) {
	if p.Key == nil || len(p.Key.Raw) != keySize {
		return nil, errors.New("missing channel key")
	}
	env, err := ParseEnvelope(p.Content)
	if err != nil {
		return nil, err
	}
	var aad string
	if env.V == 3 {
		aad = msgAADv2(p.Channel, env.E, p.Parent, env.K, env.U, env.Q)
	} else {
		aad = msgAADv1(p.Channel, env.E, p.Parent, env.K)
	}
	iv, err := UnB64(env.IV)
	if err != nil || len(iv) != ivSize {
		return nil, ErrBadEnvelope
	}
	ct, err := UnB64(env.CT)
	if err != nil || len(ct) < gcmTagSize {
		return nil, ErrBadEnvelope
	}
	combined := make([]byte, ivSize+len(ct))
	copy(combined[:ivSize], iv)
	copy(combined[ivSize:], ct)

	plain, err := Open(p.Key.Raw, combined, aad)
	if err != nil {
		return nil, err
	}
	var mp MessagePayload
	if err := json.Unmarshal(plain, &mp); err != nil {
		return nil, err
	}
	if mp.Attachments == nil {
		mp.Attachments = []Attachment{}
	}

	verified := false
	if p.SignPub != "" {
		pubBytes, err1 := UnB64(p.SignPub)
		sigBytes, err2 := UnB64(env.Sig)
		if err1 == nil && err2 == nil && len(pubBytes) == ed25519.PublicKeySize && len(sigBytes) == ed25519.SignatureSize {
			verified = ed25519.Verify(ed25519.PublicKey(pubBytes), signedMessageInput(aad, iv, ct), sigBytes)
		}
	}

	return &DecryptedMessage{
		Payload:   mp,
		RawJSON:   json.RawMessage(bytes.Clone(plain)),
		Verified:  verified,
		UUID:      env.U,
		Seq:       env.Q,
		Epoch:     env.E,
		SenderKey: env.K,
	}, nil
}

// ── Reactions & Polls ───────────────────────────────────────────────────────

// ReactionTag computes the 16-byte base64 HMAC tag grouping identical emoji on msgID.
func ReactionTag(key *ChannelKey, msgID int, emoji string) (string, error) {
	if key == nil || len(key.ReactKey) != keySize {
		return "", errors.New("missing channel reaction key")
	}
	mac := hmac.New(sha256.New, key.ReactKey)
	fmt.Fprintf(mac, "hytte/react/v1|%d|%s", msgID, emoji)
	return B64(mac.Sum(nil)[:16]), nil
}

// PollTag computes the 16-byte base64 HMAC vote tag for optionID on poll msgID.
func PollTag(key *ChannelKey, msgID int, optionID string) (string, error) {
	if key == nil || len(key.ReactKey) != keySize {
		return "", errors.New("missing channel reaction key")
	}
	mac := hmac.New(sha256.New, key.ReactKey)
	fmt.Fprintf(mac, "hytte/poll/v1|%d|%s", msgID, optionID)
	return B64(mac.Sum(nil)[:16]), nil
}

// EncryptReaction encrypts an emoji string bound to msgID.
func EncryptReaction(key *ChannelKey, msgID int, emoji string) (string, error) {
	if key == nil || len(key.Raw) != keySize {
		return "", errors.New("missing channel key")
	}
	ct, err := Seal(key.Raw, []byte(emoji), fmt.Sprintf("hytte/react/v1|%d", msgID))
	if err != nil {
		return "", err
	}
	return B64(ct), nil
}

// DecryptReaction opens an encrypted reaction emoji bound to msgID.
func DecryptReaction(key *ChannelKey, msgID int, enc string) (string, error) {
	if key == nil || len(key.Raw) != keySize {
		return "", errors.New("missing channel key")
	}
	ct, err := UnB64(enc)
	if err != nil {
		return "", err
	}
	plain, err := Open(key.Raw, ct, fmt.Sprintf("hytte/react/v1|%d", msgID))
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// ── Encrypted Files ─────────────────────────────────────────────────────────

// EncryptFile encrypts raw file bytes under a fresh random 32-byte AES-256-GCM
// key (AAD "hytte/file/v1"), returning the base64 key and iv||ciphertext.
func EncryptFile(plain []byte) (keyB64 string, ciphertext []byte, err error) {
	rawKey, err := randomBytes(keySize)
	if err != nil {
		return "", nil, err
	}
	ct, err := Seal(rawKey, plain, "hytte/file/v1")
	if err != nil {
		return "", nil, err
	}
	return B64(rawKey), ct, nil
}

// DecryptFile decrypts an uploaded file encrypted with EncryptFile / e2e.js encryptFile.
func DecryptFile(keyB64 string, ciphertext []byte) ([]byte, error) {
	rawKey, err := UnB64(keyB64)
	if err != nil || len(rawKey) != keySize {
		return nil, errors.New("invalid file key")
	}
	return Open(rawKey, ciphertext, "hytte/file/v1")
}

// ── Safety Numbers ──────────────────────────────────────────────────────────

// PeerIdentity identifies one party in a 60-digit safety number comparison.
type PeerIdentity struct {
	Name string
	DH   string // base64 raw 32-byte X25519 public key
	Sign string // base64 raw 32-byte Ed25519 public key
}

// Fingerprint computes the 30-digit Signal-style iterated SHA-512 fingerprint
// for one user's identity (5200 iterations, matching fingerprint in e2e.js).
func Fingerprint(username, pubDH, pubSign string) (string, error) {
	dhBytes, err := UnB64(pubDH)
	if err != nil || len(dhBytes) != keySize {
		return "", ErrInvalidPublicKey
	}
	signBytes, err := UnB64(pubSign)
	if err != nil || len(signBytes) != keySize {
		return "", ErrInvalidPublicKey
	}
	prefix := "hytte/safety/v1|" + strings.ToLower(username) + "|"
	keys := make([]byte, 0, len(prefix)+64)
	keys = append(keys, prefix...)
	keys = append(keys, dhBytes...)
	keys = append(keys, signBytes...)

	var h []byte
	buf := make([]byte, 0, sha512.Size+len(keys))
	for i := 0; i < 5200; i++ {
		buf = buf[:0]
		buf = append(buf, h...)
		buf = append(buf, keys...)
		sum := sha512.Sum512(buf)
		h = sum[:]
	}

	var out strings.Builder
	out.Grow(30)
	for c := 0; c < 6; c++ {
		var n uint64
		for j := 0; j < 5; j++ {
			n = n*256 + uint64(h[c*5+j])
		}
		fmt.Fprintf(&out, "%05d", n%100000)
	}
	return out.String(), nil
}

// SafetyNumber computes the 60-digit safety number (12 groups of 5 digits)
// between a and b, yielding the exact same string on both sides.
func SafetyNumber(a, b PeerIdentity) (string, error) {
	pair := []PeerIdentity{a, b}
	sort.Slice(pair, func(i, j int) bool {
		return strings.ToLower(pair[i].Name) < strings.ToLower(pair[j].Name)
	})
	f0, err := Fingerprint(pair[0].Name, pair[0].DH, pair[0].Sign)
	if err != nil {
		return "", err
	}
	f1, err := Fingerprint(pair[1].Name, pair[1].DH, pair[1].Sign)
	if err != nil {
		return "", err
	}
	digits := f0 + f1
	groups := make([]string, 0, 12)
	for i := 0; i < len(digits); i += 5 {
		groups = append(groups, digits[i:i+5])
	}
	return strings.Join(groups, " "), nil
}

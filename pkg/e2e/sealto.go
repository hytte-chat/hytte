package e2e

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Sealed notes (1.3): a short message for one identity, signed by its
// sender, that the server relays but can neither read nor forge. Bot slash
// commands, button clicks and ephemeral bot replies use them.
//
//	"T1:" recipientKeyID ":" base64(ephemeralPub(32) || iv(12) || ct || tag)
//
// The AES-GCM key comes from X25519(ephemeral, recipient) through HKDF
// with info "hytte/sealto/v1|<context>|<recipientKeyID>|<b64 ephemeralPub>",
// which is also the AAD. The plaintext is JSON {"k": senderKeyID, "b":
// body, "s": signature}, the Ed25519 signature over
// "hytte/sealto-sig/v1|<context>|<recipientKeyID>|<senderKeyID>|<body>":
// it binds the note to its purpose and its recipient, so a recipient can't
// pass a note on to someone else as if it had been meant for them.

// Sealed note contexts.
const (
	SealBotCommand     = "bot-command"
	SealBotInteraction = "bot-interaction"
	SealBotEphemeral   = "bot-ephemeral"
)

// MaxSealedNote caps a sealed note on the wire.
const MaxSealedNote = 64 << 10

var (
	ErrBadSealed      = errors.New("not a valid sealed note")
	ErrSealedUnsigned = errors.New("sealed note signature doesn't verify")
)

// SealedNote is an opened note. Body is trusted only after Verify.
type SealedNote struct {
	SenderKey int64
	Body      string
	sig       []byte
	context   string
	recipient int64
}

type sealedPlain struct {
	K int64  `json:"k"`
	B string `json:"b"`
	S string `json:"s"`
}

func sealInfo(context string, recipientKeyID int64, ephPub string) string {
	return fmt.Sprintf("hytte/sealto/v1|%s|%d|%s", context, recipientKeyID, ephPub)
}

func sealSigInput(context string, recipientKeyID, senderKeyID int64, body string) []byte {
	return fmt.Appendf(nil, "hytte/sealto-sig/v1|%s|%d|%d|%s", context, recipientKeyID, senderKeyID, body)
}

// SealTo signs body as sender and encrypts it for the identity
// recipientKeyID with X25519 public key recipientPubDH.
func SealTo(sender *Identity, recipientPubDH string, recipientKeyID int64, context, body string) (string, error) {
	if sender == nil || sender.KeyID <= 0 || recipientKeyID <= 0 {
		return "", ErrBadSealed
	}
	eph, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	ephPub := B64(eph.PublicKey().Bytes())
	info := sealInfo(context, recipientKeyID, ephPub)
	k, err := sharedKey(eph, recipientPubDH, info)
	if err != nil {
		return "", err
	}
	sig := ed25519.Sign(sender.Sign, sealSigInput(context, recipientKeyID, sender.KeyID, body))
	plain, err := json.Marshal(sealedPlain{K: sender.KeyID, B: body, S: B64(sig)})
	if err != nil {
		return "", err
	}
	ct, err := Seal(k, plain, info)
	if err != nil {
		return "", err
	}
	out := "T1:" + strconv.FormatInt(recipientKeyID, 10) + ":" + B64(append(eph.PublicKey().Bytes(), ct...))
	if len(out) > MaxSealedNote {
		return "", ErrBadSealed
	}
	return out, nil
}

// OpenSealed decrypts a note sealed for the identity myKeyID. Check
// Verify with the sender's (pinned) signing key before trusting Body.
func OpenSealed(myDH *ecdh.PrivateKey, myKeyID int64, context, sealed string) (*SealedNote, error) {
	if len(sealed) > MaxSealedNote || !strings.HasPrefix(sealed, "T1:") {
		return nil, ErrBadSealed
	}
	idStr, data, ok := strings.Cut(sealed[3:], ":")
	if !ok {
		return nil, ErrBadSealed
	}
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || id != myKeyID {
		return nil, ErrSealedOtherKey
	}
	raw, err := UnB64(data)
	if err != nil || len(raw) < keySize+ivSize+gcmTagSize {
		return nil, ErrBadSealed
	}
	ephPub := B64(raw[:keySize])
	info := sealInfo(context, myKeyID, ephPub)
	k, err := sharedKey(myDH, ephPub, info)
	if err != nil {
		return nil, err
	}
	plain, err := Open(k, raw[keySize:], info)
	if err != nil {
		return nil, ErrBadSealed
	}
	var p sealedPlain
	if json.Unmarshal(plain, &p) != nil || p.K <= 0 {
		return nil, ErrBadSealed
	}
	sig, err := UnB64(p.S)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return nil, ErrBadSealed
	}
	return &SealedNote{SenderKey: p.K, Body: p.B, sig: sig, context: context, recipient: myKeyID}, nil
}

// Verify reports whether the note was signed by signPub (base64 raw
// Ed25519 public key of identity n.SenderKey).
func (n *SealedNote) Verify(signPub string) bool {
	pub, err := UnB64(signPub)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return false
	}
	return ed25519.Verify(ed25519.PublicKey(pub), sealSigInput(n.context, n.recipient, n.SenderKey, n.Body), n.sig)
}

// ── Interactive bot messages ─────────────────────────────────────────────────

// UI limits (the web client enforces the same).
const (
	MaxUIButtons    = 15 // shown 5 per row, at most 3 rows
	MaxUISelectOpts = 25
)

// UI is the interactive part of a bot's message: buttons and one select.
// Clients show it only for verified messages from bot accounts.
type UI struct {
	Buttons []UIButton `json:"buttons,omitempty"`
	Select  *UISelect  `json:"select,omitempty"`
}

// UIButton is a button; Style is "primary", "danger" or "default".
// Confirm, when set, is asked before the click is sent.
type UIButton struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Style   string `json:"style,omitempty"`
	Confirm string `json:"confirm,omitempty"`
}

// UISelect is a drop-down; picking an option sends its Value.
type UISelect struct {
	ID          string         `json:"id"`
	Placeholder string         `json:"placeholder,omitempty"`
	Options     []UISelectItem `json:"options"`
}

// UISelectItem is one option of a UISelect.
type UISelectItem struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// Valid reports whether u is within the limits.
func (u *UI) Valid() bool {
	if u == nil {
		return true
	}
	if len(u.Buttons) > MaxUIButtons {
		return false
	}
	for _, b := range u.Buttons {
		if b.ID == "" || len(b.ID) > 64 || b.Label == "" || len(b.Label) > 80 {
			return false
		}
	}
	if s := u.Select; s != nil {
		if s.ID == "" || len(s.ID) > 64 || len(s.Options) == 0 || len(s.Options) > MaxUISelectOpts {
			return false
		}
	}
	return true
}

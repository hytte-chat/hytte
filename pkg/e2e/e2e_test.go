package e2e

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

type goldenVectors struct {
	KDF      KDF    `json:"kdf"`
	Password string `json:"password"`
	Salt     string `json:"salt"`
	Auth     string `json:"auth"`
	Alice    struct {
		KeyID          int64  `json:"keyId"`
		PrivDH         string `json:"privDH"`
		PrivSign       string `json:"privSign"`
		PubDH          string `json:"pubDH"`
		PubSign        string `json:"pubSign"`
		Bundle         string `json:"bundle"`
		RecoveryKey    string `json:"recoveryKey"`
		RecoveryBundle string `json:"recoveryBundle"`
		SetupPopToken  string `json:"setupPopToken"`
		SetupPop       string `json:"setupPop"`
		SelfPurpose    string `json:"selfPurpose"`
		SelfPlain      string `json:"selfPlain"`
		SelfSealed     string `json:"selfSealed"`
	} `json:"alice"`
	Bob struct {
		KeyID    int64  `json:"keyId"`
		PrivDH   string `json:"privDH"`
		PrivSign string `json:"privSign"`
		PubDH    string `json:"pubDH"`
		PubSign  string `json:"pubSign"`
	} `json:"bob"`
	ChannelKey struct {
		Raw string `json:"raw"`
		Ctx struct {
			Channel   int64 `json:"channel"`
			Epoch     int   `json:"epoch"`
			Sender    int64 `json:"sender"`
			Recipient int64 `json:"recipient"`
		} `json:"ctx"`
		WrappedFromAliceToBob string `json:"wrappedFromAliceToBob"`
	} `json:"channelKey"`
	Message struct {
		Channel        int64  `json:"channel"`
		Epoch          int    `json:"epoch"`
		Parent         int    `json:"parent"`
		SenderKey      int64  `json:"senderKey"`
		UUID           string `json:"uuid"`
		Seq            int    `json:"seq"`
		Text           string `json:"text"`
		EnvelopeFromJS string `json:"envelopeFromJS"`
	} `json:"message"`
	Reaction struct {
		MsgID           int    `json:"msgId"`
		Emoji           string `json:"emoji"`
		Tag             string `json:"tag"`
		EncryptedFromJS string `json:"encryptedFromJS"`
	} `json:"reaction"`
	Poll struct {
		MsgID    int    `json:"msgId"`
		OptionID string `json:"optionId"`
		Tag      string `json:"tag"`
	} `json:"poll"`
	File struct {
		Plain            string `json:"plain"`
		Key              string `json:"key"`
		CiphertextFromJS string `json:"ciphertextFromJS"`
	} `json:"file"`
	SafetyNumber string        `json:"safetyNumber"`
	FromGo       *goGenVectors `json:"fromGo,omitempty"`
	// Sealed notes (1.3, sealto.go): SealedFromJS is alice -> bob, made by
	// e2e.js; SealedFromGo is bob -> alice, made by TestSealedNoteVectors.
	SealTo *sealToVectors `json:"sealTo,omitempty"`
}

type goGenVectors struct {
	PubDH            string `json:"pubDH"`
	PubSign          string `json:"pubSign"`
	Bundle           string `json:"bundle"`
	RecoveryKey      string `json:"recoveryKey"`
	RecoveryBundle   string `json:"recoveryBundle"`
	WrappedToAlice   string `json:"wrappedToAlice"`
	Envelope         string `json:"envelope"`
	UUID             string `json:"uuid"`
	ReactionEnc      string `json:"reactionEnc"`
	FileKey          string `json:"fileKey"`
	FileCiphertext   string `json:"fileCiphertext"`
	SelfSealed       string `json:"selfSealed"`
	CarolSafetyAlice string `json:"carolSafetyAlice"`
}

func TestConformanceWithJSVectors(t *testing.T) {
	vecPath := filepath.Join("testdata", "vectors.json")
	rawJSON, err := os.ReadFile(vecPath)
	if err != nil {
		t.Fatalf("reading %s: %v", vecPath, err)
	}
	var v goldenVectors
	if err := json.Unmarshal(rawJSON, &v); err != nil {
		t.Fatalf("parsing vectors.json: %v", err)
	}

	// 1. Account KDF (Argon2id + HKDF)
	acc, err := DeriveAccount(v.Password, v.Salt, v.KDF)
	if err != nil {
		t.Fatalf("DeriveAccount: %v", err)
	}
	if acc.Auth != v.Auth {
		t.Fatalf("Auth mismatch:\n got  %s\n want %s", acc.Auth, v.Auth)
	}

	// 2. Unwrap JS-created password bundle & PKCS#8 keys
	alicePriv, err := UnwrapBundle(acc.WrapKey, v.Alice.Bundle, "alice")
	if err != nil {
		t.Fatalf("UnwrapBundle (JS bundle): %v", err)
	}
	alice, err := ImportIdentity(alicePriv)
	if err != nil {
		t.Fatalf("ImportIdentity (JS PKCS#8): %v", err)
	}
	if alice.PubDH != v.Alice.PubDH || alice.PubSign != v.Alice.PubSign {
		t.Fatalf("Alice public keys mismatch: got (%s, %s), want (%s, %s)",
			alice.PubDH, alice.PubSign, v.Alice.PubDH, v.Alice.PubSign)
	}

	// 3. Recovery key & SetupPoP
	recWrap, err := RecoveryWrapKey(v.Alice.RecoveryKey)
	if err != nil {
		t.Fatalf("RecoveryWrapKey: %v", err)
	}
	recPriv, err := UnwrapBundle(recWrap, v.Alice.RecoveryBundle, "ALICE")
	if err != nil || !bytes.Equal(recPriv.DH, alicePriv.DH) || !bytes.Equal(recPriv.Sign, alicePriv.Sign) {
		t.Fatalf("UnwrapBundle via recovery key failed: %v", err)
	}
	if gotPop := SignSetupPoP(alice.Sign, v.Alice.SetupPopToken); gotPop != v.Alice.SetupPop {
		t.Fatalf("SignSetupPoP = %s, want %s", gotPop, v.Alice.SetupPop)
	}
	pubSignBytes, _ := UnB64(v.Alice.PubSign)
	popSigBytes, _ := UnB64(v.Alice.SetupPop)
	if !ed25519.Verify(ed25519.PublicKey(pubSignBytes), []byte("hytte/setup-pop/v1|"+v.Alice.SetupPopToken), popSigBytes) {
		t.Fatal("Ed25519 verification of JS SetupPoP failed")
	}

	// 4. Channel key unwrapping (Alice JS -> Bob Go)
	bobDH, _ := UnB64(v.Bob.PrivDH)
	bobSign, _ := UnB64(v.Bob.PrivSign)
	bob, err := ImportIdentity(PrivateBundle{DH: bobDH, Sign: bobSign})
	if err != nil {
		t.Fatalf("ImportIdentity Bob: %v", err)
	}
	unwrappedRaw, err := UnwrapChannelKey(bob.DH, v.Alice.PubDH, v.ChannelKey.WrappedFromAliceToBob, WrapContext{
		Channel:   v.ChannelKey.Ctx.Channel,
		Epoch:     v.ChannelKey.Ctx.Epoch,
		Sender:    v.ChannelKey.Ctx.Sender,
		Recipient: v.ChannelKey.Ctx.Recipient,
	})
	if err != nil {
		t.Fatalf("UnwrapChannelKey: %v", err)
	}
	if B64(unwrappedRaw) != v.ChannelKey.Raw {
		t.Fatalf("unwrapped channel key = %s, want %s", B64(unwrappedRaw), v.ChannelKey.Raw)
	}

	// 5. E2: v3 message decryption & Ed25519 signature verification
	ck, err := DeriveChannelKey(unwrappedRaw)
	if err != nil {
		t.Fatalf("DeriveChannelKey: %v", err)
	}
	dec, err := DecryptMessage(DecryptParams{
		Content: v.Message.EnvelopeFromJS,
		Key:     ck,
		Channel: v.Message.Channel,
		Parent:  v.Message.Parent,
		SignPub: v.Alice.PubSign,
	})
	if err != nil {
		t.Fatalf("DecryptMessage (JS envelope): %v", err)
	}
	if !dec.Verified || dec.Payload.Text != v.Message.Text || dec.UUID != v.Message.UUID || dec.Seq != v.Message.Seq {
		t.Fatalf("decrypted message mismatch: %+v", dec)
	}

	// 6. Reactions & Polls
	rTag, err := ReactionTag(ck, v.Reaction.MsgID, v.Reaction.Emoji)
	if err != nil || rTag != v.Reaction.Tag {
		t.Fatalf("ReactionTag = %s (err %v), want %s", rTag, err, v.Reaction.Tag)
	}
	rEmoji, err := DecryptReaction(ck, v.Reaction.MsgID, v.Reaction.EncryptedFromJS)
	if err != nil || rEmoji != v.Reaction.Emoji {
		t.Fatalf("DecryptReaction = %q (err %v), want %q", rEmoji, err, v.Reaction.Emoji)
	}
	pTag, err := PollTag(ck, v.Poll.MsgID, v.Poll.OptionID)
	if err != nil || pTag != v.Poll.Tag {
		t.Fatalf("PollTag = %s (err %v), want %s", pTag, err, v.Poll.Tag)
	}

	// 7. Encrypted file & self-sealed data
	fileCT, _ := UnB64(v.File.CiphertextFromJS)
	filePlain, err := DecryptFile(v.File.Key, fileCT)
	if err != nil || string(filePlain) != v.File.Plain {
		t.Fatalf("DecryptFile = %q (err %v), want %q", filePlain, err, v.File.Plain)
	}
	selfPlain, err := OpenForSelf(alice.DH, alice.PubDH, v.Alice.KeyID, v.Alice.SelfPurpose, v.Alice.SelfSealed)
	if err != nil || selfPlain != v.Alice.SelfPlain {
		t.Fatalf("OpenForSelf = %q (err %v), want %q", selfPlain, err, v.Alice.SelfPlain)
	}

	// 8. 60-digit safety number
	sn, err := SafetyNumber(
		PeerIdentity{Name: "Bob", DH: v.Bob.PubDH, Sign: v.Bob.PubSign},
		PeerIdentity{Name: "Alice", DH: v.Alice.PubDH, Sign: v.Alice.PubSign},
	)
	if err != nil || sn != v.SafetyNumber {
		t.Fatalf("SafetyNumber:\n got  %s\n want %s (err %v)", sn, v.SafetyNumber, err)
	}

	// Optional one-time population of Go-generated vectors into testdata/vectors.json
	// so `node --test internal/server/jstest/e2e_interop.test.mjs` verifies Go -> JS too.
	if os.Getenv("HYTTE_UPDATE_GO_VECTORS") == "1" {
		carol, err := GenerateIdentity()
		if err != nil {
			t.Fatal(err)
		}
		goBundle, err := WrapBundle(acc.WrapKey, carol.Priv, "Carol")
		if err != nil {
			t.Fatal(err)
		}
		goRecKey, err := NewRecoveryKey()
		if err != nil {
			t.Fatal(err)
		}
		goRecWrap, err := RecoveryWrapKey(goRecKey)
		if err != nil {
			t.Fatal(err)
		}
		goRecBundle, err := WrapBundle(goRecWrap, carol.Priv, "Carol")
		if err != nil {
			t.Fatal(err)
		}
		wrappedToAlice, err := WrapChannelKey(carol.DH, v.Alice.PubDH, unwrappedRaw, WrapContext{
			Channel: 42, Epoch: 3, Sender: 303, Recipient: 101,
		})
		if err != nil {
			t.Fatal(err)
		}
		goUUID, _ := NewUUID()
		goEnv, err := EncryptMessage(EncryptParams{
			Key:       ck,
			SignKey:   carol.Sign,
			Channel:   42,
			Epoch:     3,
			Parent:    0,
			SenderKey: 303,
			UUID:      goUUID,
			Seq:       0,
			Payload: MessagePayload{
				Text:        "Hello from pure Go pkg/e2e 🪵🔥",
				Attachments: []Attachment{},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		goReactEnc, err := EncryptReaction(ck, 99, "🚀")
		if err != nil {
			t.Fatal(err)
		}
		fk, fct, err := EncryptFile([]byte("go encrypted attachment payload"))
		if err != nil {
			t.Fatal(err)
		}
		goSelf, err := SealForSelf(carol.DH, carol.PubDH, 303, "notify-keywords", "prod\npager")
		if err != nil {
			t.Fatal(err)
		}
		carolAliceSN, err := SafetyNumber(
			PeerIdentity{Name: "Carol", DH: carol.PubDH, Sign: carol.PubSign},
			PeerIdentity{Name: "Alice", DH: v.Alice.PubDH, Sign: v.Alice.PubSign},
		)
		if err != nil {
			t.Fatal(err)
		}
		v.FromGo = &goGenVectors{
			PubDH:            carol.PubDH,
			PubSign:          carol.PubSign,
			Bundle:           goBundle,
			RecoveryKey:      goRecKey,
			RecoveryBundle:   goRecBundle,
			WrappedToAlice:   wrappedToAlice,
			Envelope:         goEnv,
			UUID:             goUUID,
			ReactionEnc:      goReactEnc,
			FileKey:          fk,
			FileCiphertext:   B64(fct),
			SelfSealed:       goSelf,
			CarolSafetyAlice: carolAliceSN,
		}
		updated, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(vecPath, append(updated, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGoE2ERoundTripsAndSecurityBoundaries(t *testing.T) {
	// Refuse weak KDF parameters
	if _, err := DeriveAccount("password", B64(make([]byte, 16)), KDF{Alg: "argon2id", M: 1024, T: 1, P: 1}); err == nil {
		t.Fatal("expected weak KDF to be refused")
	}

	// Account registration payload + bundle unwrap
	id, err := GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	reg, err := AccountFor("alice", "super-strong-passphrase", id, &KDF{Alg: "argon2id", M: 19456, T: 2, P: 1})
	if err != nil {
		t.Fatal(err)
	}
	acc, err := DeriveAccount("super-strong-passphrase", reg.Salt, reg.KDF)
	if err != nil || acc.Auth != reg.Auth {
		t.Fatalf("DeriveAccount mismatch: %v", err)
	}
	if _, err := UnwrapBundle(acc.WrapKey, reg.Bundle, "evil-other-user"); err == nil {
		t.Fatal("expected bundle AAD bound to username to reject wrong username")
	}

	// Context-bound channel key wrapping
	bob, err := GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	rawKey, err := NewChannelKey()
	if err != nil {
		t.Fatal(err)
	}
	wrapped, err := WrapChannelKey(id.DH, bob.PubDH, rawKey, WrapContext{Channel: 1, Epoch: 1, Sender: 10, Recipient: 20})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := UnwrapChannelKey(bob.DH, id.PubDH, wrapped, WrapContext{Channel: 2, Epoch: 1, Sender: 10, Recipient: 20}); err == nil {
		t.Fatal("expected channel- swapped WrapContext to fail decryption")
	}

	// Context-bound E2: v3 message envelope
	ck, err := DeriveChannelKey(rawKey)
	if err != nil {
		t.Fatal(err)
	}
	env, err := EncryptMessage(EncryptParams{
		Key: ck, SignKey: id.Sign, Channel: 1, Epoch: 1, Parent: 0, SenderKey: 10,
		Payload: MessagePayload{Text: "secret message", Attachments: []Attachment{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Wrong channel or parent must fail AEAD authentication
	if _, err := DecryptMessage(DecryptParams{Content: env, Key: ck, Channel: 2, Parent: 0, SignPub: id.PubSign}); err == nil {
		t.Fatal("expected replay to another channel to fail AEAD")
	}
	if _, err := DecryptMessage(DecryptParams{Content: env, Key: ck, Channel: 1, Parent: 99, SignPub: id.PubSign}); err == nil {
		t.Fatal("expected replay into thread to fail AEAD")
	}
	// Spoofed sender public key must return Verified == false
	decSpoof, err := DecryptMessage(DecryptParams{Content: env, Key: ck, Channel: 1, Parent: 0, SignPub: bob.PubSign})
	if err != nil || decSpoof.Verified {
		t.Fatalf("expected Verified=false with wrong signer key, got %+v (err %v)", decSpoof, err)
	}
}

// TestPayloadWireShape pins the JSON field names of the encrypted message
// payload to what the browser writes and reads (app.js: { t, a: [{u,k,n,m,s}] }).
func TestPayloadWireShape(t *testing.T) {
	p := MessagePayload{
		Text:        "hi",
		Attachments: []Attachment{{URL: "/uploads/0123456789abcdef0123456789abcdef", Key: "a2V5", Name: "x.png", Type: "image/png", Size: 3}},
	}
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"t":"hi","a":[{"u":"/uploads/0123456789abcdef0123456789abcdef","k":"a2V5","n":"x.png","m":"image/png","s":3}]}`
	if string(b) != want {
		t.Fatalf("payload JSON\n got %s\nwant %s", b, want)
	}
}

// M-5: the key commitment is a fixed, cross-language function (the same
// vector is asserted in internal/server/jstest/pins.test.mjs).
func TestChannelKeyCommitVector(t *testing.T) {
	c, err := ChannelKeyCommit(bytes.Repeat([]byte{7}, 32), 42, 3)
	if err != nil {
		t.Fatal(err)
	}
	if c != "FPg0DhFE7FheKhXcNyKuqKRTfSEWxPaPk5++iSWLqKs=" {
		t.Fatalf("commit = %s", c)
	}
	if o, _ := ChannelKeyCommit(bytes.Repeat([]byte{7}, 32), 42, 4); o == c {
		t.Fatal("commit not bound to the epoch")
	}
}

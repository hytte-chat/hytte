package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type sealToVectors struct {
	Context      string `json:"context"`
	Body         string `json:"body"`
	SealedFromJS string `json:"sealedFromJS"`
	SealedFromGo string `json:"sealedFromGo,omitempty"`
}

func vectorIdentity(t *testing.T, keyID int64, privDH, privSign string) *Identity {
	t.Helper()
	dh, err := UnB64(privDH)
	if err != nil {
		t.Fatal(err)
	}
	sign, err := UnB64(privSign)
	if err != nil {
		t.Fatal(err)
	}
	id, err := ImportIdentity(PrivateBundle{DH: dh, Sign: sign})
	if err != nil {
		t.Fatal(err)
	}
	id.KeyID = keyID
	return id
}

// TestSealedNoteVectors: a note sealed by e2e.js opens and verifies in Go;
// HYTTE_UPDATE_GO_VECTORS=1 writes a Go-sealed note for the JS suite.
func TestSealedNoteVectors(t *testing.T) {
	vecPath := filepath.Join("testdata", "vectors.json")
	raw, err := os.ReadFile(vecPath)
	if err != nil {
		t.Fatal(err)
	}
	var v goldenVectors
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if v.SealTo == nil || v.SealTo.SealedFromJS == "" {
		t.Fatal("vectors.json has no sealTo section")
	}
	alice := vectorIdentity(t, v.Alice.KeyID, v.Alice.PrivDH, v.Alice.PrivSign)
	bob := vectorIdentity(t, v.Bob.KeyID, v.Bob.PrivDH, v.Bob.PrivSign)
	st := v.SealTo

	n, err := OpenSealed(bob.DH, bob.KeyID, st.Context, st.SealedFromJS)
	if err != nil {
		t.Fatalf("OpenSealed(JS note): %v", err)
	}
	if n.SenderKey != alice.KeyID || n.Body != st.Body || !n.Verify(alice.PubSign) {
		t.Fatalf("JS note: sender %d body %q verified %v", n.SenderKey, n.Body, n.Verify(alice.PubSign))
	}
	if n.Verify(bob.PubSign) {
		t.Fatal("JS note verified with the wrong signing key")
	}

	if st.SealedFromGo != "" {
		n, err := OpenSealed(alice.DH, alice.KeyID, st.Context, st.SealedFromGo)
		if err != nil || n.Body != st.Body || n.SenderKey != bob.KeyID || !n.Verify(bob.PubSign) {
			t.Fatalf("Go note: %+v %v", n, err)
		}
	}

	if os.Getenv("HYTTE_UPDATE_GO_VECTORS") == "1" {
		st.SealedFromGo, err = SealTo(bob, alice.PubDH, alice.KeyID, st.Context, st.Body)
		if err != nil {
			t.Fatal(err)
		}
		out, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(vecPath, append(out, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSealedNoteBoundaries(t *testing.T) {
	newID := func(keyID int64) *Identity {
		id, err := GenerateIdentity()
		if err != nil {
			t.Fatal(err)
		}
		id.KeyID = keyID
		return id
	}
	alice, bob, eve := newID(1), newID(2), newID(3)
	sealed, err := SealTo(alice, bob.PubDH, bob.KeyID, SealBotCommand, `{"cmd":"deploy"}`)
	if err != nil {
		t.Fatal(err)
	}
	n, err := OpenSealed(bob.DH, bob.KeyID, SealBotCommand, sealed)
	if err != nil || !n.Verify(alice.PubSign) || n.Body != `{"cmd":"deploy"}` {
		t.Fatalf("round trip: %+v %v", n, err)
	}

	// Another purpose, another recipient, another private key: refused.
	if _, err := OpenSealed(bob.DH, bob.KeyID, SealBotInteraction, sealed); err == nil {
		t.Fatal("opened under another context")
	}
	if _, err := OpenSealed(eve.DH, eve.KeyID, SealBotCommand, sealed); err != ErrSealedOtherKey {
		t.Fatalf("other recipient: %v", err)
	}
	if _, err := OpenSealed(eve.DH, bob.KeyID, SealBotCommand, sealed); err == nil {
		t.Fatal("opened with the wrong private key")
	}

	// Any flipped byte fails.
	raw, _ := UnB64(strings.SplitN(sealed, ":", 3)[2])
	for _, i := range []int{0, 31, 32, 44, len(raw) - 1} {
		bad := append([]byte(nil), raw...)
		bad[i] ^= 1
		if _, err := OpenSealed(bob.DH, bob.KeyID, SealBotCommand, "T1:2:"+B64(bad)); err == nil {
			t.Fatalf("tampered byte %d accepted", i)
		}
	}

	// A recipient can't pass the note on: re-sealing alice's signed body
	// for eve with bob's key would need a signature naming eve.
	forged, err := SealTo(bob, eve.PubDH, eve.KeyID, SealBotCommand, `{"cmd":"deploy"}`)
	if err != nil {
		t.Fatal(err)
	}
	n, err = OpenSealed(eve.DH, eve.KeyID, SealBotCommand, forged)
	if err != nil || n.Verify(alice.PubSign) || n.SenderKey != bob.KeyID {
		t.Fatalf("re-sealed note verified as alice: %+v %v", n, err)
	}

	for _, s := range []string{"", "T1:", "T1:2", "T1:x:AAAA", "T1:2:AAAA", "S1:2:AAAA", "T1:2:" + strings.Repeat("A", MaxSealedNote)} {
		if _, err := OpenSealed(bob.DH, bob.KeyID, SealBotCommand, s); err == nil {
			t.Fatalf("accepted %q", s[:min(len(s), 20)])
		}
	}
	if _, err := SealTo(&Identity{}, bob.PubDH, bob.KeyID, SealBotCommand, "x"); err == nil {
		t.Fatal("sealed without a sender key id")
	}

	ui := &UI{Buttons: []UIButton{{ID: "ok", Label: "OK"}}, Select: &UISelect{ID: "env", Options: []UISelectItem{{Value: "prod", Label: "Prod"}}}}
	if !ui.Valid() {
		t.Fatal("valid UI refused")
	}
	if (&UI{Buttons: make([]UIButton, MaxUIButtons+1)}).Valid() || (&UI{Select: &UISelect{ID: "x"}}).Valid() {
		t.Fatal("invalid UI accepted")
	}
}

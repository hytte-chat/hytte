package push

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// browser is the receiving side: what a browser keeps for a subscription.
type browser struct {
	key    *ecdh.PrivateKey
	secret []byte
}

func newBrowser(t *testing.T, endpoint string) (*browser, Subscription) {
	t.Helper()
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b := &browser{key: k, secret: make([]byte, 16)}
	rand.Read(b.secret)
	var sub Subscription
	sub.Endpoint = endpoint
	sub.Keys.P256dh = base64.RawURLEncoding.EncodeToString(k.PublicKey().Bytes())
	sub.Keys.Auth = base64.RawURLEncoding.EncodeToString(b.secret)
	return b, sub
}

// decrypt does what the browser does with a body (RFC 8291, RFC 8188).
func (b *browser) decrypt(t *testing.T, body []byte) []byte {
	t.Helper()
	if len(body) < 21 {
		t.Fatalf("body of %d bytes", len(body))
	}
	salt, rs, idlen := body[:16], binary.BigEndian.Uint32(body[16:20]), int(body[20])
	if rs != recordSize || idlen != 65 {
		t.Fatalf("rs %d, idlen %d", rs, idlen)
	}
	asRaw, ct := body[21:21+idlen], body[21+idlen:]
	as, err := ecdh.P256().NewPublicKey(asRaw)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := b.key.ECDH(as)
	if err != nil {
		t.Fatal(err)
	}
	cek, nonce, err := derive(shared, b.secret, b.key.PublicKey().Bytes(), asRaw, salt)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := aes.NewCipher(cek)
	gcm, _ := cipher.NewGCM(block)
	plain, err := gcm.Open(nil, nonce, ct, nil)
	if err != nil {
		t.Fatalf("doesn't decrypt: %v", err)
	}
	if plain[len(plain)-1] != 2 {
		t.Fatalf("no last-record delimiter: %x", plain[len(plain)-1])
	}
	return plain[:len(plain)-1]
}

func TestEncryptRoundTrip(t *testing.T) {
	b, sub := newBrowser(t, "https://fcm.googleapis.com/fcm/send/abc")
	msg := []byte(`{"title":"Hytte","body":"Ein Passkey wurde hinzugefügt"}`)
	body, err := encrypt(sub, msg)
	if err != nil {
		t.Fatal(err)
	}
	if got := b.decrypt(t, body); string(got) != string(msg) {
		t.Errorf("decrypted %q, want %q", got, msg)
	}
	// Each message has its own salt and key: the same text never looks the same.
	again, _ := encrypt(sub, msg)
	if string(again) == string(body) {
		t.Error("two encryptions are alike")
	}
	if _, err := encrypt(sub, make([]byte, MaxPayload+1)); err == nil {
		t.Error("an over-long payload was taken")
	}
}

func TestCheck(t *testing.T) {
	_, ok := newBrowser(t, "")
	for endpoint, want := range map[string]bool{
		"https://fcm.googleapis.com/fcm/send/x":                   true,
		"https://updates.push.services.mozilla.com/wpush/v2/x":    true,
		"https://web.push.apple.com/QK1x":                         true,
		"https://wns2-par02p.notify.windows.com/w/?token=x":       true,
		"http://fcm.googleapis.com/fcm/send/x":                    false, // not https
		"https://fcm.googleapis.com:8443/x":                       false, // another port
		"https://evil.example/fcm.googleapis.com":                 false,
		"https://fcm.googleapis.com.evil.example/x":               false,
		"https://notify.windows.com.evil.example/x":               false,
		"https://evilpush.services.mozilla.com/x":                 false, // no dot before
		"https://user@fcm.googleapis.com/x":                       false,
		"https://127.0.0.1/x":                                     false,
		"https://[::1]/x":                                         false,
		"https://fcm.googleapis.com/" + strings.Repeat("a", 1024): false,
	} {
		sub := ok
		sub.Endpoint = endpoint
		if _, err := sub.Check(); (err == nil) != want {
			t.Errorf("%.60s: err %v, want ok %v", endpoint, err, want)
		}
	}
	bad := ok
	bad.Endpoint = "https://fcm.googleapis.com/x"
	bad.Keys.Auth = "c2hvcnQ" // 5 bytes
	if _, err := bad.Check(); err == nil {
		t.Error("a short auth secret was taken")
	}
	bad = ok
	bad.Endpoint = "https://fcm.googleapis.com/x"
	bad.Keys.P256dh = base64.RawURLEncoding.EncodeToString(make([]byte, 65))
	if _, err := bad.Check(); err == nil {
		t.Error("a key off the curve was taken")
	}
}

func TestKeys(t *testing.T) {
	k, err := NewKeys()
	if err != nil {
		t.Fatal(err)
	}
	again, err := ParseKeys(k.Marshal())
	if err != nil {
		t.Fatal(err)
	}
	if again.Public() != k.Public() {
		t.Error("the key changed when read back")
	}
	if raw, _ := base64.RawURLEncoding.DecodeString(k.Public()); len(raw) != 65 || raw[0] != 4 {
		t.Errorf("public key %d bytes", len(raw))
	}
	if _, err := ParseKeys("AAAA"); err == nil {
		t.Error("a bad key was read")
	}
}

// verifyJWT checks token as a push service does and returns its claims.
func verifyJWT(t *testing.T, token, public string) map[string]any {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("token %q", token)
	}
	raw, _ := base64.RawURLEncoding.DecodeString(public)
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), raw)
	if err != nil {
		t.Fatal(err)
	}
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if len(sig) != 64 || !ecdsa.Verify(pub, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("the signature doesn't verify")
	}
	head, _ := base64.RawURLEncoding.DecodeString(parts[0])
	if string(head) != `{"typ":"JWT","alg":"ES256"}` {
		t.Errorf("header %s", head)
	}
	var claims map[string]any
	body, _ := base64.RawURLEncoding.DecodeString(parts[1])
	json.Unmarshal(body, &claims)
	return claims
}

// pushService is a push service at fcm.googleapis.com, as far as the
// sender can tell: every connection goes to srv.
func pushService(t *testing.T, h http.HandlerFunc) *http.Client {
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		},
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}}
}

func TestSend(t *testing.T) {
	keys, _ := NewKeys()
	b, sub := newBrowser(t, "https://fcm.googleapis.com/fcm/send/abc")
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	status := http.StatusCreated
	var got []byte
	client := pushService(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/fcm/send/abc" || r.Method != "POST" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Content-Encoding") != "aes128gcm" || r.Header.Get("TTL") == "" {
			t.Errorf("headers %v", r.Header)
		}
		auth, ok := strings.CutPrefix(r.Header.Get("Authorization"), "vapid t=")
		token, k, ok2 := strings.Cut(auth, ", k=")
		if !ok || !ok2 || k != keys.Public() {
			t.Fatalf("Authorization %q", r.Header.Get("Authorization"))
		}
		claims := verifyJWT(t, token, k)
		if claims["aud"] != "https://fcm.googleapis.com" || claims["sub"] != "https://hytte.example" || claims["exp"] != float64(now.Add(12*time.Hour).Unix()) {
			t.Errorf("claims %v", claims)
		}
		got, _ = io.ReadAll(r.Body)
		w.WriteHeader(status)
	})
	s := &Sender{Keys: keys, Subject: "https://hytte.example", Client: client, Now: func() time.Time { return now }}
	m := WakeUp{Channel: 3, ID: 42}
	if err := s.Send(context.Background(), sub, m); err != nil {
		t.Fatal(err)
	}
	var back WakeUp
	if err := json.Unmarshal(b.decrypt(t, got), &back); err != nil || back != m {
		t.Errorf("the browser read %+v (%v), want %+v", back, err, m)
	}
	status = http.StatusGone
	if err := s.Send(context.Background(), sub, m); err != ErrGone {
		t.Errorf("410: %v, want ErrGone", err)
	}
	status = http.StatusTooManyRequests
	if err := s.Send(context.Background(), sub, m); err == nil || err == ErrGone {
		t.Errorf("429: %v", err)
	}
	// Never anywhere but a push service.
	sub.Endpoint = "https://169.254.169.254/latest"
	if err := s.Send(context.Background(), sub, m); err != ErrBadSubscription {
		t.Errorf("another host: %v", err)
	}
}

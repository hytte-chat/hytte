package server

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"strings"
	"testing"
)

// M-7: a small PNG claiming a huge canvas is refused before decoding.
func TestAvatarPixelBudget(t *testing.T) {
	var buf bytes.Buffer
	// 5000×5000 = 25 MP, within the per-side cap but over the pixel budget.
	png.Encode(&buf, image.NewGray(image.Rect(0, 0, 5000, 5000)))
	if _, _, err := encodeAvatar(&buf); err == nil || !strings.Contains(err.Error(), "megapixels") {
		t.Fatalf("25 MP avatar: %v", err)
	}
}

func TestEmojiGIFFrameBudget(t *testing.T) {
	pal := color.Palette{color.Black, color.White}
	mk := func(frames, side int) []byte {
		g := &gif.GIF{Config: image.Config{Width: side, Height: side, ColorModel: pal}}
		for i := 0; i < frames; i++ {
			g.Image = append(g.Image, image.NewPaletted(image.Rect(0, 0, side, side), pal))
			g.Delay = append(g.Delay, 1)
		}
		var b bytes.Buffer
		if err := gif.EncodeAll(&b, g); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	// 40 frames of 1024² = 40 MP total, compresses to a few KB.
	bomb := mk(40, 1024)
	if len(bomb) > maxEmojiBytes {
		t.Skip("bomb larger than upload cap")
	}
	if err := gifFrameBudget(bomb, maxEmojiFrames, maxGIFTotalArea); err != errGIFTooLarge {
		t.Fatalf("bomb budget: %v", err)
	}
	if _, _, _, err := encodeCustomEmoji(bytes.NewReader(bomb)); err == nil {
		t.Fatal("GIF bomb accepted as emoji")
	}
	if _, _, _, err := encodeCustomEmoji(bytes.NewReader(mk(3, 64))); err != nil {
		t.Fatalf("small animated emoji: %v", err)
	}
	if err := gifFrameBudget([]byte("GIF89a\x01"), 10, 10); err != errBadGIF {
		t.Fatalf("truncated: %v", err)
	}
}

// L-2: unauthenticated passkey challenges are bounded and can't crowd out
// signed-in users' MFA challenges.
func TestPasskeyChallengeStoreBounded(t *testing.T) {
	m := newMFAStore()
	for i := 0; i < maxPasskeyChallenges; i++ {
		if _, err := m.putWA(waPending{kind: "passkey"}); err != nil {
			t.Fatalf("challenge %d: %v", i, err)
		}
	}
	if _, err := m.putWA(waPending{kind: "passkey"}); err == nil {
		t.Fatal("passkey challenges unbounded")
	}
	if _, err := m.putWA(waPending{kind: "mfa", userID: 1}); err != nil {
		t.Fatalf("MFA challenge crowded out: %v", err)
	}
}

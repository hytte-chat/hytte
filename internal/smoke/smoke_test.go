//go:build browser

// Package smoke drives two real browsers against a running hytte: both sign
// up, one posts in #general, the other must see the decrypted text. It
// covers what unit tests can't: the login page, key derivation (Argon2 in
// WebAssembly), key sharing between browsers, encryption and rendering.
//
// Needs Chrome/Chromium. Runs in CI; locally only on purpose:
//
//	go test -tags browser ./internal/smoke/
package smoke

import (
	"context"
	"fmt"
	"net"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"hyttechat.com/hytte/internal/server"
)

const password = "correct horse battery"

func startServer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	cfg := server.Config{
		Port: port, Bind: "127.0.0.1", DataDir: t.TempDir(), MaxUpload: 10 << 20,
		OpenRegistration: true, RegistrationFlag: true,
	}
	go func() {
		if err := server.Run(cfg); err != nil {
			panic(err)
		}
	}()
	base := fmt.Sprintf("http://localhost:%d", port)
	for i := 0; i < 100; i++ {
		if c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			c.Close()
			return base
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("server didn't start")
	return ""
}

// browser is one Chrome with its own profile (cookies, IndexedDB).
type browser struct {
	name string
	ctx  context.Context
	mu   sync.Mutex
	errs []string
}

func newBrowser(t *testing.T, parent context.Context, name string) *browser {
	t.Helper()
	opts := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.UserDataDir(t.TempDir()), chromedp.NoSandbox)
	alloc, cancel := chromedp.NewExecAllocator(parent, opts...)
	t.Cleanup(cancel)
	ctx, cancel2 := chromedp.NewContext(alloc)
	t.Cleanup(cancel2)
	b := &browser{name: name, ctx: ctx}
	// Uncaught exceptions and unhandled rejections fail the test.
	messages := chromedp.Console(ctx)
	go func() {
		for m, err := range messages {
			if err != nil {
				return
			}
			if m.Type == chromedp.ConsoleException {
				b.mu.Lock()
				b.errs = append(b.errs, m.Text)
				b.mu.Unlock()
			}
		}
	}()
	return b
}

func (b *browser) do(t *testing.T, step string, steps ...chromedp.Action[chromedp.Void]) {
	t.Helper()
	if err := chromedp.Do(b.ctx, steps...); err != nil {
		t.Fatalf("%s: %s: %v (page errors: %v)", b.name, step, err, b.errors())
	}
}

func (b *browser) errors() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.errs...)
}

// register signs up on the login page, skips past the recovery key and
// waits for the chat.
func (b *browser) register(t *testing.T, base, user string) {
	t.Helper()
	b.do(t, "sign up",
		chromedp.Navigate(base+"/auth/login?register=1"),
		chromedp.WaitVisible(chromedp.CSS(`#register-form`)),
		chromedp.SendKeys(chromedp.CSS(`#register-form input[name=username]`), user),
		chromedp.SendKeys(chromedp.CSS(`#register-form input[name=password]`), password),
		chromedp.SendKeys(chromedp.CSS(`#register-form input[name=password2]`), password),
		chromedp.Click(chromedp.CSS(`#register-form button[type=submit]`)),
		chromedp.WaitVisible(chromedp.CSS(`#recovery-step`)),
		chromedp.Click(chromedp.CSS(`#recovery-saved`)),
		chromedp.Click(chromedp.CSS(`#recovery-done`)),
		chromedp.WaitVisible(chromedp.CSS(`#composer-main textarea`)),
	)
}

func (b *browser) post(t *testing.T, text string) {
	t.Helper()
	b.do(t, "post", chromedp.SendKeys(chromedp.CSS(`#composer-main textarea`), text+kb.Enter))
}

// waitJS waits until the JavaScript expression js is true.
func (b *browser) waitJS(t *testing.T, step, js string) {
	t.Helper()
	if _, err := chromedp.Run(b.ctx, chromedp.Poll[bool](js, chromedp.WithPollingTimeout(30*time.Second))); err != nil {
		t.Fatalf("%s: %s: %v (page errors: %v)", b.name, step, err, b.errors())
	}
}

// waitText waits until a rendered message body contains text.
func (b *browser) waitText(t *testing.T, text string) {
	t.Helper()
	js := fmt.Sprintf(`Array.from(document.querySelectorAll(".msg .msg-body")).some(function (b) { return b.textContent.indexOf(%q) >= 0; })`, text)
	if _, err := chromedp.Run(b.ctx, chromedp.Poll[bool](js, chromedp.WithPollingTimeout(60*time.Second))); err != nil {
		t.Fatalf("%s: never saw %q: %v (page errors: %v)", b.name, text, err, b.errors())
	}
}

func TestTwoBrowsersChat(t *testing.T) {
	base := startServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	alice := newBrowser(t, ctx, "alice")
	bob := newBrowser(t, ctx, "bob")
	alice.register(t, base, "alice")
	bob.register(t, base, "bob")

	// Alice's browser made #general's first key; bob's gets it from hers.
	hello := "hello from the smoke test " + strings.Repeat("🏕", 2)
	alice.post(t, hello)
	alice.waitText(t, hello)
	bob.waitText(t, hello)

	reply := "and back"
	bob.post(t, reply)
	alice.waitText(t, reply)

	locked, err := chromedp.Run(bob.ctx, chromedp.Evaluate[bool](`document.querySelector(".chat-locked") !== null`))
	if err != nil || locked {
		t.Errorf("a message stayed locked (key not shared): %v", err)
	}
	for _, b := range []*browser{alice, bob} {
		if errs := b.errors(); len(errs) > 0 {
			t.Errorf("%s: JavaScript errors: %v", b.name, errs)
		}
	}
}

// Video and audio attachments play inline: alice uploads an encrypted
// WebM and WAV; bob's browser shows play cards, and pressing one fetches,
// decrypts and plays the file in the browser's own player.
func TestMediaAttachmentsPlayInline(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("needs ffmpeg to make test media")
	}
	dir := t.TempDir()
	video := filepath.Join(dir, "clip.webm")
	audio := filepath.Join(dir, "tone.wav")
	for _, args := range [][]string{
		{"-f", "lavfi", "-i", "testsrc=duration=1:size=160x120:rate=10", "-c:v", "libvpx", "-y", video},
		{"-f", "lavfi", "-i", "sine=frequency=440:duration=1", "-y", audio},
	} {
		if out, err := exec.Command(ffmpeg, append([]string{"-loglevel", "error"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg: %v: %s", err, out)
		}
	}

	base := startServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	alice := newBrowser(t, ctx, "alice")
	bob := newBrowser(t, ctx, "bob")
	alice.register(t, base, "alice")
	bob.register(t, base, "bob")
	alice.post(t, "key warm-up")
	bob.waitText(t, "key warm-up")

	alice.do(t, "attach", chromedp.SetUploadFiles(chromedp.CSS(`#file-input`), []string{video, audio}))
	alice.waitJS(t, "upload", `document.querySelectorAll("#composer-main .chat-attachment").length === 2 && !document.querySelector("#composer-main .chat-attachment.uploading")`)
	alice.post(t, "media test")
	bob.waitText(t, "media test")

	for _, kind := range []string{"video", "audio"} {
		start := fmt.Sprintf(`.chat-media-%s .chat-media-start`, kind)
		bob.do(t, "play "+kind, chromedp.WaitVisible(chromedp.CSS(start)), chromedp.Click(chromedp.CSS(start)))
		bob.waitJS(t, kind+" loaded", fmt.Sprintf(`(function () { var p = document.querySelector("%s.chat-%s"); return !!p && p.readyState >= 1 && p.duration > 0.5 && p.src.indexOf("blob:") === 0; })()`, kind, kind))
	}
	// The original file is still one click away.
	n, err := chromedp.Run(bob.ctx, chromedp.Evaluate[int](`document.querySelectorAll(".chat-media-save").length`))
	if err != nil || n != 2 {
		t.Errorf("download buttons: %d, %v", n, err)
	}
	for _, b := range []*browser{alice, bob} {
		if errs := b.errors(); len(errs) > 0 {
			t.Errorf("%s: JavaScript errors: %v", b.name, errs)
		}
	}
}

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

	"os"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"hyttechat.com/hytte/internal/db"
	"hyttechat.com/hytte/internal/server"
	"hyttechat.com/hytte/pkg/client"
	"hyttechat.com/hytte/pkg/e2e"
)

const password = "correct horse battery"

func startServer(t *testing.T) string {
	t.Helper()
	base, _ := startServerDir(t)
	return base
}

// startServerDir also returns the data directory (for seeding the database).
func startServerDir(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	cfg := server.Config{
		Port: port, Bind: "127.0.0.1", DataDir: dir, MaxUpload: 10 << 20,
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
			return base, dir
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("server didn't start")
	return "", ""
}

// browser is one Chrome with its own profile (cookies, IndexedDB).
type browser struct {
	name string
	ctx  context.Context
	mu   sync.Mutex
	errs []string
}

func newBrowser(t *testing.T, parent context.Context, name string, extra ...chromedp.ExecAllocatorOption) *browser {
	t.Helper()
	opts := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.UserDataDir(t.TempDir()), chromedp.NoSandbox)
	opts = append(opts, extra...)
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

// newTab opens another tab in b's browser (same profile, same session).
func (b *browser) newTab(t *testing.T, name string) *browser {
	t.Helper()
	ctx, cancel := chromedp.NewContext(b.ctx)
	t.Cleanup(cancel)
	tab := &browser{name: name, ctx: ctx}
	messages := chromedp.Console(ctx)
	go func() {
		for m, err := range messages {
			if err != nil {
				return
			}
			if m.Type == chromedp.ConsoleException {
				tab.mu.Lock()
				tab.errs = append(tab.errs, m.Text)
				tab.mu.Unlock()
			}
		}
	}()
	return tab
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

// clickMsgAction clicks message action act on the message whose body contains
// text (actions only show on hover, so it clicks from script).
func (b *browser) clickMsgAction(t *testing.T, text, act string) {
	t.Helper()
	js := fmt.Sprintf(`(function () {
		var card = Array.from(document.querySelectorAll(".msg")).find(function (c) {
			var b = c.querySelector(".msg-body"); return b && b.textContent.indexOf(%q) >= 0;
		});
		var btn = card && card.querySelector('.msg-actions [data-act=%q]');
		if (!btn) return false;
		btn.click();
		return true;
	})()`, text, act)
	b.waitJS(t, act+" on "+text, js)
}

// shot saves a screenshot to $HYTTE_SMOKE_SHOTS/<name>.png when that is set.
func (b *browser) shot(t *testing.T, name string) {
	t.Helper()
	dir := os.Getenv("HYTTE_SMOKE_SHOTS")
	if dir == "" {
		return
	}
	if err := chromedp.Do(b.ctx, chromedp.EmulateViewport(1200, 800), chromedp.Sleep(300*time.Millisecond)); err != nil {
		t.Logf("screenshot %s: %v", name, err)
		return
	}
	buf, err := chromedp.Run(b.ctx, chromedp.CaptureScreenshot())
	if err != nil {
		t.Logf("screenshot %s: %v", name, err)
		return
	}
	if err := os.WriteFile(filepath.Join(dir, name+".png"), buf, 0o644); err != nil {
		t.Logf("screenshot %s: %v", name, err)
	}
}

func (b *browser) setHash(t *testing.T, hash string) {
	t.Helper()
	if _, err := chromedp.Run(b.ctx, chromedp.Evaluate[string](fmt.Sprintf(`location.hash = %q`, hash))); err != nil {
		t.Fatalf("%s: go to %s: %v", b.name, hash, err)
	}
}

// Quote-replies show the real quoted message; forwards are re-encrypted
// for another conversation and say who wrote them originally.
func TestQuoteAndForward(t *testing.T) {
	base := startServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	alice := newBrowser(t, ctx, "alice")
	bob := newBrowser(t, ctx, "bob")
	alice.register(t, base, "alice")
	bob.register(t, base, "bob")

	original := "please review the cabin plan"
	alice.post(t, original)
	bob.waitText(t, original)

	// Quote-reply.
	bob.clickMsgAction(t, original, "quote")
	bob.waitJS(t, "quote bar", `!document.querySelector("#composer-main .chat-quote").hidden`)
	bob.shot(t, "quote-composer")
	bob.post(t, "on it")
	alice.waitJS(t, "quote rendered", fmt.Sprintf(`Array.from(document.querySelectorAll(".msg")).some(function (c) {
		var q = c.querySelector(".msg-quote"), b = c.querySelector(".msg-body");
		return q && !q.hidden && !q.disabled && q.textContent.indexOf(%q) >= 0 && b.textContent.indexOf("on it") >= 0;
	})`, original))
	alice.shot(t, "quote-rendered")
	bob.waitJS(t, "quote bar cleared", `document.querySelector("#composer-main .chat-quote").hidden`)

	// Forward into a DM with alice.
	bob.do(t, "open DM", chromedp.Click(chromedp.CSS(`.side-person[data-user="alice"]`)))
	bob.waitJS(t, "DM open", `location.hash.indexOf("#/d/") === 0`)
	dm, err := chromedp.Run(bob.ctx, chromedp.Evaluate[string](`location.hash.slice(4)`))
	if err != nil || dm == "" {
		t.Fatalf("DM id: %q %v", dm, err)
	}
	bob.setHash(t, "#/c/general")
	bob.waitText(t, original)
	bob.clickMsgAction(t, original, "forward")
	bob.do(t, "pick DM",
		chromedp.WaitVisible(chromedp.CSS(`#dialog-body .fwd-list`)),
		chromedp.Click(chromedp.CSS(`#dialog-body input[name=target][value="`+dm+`"]`)),
		chromedp.SendKeys(chromedp.CSS(`#dialog-body textarea[name=comment]`), "FYI"),
	)
	bob.shot(t, "forward-dialog")
	bob.do(t, "send forward", chromedp.Click(chromedp.CSS(`#dialog-ok`)))

	alice.setHash(t, "#/d/"+dm)
	alice.waitJS(t, "forward rendered", fmt.Sprintf(`Array.from(document.querySelectorAll(".msg .msg-fwd")).some(function (f) {
		return f.querySelector(".msg-fwd-body").textContent.indexOf(%q) >= 0 &&
			f.querySelector(".msg-fwd-head").textContent.indexOf("originally from") >= 0 &&
			f.closest(".msg-body").textContent.indexOf("FYI") >= 0;
	})`, original))
	alice.shot(t, "forward-rendered")

	for _, b := range []*browser{alice, bob} {
		if errs := b.errors(); len(errs) > 0 {
			t.Errorf("%s: JavaScript errors: %v", b.name, errs)
		}
	}
}

// Voice messages: alice records from Chrome's fake microphone, listens,
// sends; bob's browser shows the waveform player and plays it.
func TestVoiceMessage(t *testing.T) {
	base := startServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	fakeMic := []chromedp.ExecAllocatorOption{
		chromedp.Flag("use-fake-ui-for-media-stream", true),
		chromedp.Flag("use-fake-device-for-media-stream", true),
		chromedp.Flag("autoplay-policy", "no-user-gesture-required"),
	}
	alice := newBrowser(t, ctx, "alice", fakeMic...)
	bob := newBrowser(t, ctx, "bob", fakeMic...)
	alice.register(t, base, "alice")
	bob.register(t, base, "bob")
	alice.post(t, "key warm-up")
	bob.waitText(t, "key warm-up")

	alice.do(t, "record", chromedp.Click(chromedp.CSS(`#composer-main [data-act=voice-record]`)))
	alice.waitJS(t, "recording", `!!document.querySelector("#composer-main .chat-voice .voice-rec-dot")`)
	alice.shot(t, "voice-recording")
	alice.do(t, "talk", chromedp.Sleep(2500*time.Millisecond))
	alice.do(t, "stop", chromedp.Click(chromedp.CSS(`#composer-main [data-act=voice-stop]`)))
	alice.waitJS(t, "review", `!!document.querySelector("#composer-main [data-act=voice-send]")`)
	alice.do(t, "send", chromedp.Click(chromedp.CSS(`#composer-main [data-act=voice-send]`)))
	alice.waitJS(t, "bar closed", `document.querySelector("#composer-main .chat-voice").hidden`)

	bob.waitJS(t, "player", `document.querySelectorAll(".msg .voice .voice-bar").length === 64`)
	bob.waitJS(t, "duration", `/^0:0[2-3]$/.test(document.querySelector(".msg .voice .voice-time").textContent)`)
	bob.do(t, "play", chromedp.Click(chromedp.CSS(`.msg .voice .voice-play`)))
	bob.waitJS(t, "playing", `document.querySelector(".msg .voice .voice-time").textContent.indexOf("/") > 0 &&
		document.querySelectorAll(".msg .voice .voice-bar.played").length > 0`)
	bob.shot(t, "voice-player")

	for _, b := range []*browser{alice, bob} {
		if errs := b.errors(); len(errs) > 0 {
			t.Errorf("%s: JavaScript errors: %v", b.name, errs)
		}
	}
}

// Sidebar favourites and sections are sealed, synced to the user's other
// tabs and kept across reloads.
func TestSidebarSectionsSync(t *testing.T) {
	base := startServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	alice := newBrowser(t, ctx, "alice")
	bob := newBrowser(t, ctx, "bob")
	alice.register(t, base, "alice")
	bob.register(t, base, "bob")

	// A DM, so there are two conversations.
	alice.do(t, "open DM", chromedp.Click(chromedp.CSS(`.side-person[data-user="bob"]`)))
	alice.waitJS(t, "DM open", `location.hash.indexOf("#/d/") === 0`)
	dm, err := chromedp.Run(alice.ctx, chromedp.Evaluate[string](`location.hash.slice(4)`))
	if err != nil || dm == "" {
		t.Fatalf("DM id: %q %v", dm, err)
	}
	alice.setHash(t, "#/c/general")
	alice.waitJS(t, "general open", `document.getElementById("conv-title").textContent === "#general"`)

	// Star #general.
	alice.do(t, "star", chromedp.Click(chromedp.CSS(`#conv-fav`)))
	alice.waitJS(t, "in favourites", `!!document.querySelector('[data-sec="fav"] .side-conv[href="#/c/general"]')`)

	// A second tab gets it from the server.
	tab2 := alice.newTab(t, "alice-tab2")
	tab2.do(t, "open", chromedp.Navigate(base+"/"), chromedp.WaitVisible(chromedp.CSS(`#composer-main textarea`)))
	tab2.waitJS(t, "favourites synced", `!!document.querySelector('[data-sec="fav"] .side-conv[href="#/c/general"]')`)

	// tab2 puts the DM into a new section from the context menu.
	tab2.waitJS(t, "context menu", fmt.Sprintf(`(function () {
		var a = document.querySelector('.side-conv[data-ch="%s"]');
		if (!a) return false;
		a.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, clientX: 50, clientY: 300 }));
		var b = document.querySelector('#side-ctx-menu [data-what="move"]');
		if (!b) return false;
		b.click();
		return true;
	})()`, dm))
	tab2.do(t, "new section",
		chromedp.WaitVisible(chromedp.CSS(`#dialog-body input[name=newName]`)),
		chromedp.SendKeys(chromedp.CSS(`#dialog-body input[name=newName]`), "Clients"),
		chromedp.Click(chromedp.CSS(`#dialog-ok`)),
	)
	inClients := fmt.Sprintf(`Array.from(document.querySelectorAll("#side-convs .side-section")).some(function (s) {
		return s.querySelector(".side-toggle").textContent.indexOf("Clients") >= 0 && !!s.querySelector('.side-conv[data-ch="%s"]');
	})`, dm)
	tab2.waitJS(t, "section in tab2", inClients)
	alice.waitJS(t, "section synced to tab1", inClients)

	// Drag the DM from Clients into Favourites, above #general.
	alice.waitJS(t, "drag", fmt.Sprintf(`(function () {
		var src = document.querySelector('.side-conv[data-ch="%s"]');
		var dst = document.querySelector('[data-sec="fav"] .side-conv[href="#/c/general"]');
		if (!src || !dst) return false;
		var dt = new DataTransfer();
		var r = dst.getBoundingClientRect();
		var at = { bubbles: true, cancelable: true, dataTransfer: dt, clientX: r.left + 5, clientY: r.top + 2 };
		src.dispatchEvent(new DragEvent("dragstart", at));
		dst.dispatchEvent(new DragEvent("dragover", at));
		dst.dispatchEvent(new DragEvent("drop", at));
		src.dispatchEvent(new DragEvent("dragend", at));
		return true;
	})()`, dm))
	favOrder := fmt.Sprintf(`Array.from(document.querySelectorAll('[data-sec="fav"] .side-conv')).map(function (a) { return a.dataset.ch; }).join(",") === "%s," + document.querySelector('.side-conv[href="#/c/general"]').dataset.ch`, dm)
	alice.waitJS(t, "dropped first in favourites", favOrder)
	tab2.waitJS(t, "drop synced", favOrder)

	// Collapse Channels in tab1; it stays collapsed after a reload.
	alice.do(t, "collapse", chromedp.Click(chromedp.CSS(`[data-act=side-collapse][data-key=channels]`)))
	alice.waitJS(t, "collapsed", `document.querySelector('[data-key=channels]').getAttribute("aria-expanded") === "false"`)
	alice.do(t, "wait for save", chromedp.Sleep(time.Second))
	alice.shot(t, "sidebar-sections")
	alice.do(t, "reload", chromedp.Reload(), chromedp.WaitVisible(chromedp.CSS(`#composer-main textarea`)))
	alice.waitJS(t, "kept after reload", favOrder+` && document.querySelector('[data-key=channels]').getAttribute("aria-expanded") === "false" &&
		!!document.querySelector('[data-sec="fav"] .side-conv[href="#/c/general"]')`)

	// Bob's sidebar is his own.
	bob.waitJS(t, "bob unaffected", `!document.querySelector('[data-sec="fav"] .side-conv') && document.querySelectorAll("#side-convs .side-section").length === 3`)

	for _, b := range []*browser{alice, tab2, bob} {
		if errs := b.errors(); len(errs) > 0 {
			t.Errorf("%s: JavaScript errors: %v", b.name, errs)
		}
	}
}

// TestSidebarSectionMenu covers the section menu itself: right-click on the
// conversation list offers "New section…", and the section menu's sort,
// move and delete items take effect (BUGS.md, 1.3 Phase 3 retest).
func TestSidebarSectionMenu(t *testing.T) {
	base := startServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	alice := newBrowser(t, ctx, "alice")
	alice.register(t, base, "alice")

	order := `Array.from(document.querySelectorAll("#side-convs .side-section")).map(function (s) { return s.dataset.sec === "fav" || s.dataset.sec === "channels" || s.dataset.sec === "dms" ? s.dataset.sec : s.querySelector(".side-toggle").textContent.trim(); }).join(",")`
	rightClick := func(sel string) string {
		return fmt.Sprintf(`(function () {
			var el = document.querySelector(%q);
			if (!el) return false;
			var r = el.getBoundingClientRect();
			el.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true, clientX: r.left + 5, clientY: r.top + 5 }));
			return !document.getElementById("side-ctx-menu").hidden;
		})()`, sel)
	}
	menuItem := func(what string) string {
		return fmt.Sprintf(`(function () { var b = document.querySelector('#side-ctx-menu [data-what="%s"]'); if (!b) return false; b.click(); return true; })()`, what)
	}
	newSection := func(name string) {
		alice.waitJS(t, "right-click channels header", rightClick(`[data-sec="channels"] .side-head`))
		alice.waitJS(t, "new section item", menuItem("sec-new"))
		alice.do(t, "name "+name,
			chromedp.WaitVisible(chromedp.CSS(`#dialog-body input[name=name]`)),
			chromedp.SendKeys(chromedp.CSS(`#dialog-body input[name=name]`), name),
			chromedp.Click(chromedp.CSS(`#dialog-ok`)),
		)
	}
	newSection("Alpha")
	alice.waitJS(t, "Alpha created", order+` === "fav,Alpha,channels,dms"`)
	newSection("Beta")
	alice.waitJS(t, "Beta created", order+` === "fav,Alpha,Beta,channels,dms"`)

	// Move Beta up from its ⋯ button.
	alice.do(t, "open Beta menu", chromedp.Click(chromedp.CSS(`.side-section:nth-child(3) .side-sec-menu`)))
	alice.waitJS(t, "move up", menuItem("sec-up"))
	alice.waitJS(t, "Beta moved up", order+` === "fav,Beta,Alpha,channels,dms"`)

	// Sort from the right-click menu on a section header.
	alice.waitJS(t, "right-click Alpha", rightClick(`.side-section:nth-child(3) .side-head`))
	alice.waitJS(t, "sort A-Z", menuItem("sec-sort-alpha"))
	alice.waitJS(t, "sorted", `!document.querySelector(".side-section:nth-child(3)").dataset.manual`)

	// Delete Alpha, with confirmation.
	alice.waitJS(t, "right-click Alpha again", rightClick(`.side-section:nth-child(3) .side-head`))
	alice.waitJS(t, "delete", menuItem("sec-delete"))
	alice.do(t, "confirm", chromedp.WaitVisible(chromedp.CSS(`#dialog-ok`)), chromedp.Click(chromedp.CSS(`#dialog-ok`)))
	alice.waitJS(t, "Alpha deleted", order+` === "fav,Beta,channels,dms"`)

	// Kept after a reload (saved to the server).
	alice.do(t, "wait for save", chromedp.Sleep(time.Second))
	alice.do(t, "reload", chromedp.Reload(), chromedp.WaitVisible(chromedp.CSS(`#composer-main textarea`)))
	alice.waitJS(t, "kept after reload", order+` === "fav,Beta,channels,dms"`)

	if errs := alice.errors(); len(errs) > 0 {
		t.Errorf("JavaScript errors: %v", errs)
	}
}

// Scheduled send: alice schedules a message, sees it in the composer hint
// and the Scheduled drawer, edits it, then sends it now; bob receives the
// edited text. A second one is cancelled and never arrives.
func TestScheduledSend(t *testing.T) {
	base := startServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	alice := newBrowser(t, ctx, "alice")
	bob := newBrowser(t, ctx, "bob")
	alice.register(t, base, "alice")
	bob.register(t, base, "bob")

	// A first message gives #general its key.
	alice.post(t, "morning")
	bob.waitText(t, "morning")

	schedule := func(text string) {
		// Wait until no toast covers the button.
		alice.waitJS(t, "schedule button clickable", `(function () {
			var b = document.querySelector("#composer-main [data-act=schedule]"), r = b.getBoundingClientRect();
			return b.contains(document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2));
		})()`)
		alice.do(t, "type "+text, chromedp.SendKeys(chromedp.CSS(`#composer-main textarea`), text))
		alice.do(t, "schedule "+text,
			chromedp.Click(chromedp.CSS(`#composer-main [data-act=schedule]`)),
			chromedp.WaitVisible(chromedp.CSS(`#dialog-body .sched-presets`)),
			chromedp.Click(chromedp.CSS(`#dialog-ok`)),
		)
	}
	schedule("see you at the cabin")
	alice.waitJS(t, "composer cleared, hint shown", `document.querySelector("#composer-main textarea").value === "" &&
		!document.querySelector("#composer-main .chat-scheduled").hidden &&
		document.querySelector("#composer-main .chat-scheduled").textContent.indexOf("1 scheduled message") >= 0 &&
		!document.getElementById("side-scheduled-btn").hidden && document.getElementById("side-scheduled-count").textContent === "1"`)
	alice.shot(t, "scheduled-composer")

	// The drawer decrypts it.
	alice.do(t, "open drawer", chromedp.Click(chromedp.CSS(`#composer-main .chat-scheduled [data-act=open-scheduled]`)))
	alice.waitJS(t, "drawer card", `Array.from(document.querySelectorAll("#scheduled-list .sched-card")).some(function (c) {
		return c.textContent.indexOf("see you at the cabin") >= 0 && c.textContent.indexOf("in 1 hour") < 0;
	})`)
	alice.shot(t, "scheduled-drawer")

	// Edit it.
	alice.do(t, "edit", chromedp.Click(chromedp.CSS(`#scheduled-list .sched-card [data-act=sched-edit]`)))
	alice.do(t, "new text",
		chromedp.WaitVisible(chromedp.CSS(`#dialog-body textarea[name=text]`)),
		chromedp.SetValue(chromedp.CSS(`#dialog-body textarea[name=text]`), "see you at the lake"),
		chromedp.Click(chromedp.CSS(`#dialog-ok`)),
	)
	alice.waitJS(t, "edited", `Array.from(document.querySelectorAll("#scheduled-list .sched-card .drawer-card-body")).some(function (b) {
		return b.textContent === "see you at the lake";
	})`)

	// Bob has seen nothing of it so far.
	bob.waitJS(t, "nothing yet", `!Array.from(document.querySelectorAll(".msg .msg-body")).some(function (b) { return b.textContent.indexOf("see you at the") >= 0; })`)

	// Send now.
	alice.do(t, "send now", chromedp.Click(chromedp.CSS(`#scheduled-list .sched-card [data-act=sched-send-now]`)))
	bob.waitText(t, "see you at the lake")
	alice.waitText(t, "see you at the lake")
	alice.waitJS(t, "list empty", `document.getElementById("side-scheduled-btn").hidden && document.querySelector("#composer-main .chat-scheduled").hidden`)

	// Schedule another and cancel it.
	alice.do(t, "close drawer", chromedp.Click(chromedp.CSS(`#scheduled-panel [data-act=close-drawer]`)))
	schedule("never mind")
	alice.waitJS(t, "second scheduled", `document.getElementById("side-scheduled-count").textContent === "1"`)
	alice.do(t, "open drawer again", chromedp.Click(chromedp.CSS(`#side-scheduled-btn`)))
	alice.do(t, "cancel",
		chromedp.WaitVisible(chromedp.CSS(`#scheduled-list .sched-card [data-act=sched-cancel]`)),
		chromedp.Click(chromedp.CSS(`#scheduled-list .sched-card [data-act=sched-cancel]`)),
		chromedp.WaitVisible(chromedp.CSS(`#dialog-ok`)),
		chromedp.Click(chromedp.CSS(`#dialog-ok`)),
	)
	alice.waitJS(t, "cancelled", `document.getElementById("side-scheduled-btn").hidden`)
	if _, err := chromedp.Run(bob.ctx, chromedp.Sleep(time.Second)); err != nil {
		t.Fatal(err)
	}
	bob.waitJS(t, "cancelled never arrives", `!Array.from(document.querySelectorAll(".msg .msg-body")).some(function (b) { return b.textContent.indexOf("never mind") >= 0; })`)

	for _, b := range []*browser{alice, bob} {
		if errs := b.errors(); len(errs) > 0 {
			t.Errorf("%s: JavaScript errors: %v", b.name, errs)
		}
	}
}

// User groups: alice (admin) creates @backend with bob; alice's @backend
// mention highlights bob's message; bob can't create groups (default
// setting) but can leave, after which @backend no longer mentions him.
func TestUserGroups(t *testing.T) {
	base := startServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	alice := newBrowser(t, ctx, "alice")
	bob := newBrowser(t, ctx, "bob")
	alice.register(t, base, "alice")
	bob.register(t, base, "bob")
	alice.post(t, "hello")
	bob.waitText(t, "hello")

	clickJS := func(b *browser, step, sel string) {
		b.waitJS(t, step, fmt.Sprintf(`(function () { var e = document.querySelector(%q); if (!e) return false; e.click(); return true; })()`, sel))
	}

	// Alice creates the group from the user menu.
	clickJS(alice, "open groups", `[data-act=open-groups]`)
	clickJS(alice, "new group", `#dialog-body [data-act=new-group]`)
	alice.do(t, "fill group",
		chromedp.WaitVisible(chromedp.CSS(`#dialog-body input[name=handle]`)),
		chromedp.SendKeys(chromedp.CSS(`#dialog-body input[name=handle]`), "backend"),
		chromedp.SendKeys(chromedp.CSS(`#dialog-body input[name=name]`), "Backend team"),
		chromedp.Click(chromedp.CSS(`#dialog-body input[name=member][value=bob]`)),
		chromedp.Click(chromedp.CSS(`#dialog-ok`)),
	)

	// Bob sees it, and can't create groups himself.
	clickJS(bob, "bob opens groups", `[data-act=open-groups]`)
	bob.waitJS(t, "bob sees @backend", `Array.from(document.querySelectorAll("#dialog-body .group-row")).some(function (r) {
		return r.textContent.indexOf("@backend") >= 0 && r.textContent.indexOf("Backend team") >= 0 && r.textContent.indexOf("you + 1") >= 0;
	}) && !document.querySelector("#dialog-body [data-act=new-group]") && document.querySelector("#dialog-body .groups-list").textContent.indexOf("Only admins") >= 0`)
	bob.shot(t, "groups-list")
	bob.do(t, "close", chromedp.KeyEvent(kb.Escape))

	// Autocomplete offers the group.
	alice.do(t, "type @back", chromedp.SendKeys(chromedp.CSS(`#composer-main textarea`), "@back"))
	alice.waitJS(t, "suggestion", `Array.from(document.querySelectorAll("#composer-main .chat-suggest *")).some(function (e) { return e.textContent.indexOf("Backend team") >= 0; })`)
	alice.shot(t, "groups-suggest")
	alice.do(t, "clear", chromedp.SetValue(chromedp.CSS(`#composer-main textarea`), ""))

	// A mention of the group is a mention of bob.
	alice.post(t, "@backend please review")
	bob.waitText(t, "please review")
	mentionedIn := func(text string) string {
		return fmt.Sprintf(`Array.from(document.querySelectorAll(".msg")).some(function (c) {
			var b = c.querySelector(".msg-body"); return b && b.textContent.indexOf(%q) >= 0 && c.classList.contains("mentioned") && !!b.querySelector(".mention.group.me");
		})`, text)
	}
	bob.waitJS(t, "bob is mentioned", mentionedIn("please review"))
	bob.shot(t, "groups-mention")

	// Bob opens the group from the chip and leaves.
	clickJS(bob, "chip", `.msg .mention.group`)
	clickJS(bob, "leave", `#dialog-body [data-act=leave-group]`)
	bob.do(t, "confirm leave", chromedp.WaitVisible(chromedp.CSS(`#dialog-ok`)), chromedp.Click(chromedp.CSS(`#dialog-ok`)))
	clickJS(alice, "alice opens groups", `[data-act=open-groups]`)
	alice.waitJS(t, "bob left", `Array.from(document.querySelectorAll("#dialog-body .group-row")).some(function (r) { return r.textContent.indexOf("just you") >= 0; })`)
	alice.do(t, "close", chromedp.KeyEvent(kb.Escape))
	alice.post(t, "@backend second round")
	bob.waitText(t, "second round")
	bob.waitJS(t, "no longer mentioned", fmt.Sprintf(`!(%s)`, mentionedIn("second round")))

	// Alice renames it; bob's list follows.
	clickJS(alice, "open groups again", `[data-act=open-groups]`)
	clickJS(alice, "open card", `#dialog-body .group-row`)
	clickJS(alice, "edit", `#dialog-body [data-act=edit-group]`)
	alice.do(t, "rename",
		chromedp.WaitVisible(chromedp.CSS(`#dialog-body input[name=name]`)),
		chromedp.SetValue(chromedp.CSS(`#dialog-body input[name=name]`), "Platform team"),
		chromedp.Click(chromedp.CSS(`#dialog-ok`)),
	)
	clickJS(bob, "bob opens groups again", `[data-act=open-groups]`)
	bob.waitJS(t, "renamed", `document.querySelector("#dialog-body .groups-list").textContent.indexOf("Platform team") >= 0`)

	for _, b := range []*browser{alice, bob} {
		if errs := b.errors(); len(errs) > 0 {
			t.Errorf("%s: JavaScript errors: %v", b.name, errs)
		}
	}
}

// TestBotCommandsAndButtons: a bot (pkg/client) registers /deploy; alice
// finds it in the composer, runs it, sees the bot's ephemeral reply (bob
// doesn't), and clicks Approve on the bot's message, which the bot updates.
func TestBotCommandsAndButtons(t *testing.T) {
	base, dir := startServerDir(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	alice := newBrowser(t, ctx, "alice")
	bob := newBrowser(t, ctx, "bob")
	alice.register(t, base, "alice")
	bob.register(t, base, "bob")
	alice.post(t, "hello")
	bob.waitText(t, "hello")

	// Seed the bot as the admin would, then run it with the Go SDK.
	d, err := db.Open(filepath.Join(dir, "hytte.db"))
	if err != nil {
		t.Fatal(err)
	}
	admin, err := d.UserByName("alice")
	if err != nil {
		t.Fatal(err)
	}
	_, tok, _, err := d.CreateBot("deploybot", "Deploy bot", "smoke", admin.ID, []int64{db.GeneralID})
	d.Close()
	if err != nil {
		t.Fatal(err)
	}
	id, _ := e2e.GenerateIdentity()
	bot, err := client.New(client.Config{Server: base, BotToken: tok, Identity: id})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bot.RegisterBotKeys(ctx, id, false); err != nil {
		t.Fatal(err)
	}
	if _, err := bot.RegisterCommands(ctx, []client.BotCommand{{Name: "deploy", Description: "Deploy a build", Usage: "<env>"}}); err != nil {
		t.Fatal(err)
	}
	bot.Handle(client.Handlers{
		Command: func(x *client.CommandCtx) {
			if err := x.Respond(ctx, "Deploying **"+x.Args+"**…", true); err != nil {
				t.Errorf("ephemeral: %v", err)
			}
			ui := &e2e.UI{Buttons: []e2e.UIButton{
				{ID: "approve", Label: "Approve", Style: "primary"},
				{ID: "deny", Label: "Deny", Style: "danger", Confirm: "Cancel this deploy?"},
			}}
			if _, err := x.Reply(ctx, e2e.MessagePayload{Text: "Deploy " + x.Args + " for @" + x.Invoker + ": waiting for approval", UI: ui}); err != nil {
				t.Errorf("reply: %v", err)
			}
		},
		Interaction: func(x *client.InteractionCtx) {
			if err := x.Update(ctx, "✅ "+x.Action+"d by @"+x.Invoker, nil); err != nil {
				t.Errorf("update: %v", err)
			}
		},
	})
	go bot.Run(ctx)
	if err := bot.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}

	// The browsers learn about the bot on reload; alice's shares #general's key with it.
	for _, b := range []*browser{alice, bob} {
		b.do(t, "reload", chromedp.Navigate(base+"/"), chromedp.WaitVisible(chromedp.CSS(`#composer-main textarea`)))
	}
	// The command is offered once the bot holds the key: retype until then.
	alice.waitJS(t, "command suggestion", `(function () {
		var ta = document.querySelector("#composer-main textarea");
		ta.focus(); ta.value = "/dep"; ta.setSelectionRange(4, 4);
		ta.dispatchEvent(new Event("input", { bubbles: true }));
		return Array.from(document.querySelectorAll("#composer-main .chat-suggest-item")).some(function (e) {
			return e.textContent.indexOf("/deploy <env>") >= 0 && e.textContent.indexOf("Deploy a build") >= 0;
		});
	})()`)
	alice.shot(t, "bot-suggest")
	alice.do(t, "clear", chromedp.SetValue(chromedp.CSS(`#composer-main textarea`), ""))

	alice.post(t, "/deploy prod")
	alice.waitJS(t, "ephemeral reply", `Array.from(document.querySelectorAll("#composer-main .ephemeral")).some(function (e) {
		return e.textContent.indexOf("Deploying prod") >= 0 && e.textContent.indexOf("Only visible to you") >= 0;
	})`)
	alice.waitJS(t, "buttons", `Array.from(document.querySelectorAll(".msg")).some(function (c) {
		return c.textContent.indexOf("waiting for approval") >= 0 && c.querySelectorAll(".msg-botui .botui-btn").length === 2;
	})`)
	alice.shot(t, "bot-ephemeral")
	bob.waitText(t, "waiting for approval")
	bob.waitJS(t, "bob sees the buttons, not the reply", `document.querySelectorAll(".msg-botui .botui-btn").length === 2 && !document.querySelector(".ephemeral") &&
		!Array.from(document.querySelectorAll(".msg-body")).some(function (b) { return b.textContent.indexOf("/deploy") >= 0 || b.textContent.indexOf("Deploying") >= 0; })`)

	// Deny asks first; cancelling sends nothing. Approve goes through.
	alice.do(t, "deny", chromedp.Click(chromedp.CSS(`.msg-botui .botui-danger`)))
	alice.do(t, "cancel deny", chromedp.WaitVisible(chromedp.CSS(`#dialog-ok`)), chromedp.KeyEvent(kb.Escape))
	alice.do(t, "approve", chromedp.Click(chromedp.CSS(`.msg-botui .botui-primary`)))
	for _, b := range []*browser{alice, bob} {
		b.waitText(t, "approved by @alice")
		b.waitJS(t, "buttons gone", `!document.querySelector(".msg-botui")`)
	}
	alice.shot(t, "bot-approved")

	// Dismiss clears the ephemeral replies.
	alice.waitJS(t, "dismiss all", `(function () {
		var b = document.querySelector("#composer-main [data-act=dismiss-ephemeral]");
		if (b) b.click();
		return !document.querySelector("#composer-main .ephemeral");
	})()`)
	if errs := alice.errors(); len(errs) > 0 {
		t.Fatalf("page errors: %v", errs)
	}
}

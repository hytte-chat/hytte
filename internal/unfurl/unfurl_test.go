package unfurl

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestParseYouTube(t *testing.T) {
	cases := []struct {
		in    string
		ok    bool
		id    string
		list  string
		start int
	}{
		{"https://www.youtube.com/watch?v=dQw4w9WgXcQ", true, "dQw4w9WgXcQ", "", 0},
		{"https://youtube.com/watch?v=dQw4w9WgXcQ&t=1m30s", true, "dQw4w9WgXcQ", "", 90},
		{"https://m.youtube.com/watch?v=dQw4w9WgXcQ&start=42", true, "dQw4w9WgXcQ", "", 42},
		{"https://youtu.be/dQw4w9WgXcQ?t=1h2m3s", true, "dQw4w9WgXcQ", "", 3723},
		{"https://youtu.be/dQw4w9WgXcQ?t=75s", true, "dQw4w9WgXcQ", "", 75},
		{"https://www.youtube.com/shorts/dQw4w9WgXcQ", true, "dQw4w9WgXcQ", "", 0},
		{"https://www.youtube.com/live/dQw4w9WgXcQ", true, "dQw4w9WgXcQ", "", 0},
		{"https://music.youtube.com/watch?v=dQw4w9WgXcQ&list=PL123abc", true, "dQw4w9WgXcQ", "PL123abc", 0},
		{"https://www.youtube.com/playlist?list=PLx0sYbCqOb8TBPRdmBHs5Iftvv9TPboYG", true, "", "PLx0sYbCqOb8TBPRdmBHs5Iftvv9TPboYG", 0},
		{"https://www.youtube.com/watch?v=tooShort", false, "", "", 0},
		{"https://www.youtube.com/watch?v=dQw4w9WgXcQ<script>", false, "", "", 0},
		{"https://www.youtube.com/@channel", false, "", "", 0},
		{"https://youtube.evil.com/watch?v=dQw4w9WgXcQ", false, "", "", 0},
		{"https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=garbage", true, "dQw4w9WgXcQ", "", 0},
	}
	for _, c := range cases {
		yt, ok := ParseYouTube(mustURL(t, c.in))
		if ok != c.ok || yt.ID != c.id || yt.List != c.list || yt.Start != c.start {
			t.Errorf("%s = %+v %v, want ok=%v id=%q list=%q start=%d", c.in, yt, ok, c.ok, c.id, c.list, c.start)
		}
	}
}

func TestFixers(t *testing.T) {
	cases := map[string]string{
		"https://www.instagram.com/reel/Cabc123/?igsh=x":      "https://fxinstagram.com/reel/Cabc123/?igsh=x",
		"https://instagram.com/p/Cxyz/":                       "https://fxinstagram.com/p/Cxyz/",
		"https://kkinstagram.com/reel/Dgd4abKxbmn":            "https://fxinstagram.com/reel/Dgd4abKxbmn",
		"https://x.com/jack/status/20":                        "https://fxtwitter.com/jack/status/20",
		"https://twitter.com/jack/status/20?s=46":             "https://fxtwitter.com/jack/status/20?s=46",
		"https://www.tiktok.com/@someone/video/7234567890123": "https://tnktok.com/@someone/video/7234567890123",
		"https://www.vxtiktok.com/@someone/video/723456789":   "https://tnktok.com/@someone/video/723456789",
		"https://www.reddit.com/r/golang/comments/abc/title/": "https://vxreddit.com/r/golang/comments/abc/title/",
		"https://bsky.app/profile/bsky.app/post/3kabc":        "https://fxbsky.app/profile/bsky.app/post/3kabc",
	}
	for in, want := range cases {
		f, ok := FixerFor(mustURL(t, in))
		if !ok || f.String() != want {
			t.Errorf("%s -> %v %v, want %s", in, f, ok, want)
		}
	}
	for _, in := range []string{"https://www.instagram.com/someone/", "https://x.com/jack", "https://www.reddit.com/r/golang/", "https://example.com/p/x"} {
		if f, ok := FixerFor(mustURL(t, in)); ok {
			t.Errorf("%s mapped to %v", in, f)
		}
	}
	if !IsFixer(mustURL(t, "https://www.kkinstagram.com/reel/x")) || IsFixer(mustURL(t, "https://example.com")) {
		t.Error("IsFixer")
	}
}

const fixerPage = `<!DOCTYPE html><html><head>
<meta charset="utf-8">
<title>ignored when og:title exists</title>
<meta property="og:site_name" content="Instagram">
<meta property="og:title" content="someone on Instagram">
<meta name="og:description" content="  a   reel
 with	whitespace ">
<meta property="og:image" content="/thumb.jpg">
<meta property="og:video" content="https://cdn.example/v.mp4">
<meta property="og:video:type" content="video/mp4">
<meta property="og:video:width" content="720">
<meta property="og:video:height" content="1280">
<meta name="twitter:image" content="0">
</head><body><meta property="og:title" content="from the body: ignored"></body></html>`

func TestParseMeta(t *testing.T) {
	m := ParseMeta(strings.NewReader(fixerPage), mustURL(t, "https://www.kkinstagram.com/reel/x"))
	want := Meta{
		Title: "someone on Instagram", Description: "a reel with whitespace", Site: "Instagram",
		Image: "https://www.kkinstagram.com/thumb.jpg", Video: "https://cdn.example/v.mp4", VideoType: "video/mp4",
		Width: 720, Height: 1280,
	}
	if m != want {
		t.Errorf("meta = %+v\nwant   %+v", m, want)
	}

	// FxTwitter: video via twitter:player:stream, and "0" on text-only posts.
	fxVideo := `<head>
<meta property="og:site_name" content="FixupX">
<meta property="og:title" content="Ada (@ada)">
<meta property="og:description" content="look at this clip">
<meta name="twitter:image" content="https://pbs.example/poster.jpg">
<meta name="twitter:player:stream" content="https://video.example/clip.mp4">
<meta name="twitter:player:stream:content_type" content="video/mp4">
<meta name="twitter:player:width" content="1280">
<meta name="twitter:player:height" content="720"></head>`
	m = ParseMeta(strings.NewReader(fxVideo), mustURL(t, "https://fxtwitter.com/ada/status/1"))
	if m.Site != "FixupX" || m.Image != "https://pbs.example/poster.jpg" || m.Video != "https://video.example/clip.mp4" || m.Width != 1280 || m.Height != 720 {
		t.Errorf("fxtwitter video = %+v", m)
	}
	fxText := `<head><meta property="og:title" content="Jack (@jack)"><meta property="og:description" content="just setting up my twttr"><meta name="twitter:image" content="0"></head>`
	m = ParseMeta(strings.NewReader(fxText), mustURL(t, "https://fxtwitter.com/jack/status/20"))
	if m.Title != "Jack (@jack)" || m.Image != "" || m.Video != "" {
		t.Errorf("fxtwitter text = %+v", m)
	}

	// An HTML player is not a playable file; junk image values are dropped;
	// <title> is the fallback; long values are capped.
	page := `<head><title>Plain &amp; simple</title>
<meta property="og:video" content="https://player.example/embed/1"><meta property="og:video:type" content="text/html">
<meta property="og:image" content="javascript:alert(1)">
<meta name="description" content="` + strings.Repeat("x", 1000) + `">`
	m = ParseMeta(strings.NewReader(page), mustURL(t, "https://example.com/"))
	if m.Title != "Plain & simple" || m.Video != "" || m.Image != "" || len([]rune(m.Description)) != 400 {
		t.Errorf("meta = %+v", m)
	}
}

func TestPublicIP(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "10.0.0.1", "172.16.5.5", "192.168.1.1", "169.254.169.254", "100.64.0.1",
		"0.0.0.0", "224.0.0.1", "255.255.255.255", "::1", "::", "fe80::1", "fc00::1", "fd12::1", "::ffff:127.0.0.1",
		"::ffff:10.0.0.1", "64:ff9b::a00:1", "2002:a00:1::1", "198.18.0.1"} {
		if PublicIP(netip.MustParseAddr(s)) {
			t.Errorf("%s counted as public", s)
		}
	}
	for _, s := range []string{"1.1.1.1", "8.8.8.8", "2606:4700::1111", "142.250.0.1"} {
		if !PublicIP(netip.MustParseAddr(s)) {
			t.Errorf("%s counted as private", s)
		}
	}
}

func TestFetcherGuard(t *testing.T) {
	f := NewFetcher()
	for _, s := range []string{"ftp://example.com/", "http://127.0.0.1/", "http://[::1]/", "http://169.254.169.254/latest/meta-data/",
		"http://10.0.0.1/", "http://localhost/", "http://app.localhost/", "http://user:pw@example.com/", "http://example.com:8080/", "javascript:alert(1)"} {
		if _, err := f.ParseURL(s); err == nil {
			t.Errorf("%s accepted", s)
		}
	}
	if _, err := f.ParseURL("https://example.com/a?b=c#frag"); err != nil {
		t.Errorf("public URL refused: %v", err)
	}
	// The dial guard checks the resolved address: names that resolve to
	// private addresses (and redirects to them) are refused on connect.
	for _, addr := range []string{"127.0.0.1:80", "10.1.2.3:443", "[::1]:443", "169.254.169.254:80", "93.184.216.34:8080"} {
		if err := f.control("tcp", addr, nil); !errors.Is(err, ErrBlocked) {
			t.Errorf("dial %s: %v", addr, err)
		}
	}
	if err := f.control("tcp", "93.184.216.34:443", nil); err != nil {
		t.Errorf("public dial refused: %v", err)
	}

	// A real request to a local server: blocked on connect, even by name.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "secret") }))
	defer srv.Close()
	f.AnyPort = true
	u := mustURL(t, strings.Replace(srv.URL, "127.0.0.1", "localhost", 1))
	u.Host = "localhost.:" + u.Port() // a trailing dot dodges the name check; the dial guard still applies
	if _, err := f.get(context.Background(), f.page, u, "*/*", nil); !errors.Is(err, ErrBlocked) {
		t.Errorf("local server reachable: %v", err)
	}

	// Redirect to a private address is blocked by CheckRedirect / dial guard.
	hop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer hop.Close()
	f2 := NewFetcher()
	f2.AnyPort = true
	// Simulate an allowed initial hop by letting CheckRedirect run on the target:
	req, _ := http.NewRequest("GET", "http://169.254.169.254/latest/meta-data/", nil)
	if err := f2.page.CheckRedirect(req, []*http.Request{req}); !errors.Is(err, ErrBlocked) {
		t.Errorf("redirect to link-local metadata allowed: %v", err)
	}
}

type memCache struct {
	mu sync.Mutex
	m  map[string]struct {
		data []byte
		ok   bool
		at   time.Time
	}
}

func (c *memCache) GetPreview(k string) ([]byte, bool, time.Time, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, found := c.m[k]
	return e.data, e.ok, e.at, found, nil
}

func (c *memCache) PutPreview(k string, data []byte, ok bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]struct {
			data []byte
			ok   bool
			at   time.Time
		}{}
	}
	c.m[k] = struct {
		data []byte
		ok   bool
		at   time.Time
	}{data, ok, time.Now()}
	return nil
}

// testService talks to local test servers (guard relaxed).
func testService(t *testing.T) (*Service, *httptest.Server, *int) {
	t.Helper()
	hits := new(int)
	png := []byte("\x89PNG\r\n\x1a\nfake")
	mux := http.NewServeMux()
	mux.HandleFunc("/article", func(w http.ResponseWriter, r *http.Request) {
		*hits++
		if r.Header.Get("User-Agent") != UserAgent {
			t.Errorf("user agent %q", r.Header.Get("User-Agent"))
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<head><meta property="og:title" content="An article"><meta property="og:image" content="/img.png"></head>`)
	})
	mux.HandleFunc("/empty", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<head></head><body>nothing</body>`)
	})
	mux.HandleFunc("/img.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(png)
	})
	mux.HandleFunc("/big.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Content-Length", fmt.Sprint(maxImage+1))
		w.WriteHeader(200)
	})
	mux.HandleFunc("/page.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<script>alert(1)</script>")
	})
	mux.HandleFunc("/v.mp4", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeContent(w, r, "v.mp4", time.Time{}, strings.NewReader("0123456789"))
	})
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/article", http.StatusFound)
	})
	mux.HandleFunc("/huge", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<head><meta property="og:title" content="Capped">`)
		w.Write([]byte(strings.Repeat(" ", maxHTML)))
		fmt.Fprint(w, `<meta property="og:description" content="past 512 KiB"></head>`)
	})
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	s := New(&memCache{}, []byte("0123456789abcdef0123456789abcdef"))
	s.Fetch.AllowPrivate, s.Fetch.AnyPort = true, true
	return s, srv, hits
}

func TestUnfurl(t *testing.T) {
	s, srv, hits := testService(t)
	ctx := context.Background()

	p, err := s.Unfurl(ctx, 1, srv.URL+"/redirect")
	if err != nil || p.Kind != "card" || p.Title != "An article" || p.URL != srv.URL+"/redirect" {
		t.Fatalf("card = %+v, %v", p, err)
	}
	// HYT-10: unfurl image URL is short-lived and bound to requesting user (uid=1).
	pu, err := url.Parse(p.Image)
	if err != nil || pu.Path != ProxyPath || !s.verifyProxy(pu.Query(), 1) {
		t.Errorf("image = %q, want valid user-bound v2 proxy URL for uid 1", p.Image)
	}
	if s.verifyProxy(pu.Query(), 2) {
		t.Errorf("user-bound v2 proxy URL must not validate for another user")
	}
	if _, err := s.Unfurl(ctx, 1, srv.URL+"/redirect"); err != nil || *hits != 1 {
		t.Errorf("cached unfurl: hits=%d %v", *hits, err)
	}
	if p, err := s.Unfurl(ctx, 1, srv.URL+"/img.png"); err != nil || p.Kind != "image" {
		t.Errorf("direct image = %+v, %v", p, err)
	}
	if _, err := s.Unfurl(ctx, 1, srv.URL+"/empty"); !errors.Is(err, ErrBadContent) {
		t.Errorf("nothing to show: %v", err)
	}
	if p, err := s.Unfurl(ctx, 1, srv.URL+"/huge"); err != nil || p.Title != "Capped" || p.Description != "" {
		t.Errorf("512 KiB HTML cap = %+v, %v", p, err)
	}
	shortCtx, cancel := context.WithTimeout(ctx, 80*time.Millisecond)
	defer cancel()
	if _, err := s.Unfurl(shortCtx, 1, srv.URL+"/slow"); err == nil {
		t.Error("slow upstream did not time out")
	}
	// Rate limit: 20 per minute per user.
	for i := 0; i < 20; i++ {
		s.Unfurl(ctx, 2, srv.URL+"/article")
	}
	if _, err := s.Unfurl(ctx, 2, srv.URL+"/article"); !errors.Is(err, ErrRateLimited) {
		t.Errorf("21st unfurl: %v", err)
	}
	if _, err := s.Unfurl(ctx, 3, srv.URL+"/article"); err != nil {
		t.Errorf("other user limited too: %v", err)
	}
}

func TestProxy(t *testing.T) {
	s, srv, _ := testService(t)
	get := func(path string, hdr ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		if len(hdr) == 2 {
			r.Header.Set(hdr[0], hdr[1])
		}
		w := httptest.NewRecorder()
		s.ServeProxy(w, r, 1)
		return w
	}

	pu := func(u string) string { return s.ProxyURLFor(1, u, time.Minute) }
	w := get(pu(srv.URL + "/img.png"))
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("X-Content-Type-Options") != "nosniff" ||
		!strings.HasPrefix(w.Body.String(), "\x89PNG") {
		t.Errorf("image: %d %v %q", w.Code, w.Header(), w.Body.String())
	}
	tampered := strings.Replace(pu(srv.URL+"/img.png"), "img.png", "page.html", 1)
	if w := get(tampered); w.Code != 403 {
		t.Errorf("tampered URL: %d", w.Code)
	}
	if w := get(ProxyPath + "?u=" + url.QueryEscape(srv.URL+"/img.png")); w.Code != 403 {
		t.Errorf("unsigned URL: %d", w.Code)
	}
	if w := get(pu(srv.URL + "/page.html")); w.Code != 415 {
		t.Errorf("HTML through the proxy: %d", w.Code)
	}
	if w := get(pu(srv.URL + "/big.png")); w.Code != 413 {
		t.Errorf("oversized image: %d", w.Code)
	}
	w = get(pu(srv.URL+"/v.mp4"), "Range", "bytes=2-5")
	if w.Code != 206 || w.Body.String() != "2345" || w.Header().Get("Content-Type") != "video/mp4" || w.Header().Get("Content-Range") != "bytes 2-5/10" {
		t.Errorf("video range: %d %q %v", w.Code, w.Body.String(), w.Header())
	}

	// Legacy non-expiring v1 links and other users' links are refused.
	v1 := ProxyPath + "?u=" + url.QueryEscape(srv.URL+"/img.png") + "&s=AAAAAAAAAAAAAAAAAAAAAAAA"
	if w := get(v1); w.Code != 403 {
		t.Errorf("v1 link: %d", w.Code)
	}
	if w := get(s.ProxyURLFor(2, srv.URL+"/img.png", time.Minute)); w.Code != 403 {
		t.Errorf("other user's link: %d", w.Code)
	}
	if w := get(s.ProxyURLFor(1, srv.URL+"/img.png", -time.Minute)); w.Code != 403 {
		t.Errorf("expired link: %d", w.Code)
	}

	// With the guard on, a signed URL to a private address is still refused.
	s.Fetch.AllowPrivate = false
	if w := get(pu(srv.URL + "/img.png")); w.Code != 403 {
		t.Errorf("private address via proxy: %d", w.Code)
	}
}

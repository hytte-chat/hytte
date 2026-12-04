package unfurl

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html/charset"
)

const (
	maxHTML    = 512 << 10 // bytes of a page read for its <head>
	maxImage   = 16 << 20  // proxied image
	maxVideo   = 1 << 30   // proxied video response
	cacheOK    = 24 * time.Hour
	cacheError = time.Hour

	// ProxyPath is where Service.ServeProxy is mounted.
	ProxyPath = "/media/p"
)

// Preview is what the browser gets for a link. Image and Video are signed
// proxy paths on this server; the sender's browser fetches the image once,
// encrypts it and attaches it to the message.
type Preview struct {
	URL         string `json:"url"`
	Kind        string `json:"kind"` // "youtube" | "media" | "image" | "card"
	Site        string `json:"site,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Image       string `json:"image,omitempty"`
	Video       string `json:"video,omitempty"`
	VideoType   string `json:"videoType,omitempty"`
	Width       int    `json:"width,omitempty"`
	Height      int    `json:"height,omitempty"`
	YouTube     string `json:"youtube,omitempty"`
	List        string `json:"list,omitempty"`
	Start       int    `json:"start,omitempty"`
}

// Cache stores unfurl results (negative ones too).
type Cache interface {
	GetPreview(key string) (data []byte, ok bool, fetched time.Time, found bool, err error)
	PutPreview(key string, data []byte, ok bool) error
}

// Service unfurls links and proxies their media.
type Service struct {
	Fetch *Fetcher
	cache Cache
	key   []byte

	unfurlLimit *limiter
	proxyLimit  *limiter
	pages       chan struct{} // concurrent page fetches
	streams     chan struct{} // concurrent proxied responses
	streamMu    sync.Mutex
	userStreams map[int64]chan struct{} // per-user stream semaphores (HYT-13)
}

const (
	maxStreamsPerUser = 8
	streamWaitTimeout = 5 * time.Second
	streamIdleTimeout = 15 * time.Second
	streamMaxDuration = 30 * time.Minute
	streamMinBPS      = 4096 // 4 KiB/s minimum average throughput after 30s
	streamGraceWindow = 30 * time.Second
)

// New returns a Service. key signs proxy URLs (32 random bytes, kept).
func New(cache Cache, key []byte) *Service {
	return &Service{
		Fetch:       NewFetcher(),
		cache:       cache,
		key:         key,
		unfurlLimit: newLimiter(20, time.Minute),
		proxyLimit:  newLimiter(120, time.Minute),
		pages:       make(chan struct{}, 8),
		streams:     make(chan struct{}, 64),
		userStreams: map[int64]chan struct{}{},
	}
}

var ErrRateLimited = errors.New("too many link previews, try again in a minute")

// Unfurl previews raw for userID.
func (s *Service) Unfurl(ctx context.Context, userID int64, raw string) (Preview, error) {
	u, err := s.Fetch.ParseURL(raw)
	if err != nil {
		return Preview{}, err
	}
	if !s.unfurlLimit.allow(userID) {
		return Preview{}, ErrRateLimited
	}
	target := u
	if f, ok := FixerFor(u); ok {
		target = f
	}
	key := cacheKey(target.String())
	var p Preview
	if data, ok, at, found, err := s.cache.GetPreview(key); err == nil && found {
		age := time.Since(at)
		if !ok && age < cacheError {
			return Preview{}, ErrBadContent
		}
		if ok && age < cacheOK && json.Unmarshal(data, &p) == nil {
			return s.signed(raw, p, userID), nil
		}
	}

	select {
	case s.pages <- struct{}{}:
		defer func() { <-s.pages }()
	case <-ctx.Done():
		return Preview{}, ctx.Err()
	}
	p, err = s.fetch(ctx, u)
	if err != nil {
		if errors.Is(err, ErrBadContent) || errors.Is(err, ErrBlocked) || errors.Is(err, ErrBadURL) {
			_ = s.cache.PutPreview(key, nil, false)
		}
		return Preview{}, err
	}
	if data, err := json.Marshal(p); err == nil {
		_ = s.cache.PutPreview(key, data, true)
	}
	return s.signed(raw, p, userID), nil
}

func (s *Service) fetch(ctx context.Context, u *url.URL) (Preview, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	if yt, ok := ParseYouTube(u); ok {
		p := Preview{Kind: "youtube", Site: "YouTube", YouTube: yt.ID, List: yt.List, Start: yt.Start}
		// Title and (for playlists) the thumbnail from the page; best effort.
		if m, _, err := s.page(ctx, u); err == nil {
			p.Title, p.Description = m.Title, m.Description
			if yt.ID == "" {
				p.Image = m.Image
			}
		}
		if yt.ID != "" {
			p.Image = "https://i.ytimg.com/vi/" + yt.ID + "/hqdefault.jpg"
		}
		return p, nil
	}

	target, fixer := u, IsFixer(u)
	if f, ok := FixerFor(u); ok {
		target, fixer = f, true
	}
	m, image, err := s.page(ctx, target)
	if err != nil {
		return Preview{}, err
	}
	if image != "" {
		return Preview{Kind: "image", Image: image}, nil
	}
	p := Preview{
		Site: m.Site, Title: m.Title, Description: m.Description, Image: m.Image,
		Video: m.Video, VideoType: m.VideoType, Width: m.Width, Height: m.Height,
	}
	if p.Site == "" {
		p.Site = bareHost(u)
	}
	switch {
	case p.Video != "":
		p.Kind = "media"
	case fixer && p.Image != "":
		p.Kind = "media" // an image post
	case p.Title != "" || p.Description != "" || p.Image != "":
		p.Kind = "card"
	default:
		return Preview{}, ErrBadContent
	}
	return p, nil
}

// page fetches u. For HTML it returns the page's Meta; for an image it
// returns the final image URL instead.
func (s *Service) page(ctx context.Context, u *url.URL) (Meta, string, error) {
	resp, err := s.Fetch.get(ctx, s.Fetch.page, u, "text/html,application/xhtml+xml;q=0.9,image/*;q=0.8", nil)
	if err != nil {
		return Meta{}, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Meta{}, "", ErrBadContent
	}
	ct := resp.Header.Get("Content-Type")
	mt, _, _ := mime.ParseMediaType(ct)
	if imageTypes[mt] {
		return Meta{}, resp.Request.URL.String(), nil
	}
	if mt != "text/html" && mt != "application/xhtml+xml" {
		return Meta{}, "", ErrBadContent
	}
	body, err := charset.NewReader(io.LimitReader(resp.Body, maxHTML), ct)
	if err != nil {
		body = io.LimitReader(resp.Body, maxHTML)
	}
	return ParseMeta(body, resp.Request.URL), "", nil
}

func (s *Service) signed(raw string, p Preview, userID int64) Preview {
	p.URL = raw
	if p.Image != "" {
		// Short-lived, user-bound URL for the sender to fetch & encrypt the thumbnail (HYT-10).
		p.Image = s.ProxyURLFor(userID, p.Image, 5*time.Minute)
	}
	// p.Video stays as the raw https:// URL; readers request a short-lived
	// user-bound proxy URL via POST /media/sign when they press play (HYT-10).
	return p
}

func cacheKey(u string) string {
	h := sha256.Sum256([]byte(u))
	return hex.EncodeToString(h[:])
}

func (s *Service) sig(u string) string {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte("hytte/media/v1|" + u))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil)[:18])
}

func (s *Service) sigV2(userID, exp int64, u string) string {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte("hytte/media/v2|" + strconv.FormatInt(userID, 10) + "|" + strconv.FormatInt(exp, 10) + "|" + u))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil)[:18])
}

// ProxyURL is the legacy v1 signed proxy path for a media URL.
func (s *Service) ProxyURL(u string) string {
	return ProxyPath + "?u=" + url.QueryEscape(u) + "&s=" + s.sig(u)
}

// ProxyURLFor returns a short-lived, user-bound signed proxy URL (HYT-10).
func (s *Service) ProxyURLFor(userID int64, u string, ttl time.Duration) string {
	exp := time.Now().Add(ttl).Unix()
	return ProxyPath + "?u=" + url.QueryEscape(u) +
		"&uid=" + strconv.FormatInt(userID, 10) +
		"&exp=" + strconv.FormatInt(exp, 10) +
		"&s=" + s.sigV2(userID, exp, u)
}

func (s *Service) verifyProxy(q url.Values, userID int64) bool {
	raw := q.Get("u")
	got := q.Get("s")
	if raw == "" || got == "" {
		return false
	}
	if uidStr, expStr := q.Get("uid"), q.Get("exp"); uidStr != "" || expStr != "" {
		uid, err1 := strconv.ParseInt(uidStr, 10, 64)
		exp, err2 := strconv.ParseInt(expStr, 10, 64)
		if err1 != nil || err2 != nil || uid != userID || time.Now().Unix() > exp {
			return false
		}
		return hmac.Equal([]byte(got), []byte(s.sigV2(uid, exp, raw)))
	}
	// Legacy v1 fallback so historical encrypted video previews keep playing.
	return hmac.Equal([]byte(got), []byte(s.sig(raw)))
}

func (s *Service) acquireStream(ctx context.Context, userID int64) (func(), bool) {
	s.streamMu.Lock()
	usem := s.userStreams[userID]
	if usem == nil {
		usem = make(chan struct{}, maxStreamsPerUser)
		s.userStreams[userID] = usem
	}
	s.streamMu.Unlock()

	timer := time.NewTimer(streamWaitTimeout)
	defer timer.Stop()
	select {
	case usem <- struct{}{}:
	case <-ctx.Done():
		return nil, false
	case <-timer.C:
		return nil, false
	}

	select {
	case s.streams <- struct{}{}:
		return func() {
			<-s.streams
			<-usem
		}, true
	case <-ctx.Done():
		<-usem
		return nil, false
	case <-timer.C:
		<-usem
		return nil, false
	}
}

// pacedReader aborts slow-drip upstreams via an idle-read timeout and a
// minimum average throughput check (HYT-13).
type pacedReader struct {
	rc    io.ReadCloser
	timer *time.Timer
	start time.Time
	total int64
}

func newPacedReader(rc io.ReadCloser) *pacedReader {
	pr := &pacedReader{rc: rc, start: time.Now()}
	pr.timer = time.AfterFunc(streamIdleTimeout, func() { _ = rc.Close() })
	return pr
}

func (p *pacedReader) Read(b []byte) (int, error) {
	p.timer.Reset(streamIdleTimeout)
	n, err := p.rc.Read(b)
	p.total += int64(n)
	if elapsed := time.Since(p.start); elapsed > streamGraceWindow {
		if float64(p.total)/elapsed.Seconds() < streamMinBPS {
			_ = p.rc.Close()
			return n, errors.New("upstream too slow")
		}
	}
	return n, err
}

func (p *pacedReader) Close() error {
	p.timer.Stop()
	return p.rc.Close()
}

var imageTypes = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true, "image/avif": true,
}

var videoTypes = map[string]bool{
	"video/mp4": true, "video/webm": true, "video/quicktime": true,
}

var rangeRE = regexp.MustCompile(`^bytes=\d*-\d*$`)

// ServeProxy streams a signed media URL: raster images and video files only,
// with Range passthrough so video can seek.
func (s *Service) ServeProxy(w http.ResponseWriter, r *http.Request, userID int64) {
	if !s.verifyProxy(r.URL.Query(), userID) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	raw := r.URL.Query().Get("u")
	u, err := s.Fetch.ParseURL(raw)
	if err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if !s.proxyLimit.allow(userID) {
		http.Error(w, ErrRateLimited.Error(), http.StatusTooManyRequests)
		return
	}
	release, ok := s.acquireStream(r.Context(), userID)
	if !ok {
		http.Error(w, "busy", http.StatusServiceUnavailable)
		return
	}
	defer release()

	ctx, cancel := context.WithTimeout(r.Context(), streamMaxDuration)
	defer cancel()

	hdr := http.Header{}
	if rg := r.Header.Get("Range"); rg != "" && rangeRE.MatchString(rg) {
		hdr.Set("Range", rg)
	}
	resp, err := s.Fetch.get(ctx, s.Fetch.media, u, "image/*,video/*;q=0.9", hdr)
	if err != nil {
		http.Error(w, "upstream unavailable", http.StatusBadGateway)
		return
	}
	paced := newPacedReader(resp.Body)
	defer paced.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		http.Error(w, "upstream error", http.StatusBadGateway)
		return
	}
	mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if mt == "application/octet-stream" || mt == "binary/octet-stream" || mt == "" {
		switch p := strings.ToLower(resp.Request.URL.Path); {
		case strings.HasSuffix(p, ".mp4"):
			mt = "video/mp4"
		case strings.HasSuffix(p, ".webm"):
			mt = "video/webm"
		}
	}
	limit := int64(maxVideo)
	switch {
	case imageTypes[mt]:
		limit = maxImage
	case videoTypes[mt]:
	default:
		http.Error(w, ErrBadContent.Error(), http.StatusUnsupportedMediaType)
		return
	}
	if resp.ContentLength > limit {
		http.Error(w, ErrTooLarge.Error(), http.StatusRequestEntityTooLarge)
		return
	}

	h := w.Header()
	h.Set("Content-Type", mt)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cache-Control", "private, max-age=86400")
	if resp.ContentLength >= 0 {
		h.Set("Content-Length", strconv.FormatInt(resp.ContentLength, 10))
	}
	for _, k := range []string{"Content-Range", "Accept-Ranges", "Last-Modified", "ETag"} {
		if v := resp.Header.Get(k); v != "" {
			h.Set(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	if _, err := io.Copy(w, io.LimitReader(paced, limit)); err != nil && r.Context().Err() == nil {
		log.Printf("media proxy: %v", err)
	}
}

// limiter allows n events per window per user.
type limiter struct {
	mu     sync.Mutex
	n      int
	window time.Duration
	start  time.Time
	counts map[int64]int
}

func newLimiter(n int, window time.Duration) *limiter {
	return &limiter{n: n, window: window, counts: map[int64]int{}}
}

func (l *limiter) allow(id int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now := time.Now(); now.Sub(l.start) >= l.window {
		l.start, l.counts = now, map[int64]int{}
	}
	if l.counts[id] >= l.n {
		return false
	}
	l.counts[id]++
	return true
}

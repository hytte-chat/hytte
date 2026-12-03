package unfurl

import (
	"io"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Meta is what a page says about itself in <head>.
type Meta struct {
	Title, Description, Site string
	Image                    string // absolute http(s) URL
	Video, VideoType         string // a playable file (not an HTML player)
	Width, Height            int
}

// ParseMeta reads the OpenGraph/Twitter tags and <title> of an HTML page.
// base resolves relative URLs. Everything is treated as untrusted text.
func ParseMeta(r io.Reader, base *url.URL) Meta {
	tags := map[string]string{}
	var title strings.Builder
	inTitle := false
	z := html.NewTokenizer(r)
loop:
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			break loop
		case html.StartTagToken, html.SelfClosingTagToken:
			name, hasAttr := z.TagName()
			switch atom.Lookup(name) {
			case atom.Body:
				break loop
			case atom.Title:
				inTitle = tt == html.StartTagToken
			case atom.Meta:
				var key, content string
				hasContent := false
				for hasAttr {
					var k, v []byte
					k, v, hasAttr = z.TagAttr()
					switch string(k) {
					case "property", "name":
						if key == "" {
							key = strings.ToLower(strings.TrimSpace(string(v)))
						}
					case "content":
						content, hasContent = string(v), true
					}
				}
				if key != "" && hasContent {
					if _, seen := tags[key]; !seen {
						tags[key] = strings.TrimSpace(content)
					}
				}
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			switch atom.Lookup(name) {
			case atom.Head:
				break loop
			case atom.Title:
				inTitle = false
			}
		case html.TextToken:
			if inTitle && title.Len() < 1000 {
				title.Write(z.Text())
			}
		}
	}

	first := func(keys ...string) string {
		for _, k := range keys {
			if v := tags[k]; v != "" {
				return v
			}
		}
		return ""
	}
	m := Meta{
		Title:       clean(first("og:title", "twitter:title"), 200),
		Description: clean(first("og:description", "twitter:description", "description"), 400),
		Site:        clean(first("og:site_name", "application-name"), 80),
	}
	if m.Title == "" {
		m.Title = clean(title.String(), 200)
	}
	firstURL := func(keys ...string) string {
		for _, k := range keys {
			if u := absURL(base, tags[k]); u != "" {
				return u
			}
		}
		return ""
	}
	m.Image = firstURL("og:image:secure_url", "og:image", "og:image:url", "twitter:image", "twitter:image:src")

	// A playable file: og:video unless it's an HTML player page.
	vtype := strings.ToLower(first("og:video:type"))
	for _, k := range []string{"og:video:secure_url", "og:video", "og:video:url", "twitter:player:stream"} {
		v := absURL(base, tags[k])
		if v == "" {
			continue
		}
		t := vtype
		if k == "twitter:player:stream" {
			t = strings.ToLower(tags["twitter:player:stream:content_type"])
		}
		if t == "text/html" || (t != "" && !strings.HasPrefix(t, "video/")) {
			continue
		}
		m.Video, m.VideoType = v, t
		break
	}
	if m.Video != "" {
		m.Width = dim(first("og:video:width", "twitter:player:width"))
		m.Height = dim(first("og:video:height", "twitter:player:height"))
	}
	if m.Width == 0 || m.Height == 0 {
		m.Width, m.Height = dim(tags["og:image:width"]), dim(tags["og:image:height"])
	}
	return m
}

// clean collapses whitespace, drops control characters and caps the length.
func clean(s string, max int) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\f' || r == '\v' || r < 0x20 || r == 0x7f
	}), " ")
	if utf8.RuneCountInString(s) > max {
		r := []rune(s)
		s = strings.TrimSpace(string(r[:max-1])) + "…"
	}
	return s
}

func absURL(base *url.URL, s string) string {
	s = strings.TrimSpace(s)
	if s == "" || s == "0" || len(s) > 2048 {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	if base != nil {
		u = base.ResolveReference(u)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return ""
	}
	return u.String()
}

func dim(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n <= 0 || n > 10000 {
		return 0
	}
	return n
}

package unfurl

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// YouTube is a parsed YouTube link.
type YouTube struct {
	ID    string // video, 11 characters (empty for a playlist link)
	List  string // playlist
	Start int    // seconds
}

var (
	ytIDRE   = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
	ytListRE = regexp.MustCompile(`^[A-Za-z0-9_-]{2,64}$`)
	ytTimeRE = regexp.MustCompile(`^(?:(\d+)h)?(?:(\d+)m)?(?:(\d+)s?)?$`)
)

// ParseYouTube recognizes YouTube video, shorts, live, embed and playlist
// links. The same rules are in static/js/media.js.
func ParseYouTube(u *url.URL) (YouTube, bool) {
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	host = strings.TrimPrefix(host, "m.")
	q := u.Query()
	var yt YouTube
	switch host {
	case "youtu.be":
		yt.ID = strings.Trim(u.Path, "/")
	case "youtube.com", "music.youtube.com", "youtube-nocookie.com":
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		switch {
		case parts[0] == "watch":
			yt.ID = q.Get("v")
		case len(parts) == 2 && (parts[0] == "shorts" || parts[0] == "live" || parts[0] == "embed" || parts[0] == "v"):
			yt.ID = parts[1]
		case parts[0] == "playlist":
		default:
			return YouTube{}, false
		}
	default:
		return YouTube{}, false
	}
	if l := q.Get("list"); ytListRE.MatchString(l) {
		yt.List = l
	}
	if yt.ID != "" && !ytIDRE.MatchString(yt.ID) {
		return YouTube{}, false
	}
	if yt.ID == "" && yt.List == "" {
		return YouTube{}, false
	}
	t := q.Get("t")
	if t == "" {
		t = q.Get("start")
	}
	yt.Start = parseYTTime(t)
	return yt, true
}

func parseYTTime(s string) int {
	m := ytTimeRE.FindStringSubmatch(s)
	if s == "" || m == nil {
		return 0
	}
	n := func(i int) int { v, _ := strconv.Atoi(m[i]); return v }
	t := n(1)*3600 + n(2)*60 + n(3)
	if t > 24*3600 {
		return 0
	}
	return t
}

// fixers are "embed fixer" hosts: they answer link-preview bots with
// OpenGraph tags that point at the post's actual video or image. Fixers come
// and go; extend this table as needed.
var fixers = map[string]bool{
	"fxinstagram.com": true, "oginstagram.com": true, "kkinstagram.com": true, "ddinstagram.com": true, "instagramez.com": true, "uuinstagram.com": true, "eeinstagram.com": true,
	"fxtwitter.com": true, "vxtwitter.com": true, "fixupx.com": true, "fixvx.com": true, "twittpr.com": true,
	"vxreddit.com": true, "rxddit.com": true, "redditez.com": true,
	"tnktok.com": true, "vxtiktok.com": true, "tiktxk.com": true,
	"fxbsky.app": true, "bskyx.app": true,
}

// originals maps a social site (and defunct/broken fixer mirrors people may
// paste out of habit) to a working fixer used to preview its posts.
var originals = []struct {
	hosts []string
	path  *regexp.Regexp
	fixer string
}{
	{
		[]string{"instagram.com", "kkinstagram.com", "ddinstagram.com", "instagramez.com", "uuinstagram.com", "eeinstagram.com"},
		regexp.MustCompile(`^/(?:[A-Za-z0-9._]+/)?(p|reel|reels|tv)/[A-Za-z0-9_-]+`),
		"fxinstagram.com",
	},
	{
		[]string{"x.com", "twitter.com", "mobile.twitter.com", "mobile.x.com"},
		regexp.MustCompile(`^/[A-Za-z0-9_]+/status/\d+`),
		"fxtwitter.com",
	},
	{
		[]string{"tiktok.com", "vm.tiktok.com", "vt.tiktok.com", "vxtiktok.com", "tiktxk.com"},
		regexp.MustCompile(`^/(@[^/]+/video/\d+|t/[A-Za-z0-9]+|[A-Za-z0-9]+/?$)`),
		"tnktok.com",
	},
	{
		[]string{"reddit.com", "old.reddit.com", "new.reddit.com", "rxddit.com"},
		regexp.MustCompile(`^/r/[^/]+/(comments|s)/`),
		"vxreddit.com",
	},
	{
		[]string{"bsky.app"},
		regexp.MustCompile(`^/profile/[^/]+/post/[A-Za-z0-9]+`),
		"fxbsky.app",
	},
}

func bareHost(u *url.URL) string {
	return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
}

// IsFixer reports whether u is on an embed-fixer host.
func IsFixer(u *url.URL) bool { return fixers[bareHost(u)] }

// FixerFor returns the fixer URL to preview an original social post with
// (D5.2); ok is false for any other link.
func FixerFor(u *url.URL) (*url.URL, bool) {
	h := bareHost(u)
	for _, o := range originals {
		for _, oh := range o.hosts {
			if h == oh && o.path.MatchString(u.Path) {
				f := *u
				f.Scheme, f.Host, f.User = "https", o.fixer, nil
				return &f, true
			}
		}
	}
	return nil, false
}

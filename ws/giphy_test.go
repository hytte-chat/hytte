package ws

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func mockGiphy(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewTLSServer(handler)
	oldURL, oldClient := giphySearchURL, giphyHTTP
	giphySearchURL, giphyHTTP = srv.URL, srv.Client()
	t.Cleanup(func() {
		srv.Close()
		giphySearchURL, giphyHTTP = oldURL, oldClient
	})
}

func TestFetchGiphy(t *testing.T) {
	const gif = "https://media2.giphy.com/media/abc/200.gif?cid=1&rid=200.gif"
	mockGiphy(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("api_key") != "k" || r.URL.Query().Get("q") != "cat" {
			http.Error(w, "bad", http.StatusUnauthorized)
			return
		}
		fmt.Fprintf(w, `{"data":[{"images":{"fixed_height":{"url":%q}}}]}`, gif)
	})

	got, err := fetchGiphy(context.Background(), "k", "cat")
	if err != nil || got != gif {
		t.Fatalf("fetchGiphy = %q, %v; want %q", got, err, gif)
	}
	if _, err := fetchGiphy(context.Background(), "wrong", "cat"); err == nil || strings.Contains(err.Error(), "wrong") {
		t.Fatalf("expected HTTP error without leaking the key, got %v", err)
	}
	if _, err := fetchGiphy(context.Background(), "k", ""); err == nil {
		t.Fatal("expected usage error for empty query")
	}
}

func TestFetchGiphyRejectsForeignURLs(t *testing.T) {
	for _, bad := range []string{"http://media.giphy.com/x.gif", "https://evil.example/x.gif", "https://giphy.com.evil.example/x.gif", "javascript:alert(1)"} {
		mockGiphy(t, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"data":[{"images":{"fixed_height":{"url":%q}}}]}`, bad)
		})
		if _, err := fetchGiphy(context.Background(), "k", "cat"); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	mockGiphy(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"data":[]}`) })
	if _, err := fetchGiphy(context.Background(), "k", "zzz"); err != errNoGif {
		t.Errorf("empty result: got %v, want errNoGif", err)
	}
}

func TestParseGiphyCommand(t *testing.T) {
	cases := map[string]struct {
		q  string
		ok bool
	}{
		"/giphy cat":           {"cat", true},
		"  /giphy  funny dog ": {"funny dog", true},
		"/giphycat":            {"", false},
		"hello /giphy cat":     {"", false},
		"ENC:abc":              {"", false},
	}
	for in, want := range cases {
		q, ok := parseGiphyCommand(in)
		if q != want.q || ok != want.ok {
			t.Errorf("parseGiphyCommand(%q) = %q, %v", in, q, ok)
		}
	}
	if md := giphyMarkdown("a]b[c", "https://media.giphy.com/x.gif"); md != "![giphy: abc](https://media.giphy.com/x.gif)" {
		t.Errorf("giphyMarkdown = %q", md)
	}
}

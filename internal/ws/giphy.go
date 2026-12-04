package ws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	maxGiphyQuery   = 100
	defaultGiphyNum = 12
)

// giphySearchURL is a variable so tests can point it at a mock server.
var giphySearchURL = "https://api.giphy.com/v1/gifs/search"

var errNoGif = errors.New("no GIF found")

var giphyHTTP = &http.Client{Timeout: 8 * time.Second}

// GiphyItem is one matching GIF returned to the sender's picker modal.
type GiphyItem struct {
	URL          string `json:"url"`
	Preview      string `json:"preview"`
	ProxyURL     string `json:"proxyUrl,omitempty"`
	FullProxyURL string `json:"fullProxyUrl,omitempty"`
	Title        string `json:"title,omitempty"`
	Markdown     string `json:"markdown"`
}

func validGiphyURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && (u.Hostname() == "giphy.com" || strings.HasSuffix(u.Hostname(), ".giphy.com"))
}

// fetchGiphyResults searches Giphy and returns up to limit validated GIF items.
func fetchGiphyResults(ctx context.Context, apiKey, query string, limit int) ([]GiphyItem, error) {
	if query == "" {
		return nil, errors.New("usage: /giphy <search terms>")
	}
	if len(query) > maxGiphyQuery {
		return nil, fmt.Errorf("query too long (max %d characters)", maxGiphyQuery)
	}
	if limit <= 0 || limit > 25 {
		limit = defaultGiphyNum
	}

	q := url.Values{}
	q.Set("api_key", apiKey)
	q.Set("q", query)
	q.Set("limit", fmt.Sprintf("%d", limit))
	q.Set("rating", "pg-13")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, giphySearchURL+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := giphyHTTP.Do(req)
	if err != nil {
		// Don't leak the API key: url.Error includes the full request URL.
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		return nil, fmt.Errorf("giphy request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("giphy returned HTTP %d", resp.StatusCode)
	}

	var body struct {
		Data []struct {
			Title  string `json:"title"`
			Images struct {
				FixedHeight struct {
					URL string `json:"url"`
				} `json:"fixed_height"`
				FixedHeightSmall struct {
					URL string `json:"url"`
				} `json:"fixed_height_small"`
				FixedWidthSmall struct {
					URL string `json:"url"`
				} `json:"fixed_width_small"`
			} `json:"images"`
		} `json:"data"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 2<<20)).Decode(&body); err != nil {
		return nil, fmt.Errorf("decoding giphy response: %w", err)
	}
	if len(body.Data) == 0 {
		return nil, errNoGif
	}
	items := make([]GiphyItem, 0, len(body.Data))
	for _, d := range body.Data {
		gif := d.Images.FixedHeight.URL
		if !validGiphyURL(gif) {
			continue
		}
		preview := d.Images.FixedHeightSmall.URL
		if !validGiphyURL(preview) {
			preview = d.Images.FixedWidthSmall.URL
		}
		if !validGiphyURL(preview) {
			preview = gif
		}
		items = append(items, GiphyItem{
			URL:      gif,
			Preview:  preview,
			Title:    strings.TrimSpace(d.Title),
			Markdown: giphyMarkdown(query, gif),
		})
	}
	if len(items) == 0 {
		return nil, errors.New("giphy returned an unexpected URL")
	}
	return items, nil
}

// fetchGiphy searches Giphy and returns the first result's fixed_height URL.
func fetchGiphy(ctx context.Context, apiKey, query string) (string, error) {
	items, err := fetchGiphyResults(ctx, apiKey, query, 1)
	if err != nil {
		return "", err
	}
	return items[0].URL, nil
}

// giphyMarkdown renders a GIF URL as a chat message body.
func giphyMarkdown(query, gifURL string) string {
	alt := strings.NewReplacer("[", "", "]", "", "\n", " ").Replace(query)
	return fmt.Sprintf("![giphy: %s](%s)", alt, gifURL)
}

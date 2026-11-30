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
	giphyCommand  = "/giphy "
	maxGiphyQuery = 100
)

// giphySearchURL is a variable so tests can point it at a mock server.
var giphySearchURL = "https://api.giphy.com/v1/gifs/search"

var errNoGif = errors.New("no GIF found")

var giphyHTTP = &http.Client{Timeout: 8 * time.Second}

// parseGiphyCommand returns the search query if content is a "/giphy <query>"
// command.
func parseGiphyCommand(content string) (string, bool) {
	trimmed := strings.TrimSpace(content)
	if !strings.HasPrefix(trimmed, giphyCommand) {
		return "", false
	}
	return strings.TrimSpace(strings.TrimPrefix(trimmed, giphyCommand)), true
}

// fetchGiphy searches Giphy and returns the first result's fixed_height URL.
func fetchGiphy(ctx context.Context, apiKey, query string) (string, error) {
	if query == "" {
		return "", errors.New("usage: /giphy <search terms>")
	}
	if len(query) > maxGiphyQuery {
		return "", fmt.Errorf("query too long (max %d characters)", maxGiphyQuery)
	}

	q := url.Values{}
	q.Set("api_key", apiKey)
	q.Set("q", query)
	q.Set("limit", "1")
	q.Set("rating", "pg-13")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, giphySearchURL+"?"+q.Encode(), nil)
	if err != nil {
		return "", err
	}
	resp, err := giphyHTTP.Do(req)
	if err != nil {
		// Don't leak the API key: url.Error includes the full request URL.
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		return "", fmt.Errorf("giphy request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("giphy returned HTTP %d", resp.StatusCode)
	}

	var body struct {
		Data []struct {
			Images struct {
				FixedHeight struct {
					URL string `json:"url"`
				} `json:"fixed_height"`
			} `json:"images"`
		} `json:"data"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 1<<20)).Decode(&body); err != nil {
		return "", fmt.Errorf("decoding giphy response: %w", err)
	}
	if len(body.Data) == 0 {
		return "", errNoGif
	}
	gif := body.Data[0].Images.FixedHeight.URL
	// Only accept https URLs on Giphy's own hosts, since the URL ends up
	// embedded in chat for every client to load.
	u, err := url.Parse(gif)
	if err != nil || u.Scheme != "https" || !(u.Hostname() == "giphy.com" || strings.HasSuffix(u.Hostname(), ".giphy.com")) {
		return "", errors.New("giphy returned an unexpected URL")
	}
	return gif, nil
}

// giphyMarkdown renders a GIF URL as a chat message body.
func giphyMarkdown(query, gifURL string) string {
	alt := strings.NewReplacer("[", "", "]", "", "\n", " ").Replace(query)
	return fmt.Sprintf("![giphy: %s](%s)", alt, gifURL)
}

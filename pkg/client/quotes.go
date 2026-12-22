package client

import (
	"context"
	"regexp"
	"unicode/utf8"

	"hyttechat.com/hytte/pkg/e2e"
)

// Quote-replies and forwards (1.3), as the web client makes them
// (static/js/quotes.js).

var authorName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

func clip(s string, max int) string {
	if !utf8.ValidString(s) {
		return ""
	}
	r := []rune(s)
	if len(r) > max {
		r = r[:max]
	}
	return string(r)
}

func validTS(ts int64) int64 {
	if ts > 0 && ts < 1e14 {
		return ts
	}
	return 0
}

// cleanQuote keeps a decrypted quote only if it names a message and a
// plausible author.
func cleanQuote(q *e2e.Quote) *e2e.Quote {
	if q == nil || q.ID <= 0 || !authorName.MatchString(q.A) {
		return nil
	}
	return &e2e.Quote{ID: q.ID, A: q.A, TS: validTS(q.TS), X: clip(q.X, 300)}
}

func cleanForward(f *e2e.Forward) *e2e.Forward {
	if f == nil || !authorName.MatchString(f.A) {
		return nil
	}
	return &e2e.Forward{A: f.A, T: clip(f.T, 200000), TS: validTS(f.TS), From: clip(f.From, 80), C: clip(f.C, 4000)}
}

// QuoteOf builds the quote of m for a reply (an excerpt of its text, or its
// first file's name).
func QuoteOf(m *Message) *e2e.Quote {
	if m == nil || m.ID <= 0 || !authorName.MatchString(m.Author) {
		return nil
	}
	x := m.Text
	if m.Forward != nil {
		x = m.Forward.T
	}
	if x == "" && len(m.Attachments) > 0 {
		x = "📎 " + m.Attachments[0].Name
	}
	q := &e2e.Quote{ID: m.ID, A: m.Author, X: clip(x, 300)}
	if !m.Time.IsZero() {
		q.TS = m.Time.UnixMilli()
	}
	return q
}

// SendQuote posts text into channel (thread parent, or 0) quoting m.
func (c *Client) SendQuote(ctx context.Context, channel int64, parent int, text string, m *Message) (*Message, error) {
	return c.SendPayload(ctx, channel, parent, e2e.MessagePayload{Text: text, Quote: QuoteOf(m)})
}

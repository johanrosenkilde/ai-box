// Package search finds text in the conversations of boxes, through the
// harness adapters.
package search

import (
	"strings"
	"time"
	"unicode"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/harness"
)

// SnippetRadius is the number of characters kept on each side of a match.
const SnippetRadius = 40

// Match is one message that contains the query.
type Match struct {
	BoxID   string    `json:"box"`
	Title   string    `json:"title"`
	Role    string    `json:"role"`
	Time    time.Time `json:"time"`
	Snippet string    `json:"snippet"`
}

// Options limits a search.
type Options struct {
	// Since drops messages older than Now minus Since. Zero means no limit.
	Since time.Duration
	Now   time.Time
}

// InBox returns the messages of the box's conversation that contain query,
// ignoring case. Title is the title of the box. A box without a conversation
// has no matches.
func InBox(a harness.Adapter, b *box.Box, stateDir, query string, opt Options) ([]Match, error) {
	s, ok, err := a.Session(stateDir)
	if err != nil || !ok {
		return nil, err
	}
	var out []Match
	for m, err := range a.Messages(s) {
		if err != nil {
			return out, err
		}
		when := m.Time
		if when.IsZero() {
			when = b.LastActiveAt
		}
		if opt.Since > 0 && when.Before(opt.Now.Add(-opt.Since)) {
			continue
		}
		snip, ok := Snippet(m.Text, query)
		if !ok {
			continue
		}
		out = append(out, Match{BoxID: b.ID, Title: b.Title, Role: m.Role, Time: m.Time, Snippet: snip})
	}
	return out, nil
}

// Snippet returns the text around the first case-insensitive occurrence of
// query, with whitespace collapsed and ellipses where the text was cut.
func Snippet(text, query string) (string, bool) {
	if query == "" {
		return "", false
	}
	rt := []rune(collapse(text))
	rq := []rune(strings.ToLower(query))
	lower := make([]rune, len(rt))
	for i, r := range rt {
		lower[i] = unicode.ToLower(r)
	}
	at := -1
	for i := 0; i+len(rq) <= len(lower); i++ {
		if string(lower[i:i+len(rq)]) == string(rq) {
			at = i
			break
		}
	}
	if at < 0 {
		return "", false
	}
	from, to := max(0, at-SnippetRadius), min(len(rt), at+len(rq)+SnippetRadius)
	s := string(rt[from:to])
	if from > 0 {
		s = "..." + s
	}
	if to < len(rt) {
		s += "..."
	}
	return s, true
}

func collapse(s string) string { return strings.Join(strings.Fields(s), " ") }

// ParseSince reads a duration such as 90m, 36h or 7d.
func ParseSince(s string) (time.Duration, error) {
	if n, ok := strings.CutSuffix(s, "d"); ok {
		d, err := time.ParseDuration(n + "h")
		return d * 24, err
	}
	return time.ParseDuration(s)
}

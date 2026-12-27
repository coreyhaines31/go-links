// Package links is a short-link and UTM redirector that keeps its data in local files.
package links

import (
	"net/url"
	"strings"
)

// UTM holds the five UTM parameters read from a destination URL's query string.
// A missing parameter is "".
type UTM struct {
	Source   string `json:"utm_source"`
	Medium   string `json:"utm_medium"`
	Campaign string `json:"utm_campaign"`
	Content  string `json:"utm_content"`
	Term     string `json:"utm_term"`
}

// UTMOf reads the UTM parameters from rawURL's query string, ignoring any #fragment.
// Values are percent-decoded, and the first occurrence of each parameter wins.
func UTMOf(rawURL string) UTM {
	head, _, _ := strings.Cut(rawURL, "#")
	_, query, ok := strings.Cut(head, "?")
	if !ok {
		return UTM{}
	}
	pairs := parseForm(query)
	return UTM{
		Source:   pairs.get("utm_source"),
		Medium:   pairs.get("utm_medium"),
		Campaign: pairs.get("utm_campaign"),
		Content:  pairs.get("utm_content"),
		Term:     pairs.get("utm_term"),
	}
}

type formPair struct{ key, value string }

type form []formPair

// parseForm splits an application/x-www-form-urlencoded string into its pairs in order.
// Unlike url.ParseQuery it keeps a pair whose escapes are malformed, with the raw text.
func parseForm(q string) form {
	var out form
	for _, part := range strings.Split(q, "&") {
		if part == "" {
			continue
		}
		k, v, _ := strings.Cut(part, "=")
		out = append(out, formPair{unescape(k), unescape(v)})
	}
	return out
}

func unescape(s string) string {
	if d, err := url.QueryUnescape(s); err == nil {
		return d
	}
	return s
}

// get returns the first value for key, or "".
func (f form) get(key string) string {
	for _, p := range f {
		if p.key == key {
			return p.value
		}
	}
	return ""
}

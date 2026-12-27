package links

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// MaxBodyBytes is the largest request body the API reads.
const MaxBodyBytes = 64 << 10

// Config is what the server needs to run: where its files live and the token that unlocks
// /api. Its String and GoString hide the token, so it can't end up in a log line.
type Config struct {
	DataDir string
	Token   string
}

func (c Config) String() string   { return fmt.Sprintf("{DataDir:%s Token:<redacted>}", c.DataDir) }
func (c Config) GoString() string { return c.String() }

// App is the HTTP server: GET /{slug} redirects and records a click, and /api/... needs
// Authorization: Bearer <token>.
type App struct {
	// Now returns the current time. NewApp sets it to time.Now.
	Now func() time.Time
	// ErrorLog receives a line for each click that can't be saved and each storage error.
	// NewApp sets it to os.Stderr.
	ErrorLog io.Writer

	cfg   Config
	store *Store
	mux   *http.ServeMux
}

// NewApp returns the server for cfg.
func NewApp(cfg Config) *App {
	a := &App{Now: time.Now, ErrorLog: os.Stderr, cfg: cfg, store: NewStore(cfg.DataDir), mux: http.NewServeMux()}
	a.mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) { writeText(w, 200, "go-links\n") })
	a.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { writeText(w, 200, "ok\n") })
	a.mux.HandleFunc("GET /{slug}", a.redirect)
	a.mux.HandleFunc("GET /api/links", a.api(a.listLinks))
	a.mux.HandleFunc("POST /api/links", a.api(a.createLink))
	a.mux.HandleFunc("PUT /api/links/{slug}", a.api(a.editLink))
	a.mux.HandleFunc("DELETE /api/links/{slug}", a.api(a.deleteLink))
	a.mux.HandleFunc("GET /api/reports/links", a.api(a.linkReport))
	a.mux.HandleFunc("GET /api/reports/campaigns", a.api(a.campaignReport))
	return a
}

// Store is the store the server reads and writes.
func (a *App) Store() *Store { return a.store }

func (a *App) ServeHTTP(w http.ResponseWriter, r *http.Request) { a.mux.ServeHTTP(w, r) }

// redirect sends the visitor on with 302 Found and Cache-Control: no-store, so browsers
// come back through the short link and every visit is counted. A click that can't be
// written still redirects: the visitor matters more than the count.
func (a *App) redirect(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	link, ok, err := a.store.FindLink(slug)
	if err != nil {
		a.storageError(w, err)
		return
	}
	if !ok {
		writeText(w, 404, "no such link\n")
		return
	}
	if _, err := a.store.RecordClick(link, r.Header.Get("Referer"), a.now()); err != nil {
		fmt.Fprintf(a.ErrorLog, "go-links: click on '%s' not saved: %v\n", slug, err)
	}
	h := w.Header()
	h.Set("Location", link.URL)
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer-when-downgrade")
	w.WriteHeader(http.StatusFound)
}

func (a *App) listLinks(w http.ResponseWriter, _ *http.Request) {
	links, err := a.store.Links()
	if err != nil {
		a.storageError(w, err)
		return
	}
	writeJSON(w, 200, struct {
		Links []Link `json:"links"`
	}{nonNil(links)})
}

func (a *App) createLink(w http.ResponseWriter, r *http.Request) {
	var body NewLink
	if !readJSON(w, r, &body) {
		return
	}
	link, err := a.store.AddLink(body, a.now())
	switch {
	case err == nil:
		writeJSON(w, 201, link)
	case errors.Is(err, ErrBadSlug):
		writeError(w, 400, "slug must be 1 to 64 letters, digits, '-' or '_', and not 'api' or 'healthz'")
	case errors.Is(err, ErrBadURL):
		writeError(w, 400, badURLMessage)
	case errors.Is(err, ErrSlugTaken):
		writeError(w, 409, "slug is already taken")
	default:
		a.storageError(w, err)
	}
}

func (a *App) editLink(w http.ResponseWriter, r *http.Request) {
	var body LinkEdit
	if !readJSON(w, r, &body) {
		return
	}
	link, err := a.store.UpdateLink(r.PathValue("slug"), body.URL)
	switch {
	case err == nil:
		writeJSON(w, 200, link)
	case errors.Is(err, ErrBadURL):
		writeError(w, 400, badURLMessage)
	case errors.Is(err, ErrNotFound):
		writeError(w, 404, "no such link")
	default:
		a.storageError(w, err)
	}
}

func (a *App) deleteLink(w http.ResponseWriter, r *http.Request) {
	err := a.store.DeleteLink(r.PathValue("slug"))
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, ErrNotFound):
		writeError(w, 404, "no such link")
	default:
		a.storageError(w, err)
	}
}

func (a *App) linkReport(w http.ResponseWriter, r *http.Request) {
	clicks, ok := a.clicksInRange(w, r)
	if !ok {
		return
	}
	links, err := a.store.Links()
	if err != nil {
		a.storageError(w, err)
		return
	}
	writeJSON(w, 200, struct {
		Links []LinkClicks `json:"links"`
	}{ClicksByLink(links, clicks)})
}

func (a *App) campaignReport(w http.ResponseWriter, r *http.Request) {
	clicks, ok := a.clicksInRange(w, r)
	if !ok {
		return
	}
	writeJSON(w, 200, struct {
		Campaigns []CampaignClicks `json:"campaigns"`
	}{ClicksByCampaign(clicks)})
}

// clicksInRange reads the report's ?from=YYYY-MM-DD&to=YYYY-MM-DD range, either or both of
// which may be left out, and returns the clicks in it.
func (a *App) clicksInRange(w http.ResponseWriter, r *http.Request) ([]Click, bool) {
	q := parseForm(r.URL.RawQuery)
	rng, err := NewDateRange(q.get("from"), q.get("to"))
	if err != nil {
		writeError(w, 400, err.Error())
		return nil, false
	}
	clicks, err := a.store.Clicks()
	if err != nil {
		a.storageError(w, err)
		return nil, false
	}
	return ClicksIn(clicks, rng), true
}

// api wraps h so it answers 401 unless the request carries Authorization: Bearer <token>
// matching the configured token. An empty configured token never matches.
func (a *App) api(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.authorized(r) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, 401, "missing or wrong bearer token")
			return
		}
		h(w, r)
	}
}

func (a *App) authorized(r *http.Request) bool {
	if a.cfg.Token == "" {
		return false
	}
	scheme, given, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return false
	}
	given = strings.TrimSpace(given)
	return subtle.ConstantTimeCompare([]byte(given), []byte(a.cfg.Token)) == 1
}

func (a *App) now() string {
	return a.Now().UTC().Truncate(time.Second).Format(time.RFC3339)
}

func (a *App) storageError(w http.ResponseWriter, err error) {
	fmt.Fprintf(a.ErrorLog, "go-links: %v\n", err)
	if errors.Is(err, ErrMalformed) {
		writeError(w, 500, ErrMalformed.Error())
		return
	}
	writeError(w, 500, "storage error")
}

const badURLMessage = "url must be an absolute http:// or https:// URL without spaces"

// readJSON decodes one JSON value from the request body into v, answering 400 or 413 and
// returning false when it can't.
func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxBodyBytes))
	err := dec.Decode(v)
	if err == nil && dec.Decode(&struct{}{}) != io.EOF {
		err = errors.New("trailing data")
	}
	if err == nil {
		return true
	}
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		writeError(w, 413, fmt.Sprintf("body must be at most %d bytes", MaxBodyBytes))
	} else {
		writeError(w, 400, "body must be one JSON object")
	}
	return false
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		writeError(w, 500, "could not encode the response")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(bytes.TrimSuffix(buf.Bytes(), []byte("\n")))
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, struct {
		Error string `json:"error"`
	}{message})
}

func writeText(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	io.WriteString(w, body)
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

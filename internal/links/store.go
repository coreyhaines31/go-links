package links

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"
)

// Link is a short link: /{slug} redirects to URL.
type Link struct {
	Slug      string `json:"slug"`
	URL       string `json:"url"`
	CreatedAt string `json:"created_at"`
}

// Click is one recorded visit to a short link, with the UTM parameters of the destination
// it went to.
type Click struct {
	At       string
	Slug     string
	Referrer string
	UTM      UTM
}

// NewLink is a link to create: the JSON body of POST /api/links.
type NewLink struct {
	Slug string `json:"slug"`
	URL  string `json:"url"`
}

// LinkEdit is a new destination for an existing link: the JSON body of PUT /api/links/{slug}.
type LinkEdit struct {
	URL string `json:"url"`
}

// Errors the store returns for input it refuses and links it can't find.
var (
	ErrBadSlug   = errors.New("bad slug")
	ErrBadURL    = errors.New("bad url")
	ErrSlugTaken = errors.New("slug is already taken")
	ErrNotFound  = errors.New("no such link")
	// ErrMalformed means a data file is not valid UTF-8.
	ErrMalformed = errors.New("storage file is not valid UTF-8")
)

// Longest slug, destination URL, and referrer the store keeps, in bytes.
const (
	MaxSlugLen     = 64
	MaxURLLen      = 2048
	MaxReferrerLen = 1024
)

// reservedSlugs can't be used because the server answers those paths itself.
var reservedSlugs = []string{"api", "healthz"}

// LinksFile is the file that holds links, one tab-separated slug, url, created_at line each.
func LinksFile(dir string) string { return filepath.Join(dir, "links.tsv") }

// ClicksFile is the append-only file that holds clicks, one tab-separated line each.
func ClicksFile(dir string) string { return filepath.Join(dir, "clicks.tsv") }

// ValidSlug reports whether slug is 1 to 64 ASCII letters, digits, '-' or '_', and not a
// reserved path.
func ValidSlug(slug string) bool {
	if len(slug) == 0 || len(slug) > MaxSlugLen {
		return false
	}
	for i := 0; i < len(slug); i++ {
		b := slug[i]
		ok := (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '-' || b == '_'
		if !ok {
			return false
		}
	}
	for _, r := range reservedSlugs {
		if slug == r {
			return false
		}
	}
	return true
}

// ValidURL reports whether u is an absolute http:// or https:// URL of printable ASCII, so
// it is safe to send back in a Location header and to store on one line.
func ValidURL(u string) bool {
	if len(u) > MaxURLLen {
		return false
	}
	var prefix int
	switch {
	case strings.HasPrefix(u, "https://"):
		prefix = 8
	case strings.HasPrefix(u, "http://"):
		prefix = 7
	default:
		return false
	}
	if len(u) == prefix {
		return false
	}
	for i := 0; i < len(u); i++ {
		if b := u[i]; b <= ' ' || b >= 127 {
			return false
		}
	}
	return true
}

// Store keeps links and clicks in two TSV files in one folder. Its methods are safe to
// call from many goroutines at once.
type Store struct {
	dir string
	mu  sync.Mutex
}

// NewStore returns a store for the folder dir, which is created when the first link or
// click is written.
func NewStore(dir string) *Store { return &Store{dir: dir} }

// Dir is the folder the store keeps its files in.
func (s *Store) Dir() string { return s.dir }

// Links returns every link, oldest first. A missing file means no links yet.
func (s *Store) Links() ([]Link, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLinks()
}

// FindLink returns the link for slug and whether there is one.
func (s *Store) FindLink(slug string) (Link, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.findLink(slug)
}

// AddLink checks and stores a new link created at now.
func (s *Store) AddLink(n NewLink, now string) (Link, error) {
	if !ValidSlug(n.Slug) {
		return Link{}, ErrBadSlug
	}
	if !ValidURL(n.URL) {
		return Link{}, ErrBadURL
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, taken, err := s.findLink(n.Slug)
	if err != nil {
		return Link{}, err
	}
	if taken {
		return Link{}, ErrSlugTaken
	}
	link := Link{Slug: n.Slug, URL: n.URL, CreatedAt: now}
	if err := s.appendLine(LinksFile(s.dir), linkLine(link)); err != nil {
		return Link{}, err
	}
	return link, nil
}

// UpdateLink points the link for slug at u, keeping its slug and creation time. Clicks
// already recorded keep the UTM parameters of the old destination.
func (s *Store) UpdateLink(slug, u string) (Link, error) {
	if !ValidURL(u) {
		return Link{}, ErrBadURL
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	links, err := s.loadLinks()
	if err != nil {
		return Link{}, err
	}
	var found *Link
	for i := range links {
		if links[i].Slug == slug {
			links[i].URL = u
			found = &links[i]
		}
	}
	if found == nil {
		return Link{}, ErrNotFound
	}
	if err := s.saveLinks(links); err != nil {
		return Link{}, err
	}
	return *found, nil
}

// DeleteLink removes the link for slug, so /{slug} answers 404. Its clicks stay in
// clicks.tsv.
func (s *Store) DeleteLink(slug string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	links, err := s.loadLinks()
	if err != nil {
		return err
	}
	kept := links[:0:0]
	for _, l := range links {
		if l.Slug != slug {
			kept = append(kept, l)
		}
	}
	if len(kept) == len(links) {
		return ErrNotFound
	}
	return s.saveLinks(kept)
}

// RecordClick appends one click on link at now, taking the UTM parameters from its
// destination.
func (s *Store) RecordClick(link Link, referrer, now string) (Click, error) {
	u := UTMOf(link.URL)
	c := Click{
		At:       now,
		Slug:     link.Slug,
		Referrer: cleanField(referrer, MaxReferrerLen),
		UTM: UTM{
			Source:   cleanField(u.Source, MaxURLLen),
			Medium:   cleanField(u.Medium, MaxURLLen),
			Campaign: cleanField(u.Campaign, MaxURLLen),
			Content:  cleanField(u.Content, MaxURLLen),
			Term:     cleanField(u.Term, MaxURLLen),
		},
	}
	line := strings.Join([]string{c.At, c.Slug, c.Referrer, c.UTM.Source, c.UTM.Medium, c.UTM.Campaign, c.UTM.Content, c.UTM.Term}, "\t") + "\n"
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.appendLine(ClicksFile(s.dir), line); err != nil {
		return Click{}, err
	}
	return c, nil
}

// Clicks returns every click, oldest first. Lines that are cut short are skipped.
func (s *Store) Clicks() ([]Click, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	lines, err := readLines(ClicksFile(s.dir))
	if err != nil {
		return nil, err
	}
	var out []Click
	for _, line := range lines {
		f := strings.Split(line, "\t")
		if len(f) != 8 {
			continue
		}
		out = append(out, Click{At: f[0], Slug: f[1], Referrer: f[2], UTM: UTM{
			Source: f[3], Medium: f[4], Campaign: f[5], Content: f[6], Term: f[7],
		}})
	}
	return out, nil
}

func (s *Store) loadLinks() ([]Link, error) {
	lines, err := readLines(LinksFile(s.dir))
	if err != nil {
		return nil, err
	}
	var out []Link
	for _, line := range lines {
		f := strings.Split(line, "\t")
		if len(f) != 3 {
			continue
		}
		out = append(out, Link{Slug: f[0], URL: f[1], CreatedAt: f[2]})
	}
	return out, nil
}

func (s *Store) findLink(slug string) (Link, bool, error) {
	links, err := s.loadLinks()
	if err != nil {
		return Link{}, false, err
	}
	for _, l := range links {
		if l.Slug == slug {
			return l, true, nil
		}
	}
	return Link{}, false, nil
}

// saveLinks replaces links.tsv in one atomic rename, so a reader never sees half a file.
func (s *Store) saveLinks(links []Link) error {
	var b strings.Builder
	for _, l := range links {
		b.WriteString(linkLine(l))
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, ".links-*.tsv")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(b.String()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), LinksFile(s.dir))
}

func (s *Store) appendLine(path, line string) error {
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(line); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func linkLine(l Link) string { return l.Slug + "\t" + l.URL + "\t" + l.CreatedAt + "\n" }

func readLines(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(data) {
		return nil, ErrMalformed
	}
	var out []string
	for _, l := range strings.Split(string(data), "\n") {
		l = strings.TrimSuffix(l, "\r")
		if l != "" {
			out = append(out, l)
		}
	}
	return out, nil
}

// cleanField replaces tabs, line breaks, and other control bytes with spaces, replaces
// invalid UTF-8, and cuts s to at most max bytes on a character boundary, so it fits in
// one field of one line.
func cleanField(s string, max int) string {
	s = strings.ToValidUTF8(s, "�")
	if len(s) > max {
		end := max
		for end > 0 && !utf8.RuneStart(s[end]) {
			end--
		}
		s = s[:end]
	}
	b := []byte(s)
	for i, c := range b {
		if c < ' ' || c == 127 {
			b[i] = ' '
		}
	}
	return string(b)
}

package links

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	return NewStore(t.TempDir() + "/data")
}

func mustAdd(t *testing.T, s *Store, slug, url, now string) Link {
	t.Helper()
	l, err := s.AddLink(NewLink{Slug: slug, URL: url}, now)
	if err != nil {
		t.Fatalf("AddLink(%q): %v", slug, err)
	}
	return l
}

func mustClick(t *testing.T, s *Store, l Link, referrer, now string) {
	t.Helper()
	if _, err := s.RecordClick(l, referrer, now); err != nil {
		t.Fatalf("RecordClick: %v", err)
	}
}

func mustClicks(t *testing.T, s *Store) []Click {
	t.Helper()
	c, err := s.Clicks()
	if err != nil {
		t.Fatalf("Clicks: %v", err)
	}
	return c
}

func mustLinks(t *testing.T, s *Store) []Link {
	t.Helper()
	l, err := s.Links()
	if err != nil {
		t.Fatalf("Links: %v", err)
	}
	return l
}

func slugsOf(links []Link) []string {
	var out []string
	for _, l := range links {
		out = append(out, l.Slug)
	}
	return out
}

func TestValidSlug(t *testing.T) {
	long := strings.Repeat("a", 65)
	cases := map[string]bool{
		"spring-sale_2": true,
		"":              false,
		"has space":     false,
		"a/b":           false,
		"api":           false,
		"healthz":       false,
		"API":           true,
		"é":             false,
		long:            false,
		long[:64]:       true,
	}
	for slug, want := range cases {
		if got := ValidSlug(slug); got != want {
			t.Errorf("ValidSlug(%q) = %v, want %v", slug, got, want)
		}
	}
}

func TestValidURL(t *testing.T) {
	cases := map[string]bool{
		"https://example.com/a?utm_source=x":      true,
		"http://example.com":                      true,
		"https://":                                false,
		"http://":                                 false,
		"ftp://example.com":                       false,
		"javascript:alert(1)":                     false,
		"HTTPS://example.com":                     false,
		"https://example.com/a b":                 false,
		"https://example.com/\r\nSet-Cookie: x=1": false,
		"https://example.com/\x7f":                false,
		"https://example.com/é":                   false,
		"https://e.example/" + strings.Repeat("a", MaxURLLen-18): true,
		"https://e.example/" + strings.Repeat("a", MaxURLLen-17): false,
	}
	for u, want := range cases {
		if got := ValidURL(u); got != want {
			t.Errorf("ValidURL(%.40q) = %v, want %v", u, got, want)
		}
	}
}

func TestCreatedLinkCanBeFoundAndSlugCantBeReused(t *testing.T) {
	s := newTestStore(t)
	made := mustAdd(t, s, "launch", "https://example.com/?utm_campaign=launch", "2026-12-26T00:00:00Z")
	got, ok, err := s.FindLink("launch")
	if err != nil || !ok || got != made {
		t.Fatalf("FindLink = %+v, %v, %v", got, ok, err)
	}
	if _, ok, _ := s.FindLink("other"); ok {
		t.Fatal("found a link that was never made")
	}
	for _, c := range []struct {
		slug, url string
		want      error
	}{
		{"launch", "https://example.org/", ErrSlugTaken},
		{"x y", "https://example.org/", ErrBadSlug},
		{"xy", "example.org", ErrBadURL},
	} {
		if _, err := s.AddLink(NewLink{Slug: c.slug, URL: c.url}, "t"); !errors.Is(err, c.want) {
			t.Errorf("AddLink(%q, %q) = %v, want %v", c.slug, c.url, err, c.want)
		}
	}
	if n := len(mustLinks(t, s)); n != 1 {
		t.Fatalf("%d links, want 1", n)
	}
}

func TestClickKeepsTimeReferrerAndUTM(t *testing.T) {
	s := newTestStore(t)
	link := mustAdd(t, s, "promo", "https://shop.example/?utm_source=twitter&utm_medium=social&utm_campaign=bfcm&utm_content=thread&utm_term=boots#top", "t0")
	mustClick(t, s, link, "https://t.co/abc", "2026-12-26T10:00:00Z")
	clicks := mustClicks(t, s)
	want := []Click{{
		At: "2026-12-26T10:00:00Z", Slug: "promo", Referrer: "https://t.co/abc",
		UTM: UTM{Source: "twitter", Medium: "social", Campaign: "bfcm", Content: "thread", Term: "boots"},
	}}
	if !reflect.DeepEqual(clicks, want) {
		t.Fatalf("clicks = %+v, want %+v", clicks, want)
	}
}

func TestTabsAndLineBreaksCantSplitAStoredClick(t *testing.T) {
	s := newTestStore(t)
	link := mustAdd(t, s, "evil", "https://example.com/?utm_campaign=a%09b%0Ac", "t0")
	mustClick(t, s, link, "https://x.example/\tfake\nline", "t1")
	mustClick(t, s, link, "", "t2")
	clicks := mustClicks(t, s)
	if len(clicks) != 2 {
		t.Fatalf("%d clicks, want 2", len(clicks))
	}
	if clicks[0].Referrer != "https://x.example/ fake line" {
		t.Errorf("referrer = %q", clicks[0].Referrer)
	}
	if clicks[0].UTM.Campaign != "a b c" {
		t.Errorf("campaign = %q", clicks[0].UTM.Campaign)
	}
	if clicks[1].Referrer != "" || clicks[1].At != "t2" {
		t.Errorf("second click = %+v", clicks[1])
	}
}

func TestReferrerIsCutOnACharacterBoundary(t *testing.T) {
	s := newTestStore(t)
	link := mustAdd(t, s, "r", "https://example.com/", "t0")
	// 1,023 ASCII bytes and then a 2-byte character that would end past byte 1,024.
	ref := strings.Repeat("a", MaxReferrerLen-1) + "é" + "tail"
	mustClick(t, s, link, ref, "t1")
	got := mustClicks(t, s)[0].Referrer
	if got != strings.Repeat("a", MaxReferrerLen-1) {
		t.Fatalf("referrer has %d bytes, want %d ASCII bytes", len(got), MaxReferrerLen-1)
	}
}

func TestEditingChangesOnlyTheDestinationAndKeepsOrder(t *testing.T) {
	s := newTestStore(t)
	mustAdd(t, s, "a", "https://a.example/", "t1")
	mustAdd(t, s, "b", "https://b.example/?utm_campaign=old", "t2")
	mustAdd(t, s, "c", "https://c.example/", "t3")
	edited, err := s.UpdateLink("b", "https://b.example/?utm_campaign=new")
	if err != nil {
		t.Fatal(err)
	}
	if want := (Link{Slug: "b", URL: "https://b.example/?utm_campaign=new", CreatedAt: "t2"}); edited != want {
		t.Fatalf("edited = %+v", edited)
	}
	want := []Link{
		{Slug: "a", URL: "https://a.example/", CreatedAt: "t1"},
		{Slug: "b", URL: "https://b.example/?utm_campaign=new", CreatedAt: "t2"},
		{Slug: "c", URL: "https://c.example/", CreatedAt: "t3"},
	}
	if got := mustLinks(t, s); !reflect.DeepEqual(got, want) {
		t.Fatalf("links = %+v", got)
	}
	if _, err := s.UpdateLink("nope", "https://x.example/"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown slug: %v", err)
	}
	if _, err := s.UpdateLink("a", "not a url"); !errors.Is(err, ErrBadURL) {
		t.Errorf("bad url: %v", err)
	}
	if l, _, _ := s.FindLink("a"); l.URL != "https://a.example/" {
		t.Errorf("a changed to %q", l.URL)
	}
}

func TestClickAfterEditCarriesNewUTM(t *testing.T) {
	s := newTestStore(t)
	old := mustAdd(t, s, "go", "https://x.example/?utm_campaign=spring", "t0")
	mustClick(t, s, old, "", "t1")
	updated, err := s.UpdateLink("go", "https://x.example/?utm_campaign=summer")
	if err != nil {
		t.Fatal(err)
	}
	mustClick(t, s, updated, "", "t2")
	clicks := mustClicks(t, s)
	if clicks[0].UTM.Campaign != "spring" || clicks[1].UTM.Campaign != "summer" {
		t.Fatalf("campaigns = %q, %q", clicks[0].UTM.Campaign, clicks[1].UTM.Campaign)
	}
}

func TestDeletingRemovesOnlyThatLinkAndKeepsItsClicks(t *testing.T) {
	s := newTestStore(t)
	mustAdd(t, s, "a", "https://a.example/", "t1")
	b := mustAdd(t, s, "b", "https://b.example/", "t2")
	mustAdd(t, s, "c", "https://c.example/", "t3")
	mustClick(t, s, b, "", "t4")
	if err := s.DeleteLink("b"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.FindLink("b"); ok {
		t.Fatal("b still found")
	}
	if got := slugsOf(mustLinks(t, s)); !reflect.DeepEqual(got, []string{"a", "c"}) {
		t.Fatalf("slugs = %v", got)
	}
	if n := len(mustClicks(t, s)); n != 1 {
		t.Fatalf("%d clicks, want 1", n)
	}
	if err := s.DeleteLink("b"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
	// The slug is free again once its link is gone.
	mustAdd(t, s, "b", "https://b2.example/", "t5")
	if got := slugsOf(mustLinks(t, s)); !reflect.DeepEqual(got, []string{"a", "c", "b"}) {
		t.Fatalf("slugs = %v", got)
	}
}

func TestEmptyDataFolderHasNoLinksOrClicks(t *testing.T) {
	s := NewStore(t.TempDir() + "/nowhere")
	if len(mustLinks(t, s)) != 0 || len(mustClicks(t, s)) != 0 {
		t.Fatal("expected nothing")
	}
	if _, err := os.Stat(s.Dir()); !os.IsNotExist(err) {
		t.Fatal("reading created the data folder")
	}
}

func TestShortAndBlankLinesAreSkipped(t *testing.T) {
	s := newTestStore(t)
	if err := os.MkdirAll(s.Dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	links := "a\thttps://a.example/\tt1\r\n\nbroken\tline\nb\thttps://b.example/\tt2\n"
	clicks := "t1\ta\t\t\t\t\t\t\nt2\ta\tcut"
	if err := os.WriteFile(LinksFile(s.Dir()), []byte(links), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ClicksFile(s.Dir()), []byte(clicks), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := mustLinks(t, s); !reflect.DeepEqual(slugsOf(got), []string{"a", "b"}) || got[0].CreatedAt != "t1" {
		t.Fatalf("links = %+v", got)
	}
	if n := len(mustClicks(t, s)); n != 1 {
		t.Fatalf("%d clicks, want 1", n)
	}
}

func TestInvalidUTF8IsMalformed(t *testing.T) {
	s := newTestStore(t)
	if err := os.MkdirAll(s.Dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(LinksFile(s.Dir()), []byte("a\thttps://a.example/\xff\tt1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Links(); !errors.Is(err, ErrMalformed) {
		t.Fatalf("err = %v, want ErrMalformed", err)
	}
}

func TestConcurrentCreatesKeepSlugsUnique(t *testing.T) {
	s := newTestStore(t)
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.AddLink(NewLink{Slug: "same", URL: "https://example.com/"}, "t")
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	ok := 0
	for err := range errs {
		if err == nil {
			ok++
		} else if !errors.Is(err, ErrSlugTaken) {
			t.Fatal(err)
		}
	}
	if ok != 1 || len(mustLinks(t, s)) != 1 {
		t.Fatalf("%d creates succeeded, want 1", ok)
	}
}

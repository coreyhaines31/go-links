package links

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

const testToken = "test-token-0123456789"

// testClock starts at the Unix epoch, like Blood's Clock.Fixed and Clock.Test.
type testClock struct{ t time.Time }

func (c *testClock) now() time.Time          { return c.t }
func (c *testClock) advance(d time.Duration) { c.t = c.t.Add(d) }

type testApp struct {
	*App
	t     *testing.T
	clock *testClock
	log   *bytes.Buffer
}

func newTestApp(t *testing.T) *testApp {
	return newTestAppWith(t, Config{DataDir: t.TempDir() + "/data", Token: testToken})
}

func newTestAppWith(t *testing.T, cfg Config) *testApp {
	t.Helper()
	clock := &testClock{t: time.Unix(0, 0).UTC()}
	a := NewApp(cfg)
	a.Now = clock.now
	log := &bytes.Buffer{}
	a.ErrorLog = log
	return &testApp{App: a, t: t, clock: clock, log: log}
}

const auth = "Authorization: Bearer " + testToken

// call sends one request through the app. Each header is "Name: value"; "" is skipped.
func (a *testApp) call(method, path string, headers ...string) *httptest.ResponseRecorder {
	return a.callBody(method, path, "", headers...)
}

func (a *testApp) callBody(method, path, body string, headers ...string) *httptest.ResponseRecorder {
	a.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	for _, h := range headers {
		if h == "" {
			continue
		}
		k, v, _ := strings.Cut(h, ": ")
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	return w
}

func (a *testApp) createLink(slug, url string) *httptest.ResponseRecorder {
	return a.callBody("POST", "/api/links", fmt.Sprintf(`{"slug":%q,"url":%q}`, slug, url), auth)
}

func (a *testApp) mustCreate(slug, url string) {
	a.t.Helper()
	if r := a.createLink(slug, url); r.Code != 201 {
		a.t.Fatalf("create %q: %d %s", slug, r.Code, r.Body)
	}
}

func (a *testApp) mustRedirect(path string, headers ...string) *httptest.ResponseRecorder {
	a.t.Helper()
	r := a.call("GET", path, headers...)
	if r.Code != 302 {
		a.t.Fatalf("GET %s = %d, want 302", path, r.Code)
	}
	return r
}

func (a *testApp) body(method, path string) string {
	a.t.Helper()
	return a.call(method, path, auth).Body.String()
}

func TestShortLinkRedirectsAndRecordsTheClick(t *testing.T) {
	a := newTestApp(t)
	dest := "https://shop.example/sale?utm_source=newsletter&utm_medium=email&utm_campaign=black-friday&utm_content=top&utm_term=boots"
	made := a.createLink("bf", dest)
	if made.Code != 201 {
		t.Fatalf("create = %d", made.Code)
	}
	if got, want := made.Body.String(), `{"slug":"bf","url":"`+dest+`","created_at":"1970-01-01T00:00:00Z"}`; got != want {
		t.Fatalf("create body = %s, want %s", got, want)
	}
	r := a.mustRedirect("/bf", "Referer: https://mail.example/inbox")
	if r.Header().Get("Location") != dest {
		t.Errorf("Location = %q", r.Header().Get("Location"))
	}
	if r.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q", r.Header().Get("Cache-Control"))
	}
	if r.Header().Get("Referrer-Policy") != "no-referrer-when-downgrade" {
		t.Errorf("Referrer-Policy = %q", r.Header().Get("Referrer-Policy"))
	}
	if r.Body.Len() != 0 {
		t.Errorf("redirect body = %q", r.Body)
	}
	want := []Click{{
		At: "1970-01-01T00:00:00Z", Slug: "bf", Referrer: "https://mail.example/inbox",
		UTM: UTM{Source: "newsletter", Medium: "email", Campaign: "black-friday", Content: "top", Term: "boots"},
	}}
	if got := mustClicks(t, a.Store()); !reflect.DeepEqual(got, want) {
		t.Fatalf("clicks = %+v", got)
	}
}

func TestEachVisitHasItsOwnTimeAndReferrer(t *testing.T) {
	a := newTestApp(t)
	a.mustCreate("go", "https://example.com/")
	a.clock.advance(90 * time.Second)
	a.mustRedirect("/go", "Referer: https://a.example/")
	a.clock.advance(30*time.Second + 400*time.Millisecond)
	a.mustRedirect("/go")
	clicks := mustClicks(t, a.Store())
	want := []Click{
		{At: "1970-01-01T00:01:30Z", Slug: "go", Referrer: "https://a.example/"},
		{At: "1970-01-01T00:02:00Z", Slug: "go"},
	}
	if !reflect.DeepEqual(clicks, want) {
		t.Fatalf("clicks = %+v", clicks)
	}
}

func TestUnknownShortLinkIs404AndRecordsNothing(t *testing.T) {
	a := newTestApp(t)
	r := a.call("GET", "/nope")
	if r.Code != 404 || r.Body.String() != "no such link\n" {
		t.Fatalf("GET /nope = %d %q", r.Code, r.Body)
	}
	if len(mustClicks(t, a.Store())) != 0 {
		t.Fatal("recorded a click")
	}
	// Reserved and multi-segment paths are not short links either.
	for _, p := range []string{"/api", "/a/b", "/api/nothing"} {
		if code := a.call("GET", p).Code; code != 404 {
			t.Errorf("GET %s = %d, want 404", p, code)
		}
	}
}

func TestHomeAndHealth(t *testing.T) {
	a := newTestApp(t)
	if r := a.call("GET", "/"); r.Code != 200 || r.Body.String() != "go-links\n" {
		t.Errorf("GET / = %d %q", r.Code, r.Body)
	}
	if r := a.call("GET", "/healthz"); r.Code != 200 || r.Body.String() != "ok\n" {
		t.Errorf("GET /healthz = %d %q", r.Code, r.Body)
	}
	if code := a.call("POST", "/healthz").Code; code != 405 {
		t.Errorf("POST /healthz = %d, want 405", code)
	}
}

func TestCampaignReportAPIGroupsByCampaign(t *testing.T) {
	a := newTestApp(t)
	a.mustCreate("a", "https://x.example/?utm_campaign=launch")
	a.mustCreate("b", "https://y.example/?utm_source=ads&utm_campaign=launch")
	a.mustCreate("c", "https://x.example/?utm_campaign=retarget")
	a.mustCreate("d", "https://x.example/")
	for _, p := range []string{"/a", "/b", "/c", "/a", "/d", "/c", "/a"} {
		a.mustRedirect(p)
	}
	r := a.call("GET", "/api/reports/campaigns", auth)
	if r.Code != 200 || r.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("campaigns = %d %q", r.Code, r.Header().Get("Content-Type"))
	}
	if got, want := r.Body.String(), `{"campaigns":[{"utm_campaign":"launch","clicks":4},{"utm_campaign":"retarget","clicks":2},{"utm_campaign":"(none)","clicks":1}]}`; got != want {
		t.Fatalf("campaigns = %s", got)
	}
	want := `{"links":[{"slug":"a","url":"https://x.example/?utm_campaign=launch","clicks":3},{"slug":"c","url":"https://x.example/?utm_campaign=retarget","clicks":2},{"slug":"b","url":"https://y.example/?utm_source=ads&utm_campaign=launch","clicks":1},{"slug":"d","url":"https://x.example/","clicks":1}]}`
	if got := a.body("GET", "/api/reports/links"); got != want {
		t.Fatalf("links report = %s", got)
	}
}

func TestEmptyReportsAndListAreEmptyArrays(t *testing.T) {
	a := newTestApp(t)
	for path, want := range map[string]string{
		"/api/links":             `{"links":[]}`,
		"/api/reports/links":     `{"links":[]}`,
		"/api/reports/campaigns": `{"campaigns":[]}`,
	} {
		if got := a.body("GET", path); got != want {
			t.Errorf("GET %s = %s, want %s", path, got, want)
		}
	}
}

func TestAPIRefusesRequestsWithoutTheRightToken(t *testing.T) {
	a := newTestApp(t)
	none := a.callBody("POST", "/api/links", `{"slug":"x","url":"https://example.com/"}`)
	if none.Code != 401 || none.Header().Get("WWW-Authenticate") != "Bearer" {
		t.Fatalf("no token = %d %q", none.Code, none.Header().Get("WWW-Authenticate"))
	}
	if got := none.Body.String(); got != `{"error":"missing or wrong bearer token"}` {
		t.Errorf("401 body = %s", got)
	}
	for _, h := range []string{
		"Authorization: Bearer wrong",
		"Authorization: Bearer " + testToken + "x",
		"Authorization: Basic " + testToken,
		"Authorization: " + testToken,
	} {
		if code := a.call("GET", "/api/reports/campaigns", h).Code; code != 401 {
			t.Errorf("%q = %d, want 401", h, code)
		}
	}
	if code := a.call("GET", "/api/links", "Authorization: bearer "+testToken).Code; code != 200 {
		t.Errorf("lower-case scheme = %d, want 200", code)
	}
	if len(mustLinks(t, a.Store())) != 0 {
		t.Fatal("a link was created without a token")
	}
}

func TestEmptyConfiguredTokenLocksTheAPI(t *testing.T) {
	a := newTestAppWith(t, Config{DataDir: t.TempDir(), Token: ""})
	if code := a.call("GET", "/api/links", "Authorization: Bearer ").Code; code != 401 {
		t.Errorf("empty bearer = %d", code)
	}
	if code := a.call("GET", "/api/links").Code; code != 401 {
		t.Errorf("no header = %d", code)
	}
}

func TestCreatingRejectsBadInputAndTakenSlugs(t *testing.T) {
	a := newTestApp(t)
	a.mustCreate("ok", "https://example.com/")
	cases := []struct {
		body string
		want int
	}{
		{`{"slug":"ok","url":"https://example.org/"}`, 409},
		{`{"slug":"api","url":"https://example.org/"}`, 400},
		{`{"slug":"fine","url":"notaurl"}`, 400},
		{`{"url":"https://example.org/"}`, 400},
		{`{not json`, 400},
		{`["slug"]`, 400},
		{`{"slug":"two","url":"https://example.org/"}{}`, 400},
		{`{"slug":"big","url":"https://example.org/` + strings.Repeat("a", MaxBodyBytes) + `"}`, 413},
	}
	for _, c := range cases {
		r := a.callBody("POST", "/api/links", c.body, auth)
		if r.Code != c.want {
			t.Errorf("%.50s = %d, want %d", c.body, r.Code, c.want)
		}
		if !strings.HasPrefix(r.Body.String(), `{"error":"`) {
			t.Errorf("%.50s body = %s", c.body, r.Body)
		}
	}
	if got := a.body("GET", "/api/links"); got != `{"links":[{"slug":"ok","url":"https://example.com/","created_at":"1970-01-01T00:00:00Z"}]}` {
		t.Fatalf("list = %s", got)
	}
}

func TestEditingChangesWhereItRedirectsAndWhatClicksRecord(t *testing.T) {
	a := newTestApp(t)
	a.mustCreate("bf", "https://shop.example/?utm_campaign=early")
	a.mustCreate("other", "https://other.example/")
	a.mustRedirect("/bf")
	edited := a.callBody("PUT", "/api/links/bf", `{"url":"https://shop.example/?utm_campaign=late"}`, auth)
	if edited.Code != 200 {
		t.Fatalf("edit = %d", edited.Code)
	}
	if got := edited.Body.String(); got != `{"slug":"bf","url":"https://shop.example/?utm_campaign=late","created_at":"1970-01-01T00:00:00Z"}` {
		t.Fatalf("edit body = %s", got)
	}
	if loc := a.mustRedirect("/bf").Header().Get("Location"); loc != "https://shop.example/?utm_campaign=late" {
		t.Fatalf("Location = %q", loc)
	}
	if loc := a.mustRedirect("/other").Header().Get("Location"); loc != "https://other.example/" {
		t.Fatalf("other Location = %q", loc)
	}
	if got := a.body("GET", "/api/reports/campaigns"); got != `{"campaigns":[{"utm_campaign":"early","clicks":1},{"utm_campaign":"late","clicks":1},{"utm_campaign":"(none)","clicks":1}]}` {
		t.Fatalf("campaigns = %s", got)
	}
}

func TestEditingRejectsBadURLOrUnknownSlug(t *testing.T) {
	a := newTestApp(t)
	a.mustCreate("ok", "https://example.com/")
	for _, c := range []struct {
		path, body string
		want       int
	}{
		{"/api/links/ok", `{"url":"javascript:alert(1)"}`, 400},
		{"/api/links/missing", `{"url":"https://example.org/"}`, 404},
		{"/api/links/ok", `{not json`, 400},
	} {
		if code := a.callBody("PUT", c.path, c.body, auth).Code; code != c.want {
			t.Errorf("PUT %s %s = %d, want %d", c.path, c.body, code, c.want)
		}
	}
	if loc := a.mustRedirect("/ok").Header().Get("Location"); loc != "https://example.com/" {
		t.Fatalf("Location = %q", loc)
	}
	if n := len(mustLinks(t, a.Store())); n != 1 {
		t.Fatalf("%d links", n)
	}
}

func TestDeletingMakesTheLinkA404(t *testing.T) {
	a := newTestApp(t)
	a.mustCreate("gone", "https://example.com/")
	a.mustCreate("kept", "https://example.org/")
	a.mustRedirect("/gone")
	d := a.call("DELETE", "/api/links/gone", auth)
	if d.Code != 204 || d.Body.Len() != 0 {
		t.Fatalf("delete = %d %q", d.Code, d.Body)
	}
	if code := a.call("GET", "/gone").Code; code != 404 {
		t.Fatalf("GET /gone = %d", code)
	}
	a.mustRedirect("/kept")
	if code := a.call("DELETE", "/api/links/gone", auth).Code; code != 404 {
		t.Fatalf("second delete = %d", code)
	}
	if got := a.body("GET", "/api/links"); got != `{"links":[{"slug":"kept","url":"https://example.org/","created_at":"1970-01-01T00:00:00Z"}]}` {
		t.Fatalf("list = %s", got)
	}
	if n := len(mustClicks(t, a.Store())); n != 2 {
		t.Fatalf("%d clicks, want 2", n)
	}
}

func TestEditingAndDeletingNeedTheToken(t *testing.T) {
	a := newTestApp(t)
	a.mustCreate("safe", "https://example.com/")
	put := a.callBody("PUT", "/api/links/safe", `{"url":"https://evil.example/"}`)
	if put.Code != 401 || put.Header().Get("WWW-Authenticate") != "Bearer" {
		t.Fatalf("PUT without token = %d", put.Code)
	}
	if code := a.callBody("PUT", "/api/links/safe", `{"url":"https://evil.example/"}`, "Authorization: Bearer wrong").Code; code != 401 {
		t.Errorf("PUT wrong token = %d", code)
	}
	if code := a.call("DELETE", "/api/links/safe").Code; code != 401 {
		t.Errorf("DELETE without token = %d", code)
	}
	if code := a.call("DELETE", "/api/links/safe", "Authorization: Bearer wrong").Code; code != 401 {
		t.Errorf("DELETE wrong token = %d", code)
	}
	if loc := a.mustRedirect("/safe").Header().Get("Location"); loc != "https://example.com/" {
		t.Fatalf("Location = %q", loc)
	}
}

func TestReportsTakeOptionalFromAndTo(t *testing.T) {
	a := newTestApp(t)
	a.mustCreate("a", "https://x.example/?utm_campaign=launch")
	a.mustCreate("b", "https://x.example/?utm_campaign=promo")
	a.mustRedirect("/a")
	// Day 2 is 1970-01-02, day 3 is 1970-01-03.
	a.clock.advance(24 * time.Hour)
	a.mustRedirect("/b")
	a.mustRedirect("/a")
	a.clock.advance(24 * time.Hour)
	a.mustRedirect("/b")
	cases := map[string]string{
		"/api/reports/campaigns":                               `{"campaigns":[{"utm_campaign":"launch","clicks":2},{"utm_campaign":"promo","clicks":2}]}`,
		"/api/reports/campaigns?from=1970-01-02&to=1970-01-02": `{"campaigns":[{"utm_campaign":"promo","clicks":1},{"utm_campaign":"launch","clicks":1}]}`,
		"/api/reports/links?from=1970-01-02":                   `{"links":[{"slug":"b","url":"https://x.example/?utm_campaign=promo","clicks":2},{"slug":"a","url":"https://x.example/?utm_campaign=launch","clicks":1}]}`,
		"/api/reports/links?to=1970-01-01":                     `{"links":[{"slug":"a","url":"https://x.example/?utm_campaign=launch","clicks":1},{"slug":"b","url":"https://x.example/?utm_campaign=promo","clicks":0}]}`,
		"/api/reports/links?from=&to=":                         `{"links":[{"slug":"a","url":"https://x.example/?utm_campaign=launch","clicks":2},{"slug":"b","url":"https://x.example/?utm_campaign=promo","clicks":2}]}`,
	}
	for path, want := range cases {
		r := a.call("GET", path, auth)
		if r.Code != 200 || r.Body.String() != want {
			t.Errorf("GET %s = %d %s, want %s", path, r.Code, r.Body, want)
		}
	}
}

func TestReportWithBadDateRangeIs400(t *testing.T) {
	a := newTestApp(t)
	bad := a.call("GET", "/api/reports/campaigns?from=yesterday", auth)
	if bad.Code != 400 || !strings.Contains(bad.Body.String(), "from must be a date") {
		t.Fatalf("from=yesterday = %d %s", bad.Code, bad.Body)
	}
	for _, p := range []string{
		"/api/reports/links?from=1970-01-05&to=1970-01-01",
		"/api/reports/links?to=1970-13-01",
	} {
		if code := a.call("GET", p, auth).Code; code != 400 {
			t.Errorf("GET %s = %d, want 400", p, code)
		}
	}
	if code := a.call("GET", "/api/reports/links?from=yesterday").Code; code != 401 {
		t.Errorf("no token = %d, want 401", code)
	}
}

func TestClickThatCantBeSavedStillRedirects(t *testing.T) {
	a := newTestApp(t)
	a.mustCreate("go", "https://example.com/")
	// A folder where clicks.tsv should be makes appending fail.
	if err := os.Mkdir(ClicksFile(a.Store().Dir()), 0o755); err != nil {
		t.Fatal(err)
	}
	if loc := a.mustRedirect("/go").Header().Get("Location"); loc != "https://example.com/" {
		t.Fatalf("Location = %q", loc)
	}
	if !strings.Contains(a.log.String(), "click on 'go' not saved") {
		t.Fatalf("log = %q", a.log)
	}
}

func TestUnreadableStorageIs500(t *testing.T) {
	a := newTestApp(t)
	if err := os.MkdirAll(a.Store().Dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(LinksFile(a.Store().Dir()), []byte("x\thttps://x.example/\xff\tt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := a.call("GET", "/x")
	if r.Code != 500 || r.Body.String() != `{"error":"storage file is not valid UTF-8"}` {
		t.Fatalf("GET /x = %d %s", r.Code, r.Body)
	}
	if err := os.Remove(LinksFile(a.Store().Dir())); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(LinksFile(a.Store().Dir()), 0o755); err != nil {
		t.Fatal(err)
	}
	if r := a.call("GET", "/api/links", auth); r.Code != 500 || r.Body.String() != `{"error":"storage error"}` {
		t.Fatalf("list = %d %s", r.Code, r.Body)
	}
}

func TestConfigNeverPrintsTheToken(t *testing.T) {
	cfg := Config{DataDir: "data", Token: testToken}
	for _, s := range []string{fmt.Sprint(cfg), fmt.Sprintf("%+v", cfg), fmt.Sprintf("%#v", cfg)} {
		if strings.Contains(s, testToken) {
			t.Fatalf("printed the token: %s", s)
		}
	}
}

// The end-to-end tests below run the app behind a real HTTP server on 127.0.0.1:0.

func newLoopbackServer(t *testing.T) (*testApp, *httptest.Server, *http.Client) {
	t.Helper()
	a := newTestApp(t)
	srv := httptest.NewServer(a)
	t.Cleanup(srv.Close)
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return a, srv, client
}

func send(t *testing.T, c *http.Client, method, url, body string, headers ...string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range headers {
		k, v, _ := strings.Cut(h, ": ")
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(b)
}

func TestEndToEndOverLoopback(t *testing.T) {
	a, srv, c := newLoopbackServer(t)
	if !strings.HasPrefix(srv.URL, "http://127.0.0.1:") {
		t.Fatalf("server is not on loopback: %s", srv.URL)
	}
	dest := "https://shop.example/?utm_source=newsletter&utm_medium=email&utm_campaign=black-friday"
	resp, body := send(t, c, "POST", srv.URL+"/api/links", `{"slug":"bf","url":"`+dest+`"}`, auth)
	if resp.StatusCode != 201 {
		t.Fatalf("create = %d %s", resp.StatusCode, body)
	}
	for i := 0; i < 3; i++ {
		resp, _ := send(t, c, "GET", srv.URL+"/bf", "", "Referer: https://mail.example/")
		if resp.StatusCode != 302 || resp.Header.Get("Location") != dest || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("visit = %d %v", resp.StatusCode, resp.Header)
		}
	}
	resp, body = send(t, c, "PUT", srv.URL+"/api/links/bf", `{"url":"https://shop.example/?utm_campaign=cyber-monday"}`, auth)
	if resp.StatusCode != 200 {
		t.Fatalf("edit = %d %s", resp.StatusCode, body)
	}
	send(t, c, "GET", srv.URL+"/bf", "")
	_, body = send(t, c, "GET", srv.URL+"/api/reports/campaigns", "", auth)
	if want := `{"campaigns":[{"utm_campaign":"black-friday","clicks":3},{"utm_campaign":"cyber-monday","clicks":1}]}`; body != want {
		t.Fatalf("campaigns = %s", body)
	}
	resp, _ = send(t, c, "DELETE", srv.URL+"/api/links/bf", "", auth)
	if resp.StatusCode != 204 {
		t.Fatalf("delete = %d", resp.StatusCode)
	}
	if resp, _ := send(t, c, "GET", srv.URL+"/bf", ""); resp.StatusCode != 404 {
		t.Fatalf("after delete = %d", resp.StatusCode)
	}

	// The files on disk are the documented TSV format.
	links, err := os.ReadFile(LinksFile(a.Store().Dir()))
	if err != nil {
		t.Fatal(err)
	}
	if len(links) != 0 {
		t.Fatalf("links.tsv = %q, want empty", links)
	}
	clicks, err := os.ReadFile(ClicksFile(a.Store().Dir()))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(clicks), "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("clicks.tsv has %d lines", len(lines))
	}
	if want := "1970-01-01T00:00:00Z\tbf\thttps://mail.example/\tnewsletter\temail\tblack-friday\t\t"; lines[0] != want {
		t.Fatalf("first click line = %q, want %q", lines[0], want)
	}
}

func TestEndToEndConcurrentClicksAreAllCounted(t *testing.T) {
	_, srv, c := newLoopbackServer(t)
	if resp, body := send(t, c, "POST", srv.URL+"/api/links", `{"slug":"hot","url":"https://example.com/?utm_campaign=rush"}`, auth); resp.StatusCode != 201 {
		t.Fatalf("create = %d %s", resp.StatusCode, body)
	}
	const n = 50
	done := make(chan int, n)
	for i := 0; i < n; i++ {
		go func() {
			resp, err := c.Get(srv.URL + "/hot")
			if err != nil {
				done <- 0
				return
			}
			resp.Body.Close()
			done <- resp.StatusCode
		}()
	}
	for i := 0; i < n; i++ {
		if code := <-done; code != 302 {
			t.Fatalf("visit = %d", code)
		}
	}
	_, body := send(t, c, "GET", srv.URL+"/api/reports/campaigns", "", auth)
	if want := fmt.Sprintf(`{"campaigns":[{"utm_campaign":"rush","clicks":%d}]}`, n); body != want {
		t.Fatalf("campaigns = %s", body)
	}
}

package links

import (
	"reflect"
	"strings"
	"testing"
)

func TestCampaignReportGroupsByDestinationCampaign(t *testing.T) {
	s := newTestStore(t)
	springA := mustAdd(t, s, "spring-a", "https://a.example/?utm_campaign=spring&utm_source=email", "t0")
	springB := mustAdd(t, s, "spring-b", "https://b.example/?utm_source=ads&utm_campaign=spring", "t0")
	fall := mustAdd(t, s, "fall", "https://a.example/?utm_campaign=fall", "t0")
	plain := mustAdd(t, s, "plain", "https://a.example/", "t0")
	mustClick(t, s, fall, "", "t1")
	mustClick(t, s, springA, "", "t2")
	mustClick(t, s, springB, "", "t3")
	mustClick(t, s, plain, "", "t4")
	mustClick(t, s, springA, "", "t5")
	want := []CampaignClicks{{"spring", 3}, {"fall", 1}, {NoCampaign, 1}}
	if got := ClicksByCampaign(mustClicks(t, s)); !reflect.DeepEqual(got, want) {
		t.Fatalf("report = %+v, want %+v", got, want)
	}
}

func TestLinkReportCountsEveryLinkIncludingUnclicked(t *testing.T) {
	links := []Link{
		{Slug: "a", URL: "https://a.example/"},
		{Slug: "b", URL: "https://b.example/"},
		{Slug: "c", URL: "https://c.example/"},
	}
	clicks := []Click{{At: "t1", Slug: "c"}, {At: "t2", Slug: "a"}, {At: "t3", Slug: "c"}, {At: "t4", Slug: "gone"}}
	want := []LinkClicks{
		{"c", "https://c.example/", 2},
		{"a", "https://a.example/", 1},
		{"b", "https://b.example/", 0},
	}
	if got := ClicksByLink(links, clicks); !reflect.DeepEqual(got, want) {
		t.Fatalf("report = %+v, want %+v", got, want)
	}
}

func TestNoClicksMeansEmptyCampaignReport(t *testing.T) {
	if got := ClicksByCampaign(nil); len(got) != 0 {
		t.Fatalf("report = %+v", got)
	}
}

func clicksAt(pairs ...string) []Click {
	var out []Click
	for i := 0; i < len(pairs); i += 2 {
		out = append(out, Click{At: pairs[i], Slug: pairs[i+1]})
	}
	return out
}

func slugsIn(t *testing.T, clicks []Click, from, to string) []string {
	t.Helper()
	r, err := NewDateRange(from, to)
	if err != nil {
		t.Fatalf("NewDateRange(%q, %q): %v", from, to, err)
	}
	var out []string
	for _, c := range ClicksIn(clicks, r) {
		out = append(out, c.Slug)
	}
	return out
}

func TestDateRangeKeepsBothEndDays(t *testing.T) {
	clicks := clicksAt(
		"2026-11-30T23:59:59Z", "a",
		"2026-12-01T00:00:00Z", "b",
		"2026-12-15T12:00:00Z", "c",
		"2026-12-31T23:59:59Z", "d",
		"2027-01-01T00:00:00Z", "e",
	)
	cases := []struct {
		from, to string
		want     []string
	}{
		{"2026-12-01", "2026-12-31", []string{"b", "c", "d"}},
		{"2026-12-15", "", []string{"c", "d", "e"}},
		{"", "2026-12-01", []string{"a", "b"}},
		{"2026-12-15", "2026-12-15", []string{"c"}},
		{"", "", []string{"a", "b", "c", "d", "e"}},
	}
	for _, c := range cases {
		if got := slugsIn(t, clicks, c.from, c.to); !reflect.DeepEqual(got, c.want) {
			t.Errorf("from %q to %q = %v, want %v", c.from, c.to, got, c.want)
		}
	}
}

func TestDateRangeMustBeRealDatesInOrder(t *testing.T) {
	cases := []struct{ from, to, wantIn string }{
		{"2026-12-01", "2026-12-31", ""},
		{"2026-12-1", "", "from"},
		{"", "2026-02-30", "to"},
		{"2026-12-26T00:00:00Z", "", "from"},
		{"+026-12-26", "", "from"},
		{"2026-12-31", "2026-12-01", "after"},
	}
	for _, c := range cases {
		_, err := NewDateRange(c.from, c.to)
		switch {
		case c.wantIn == "" && err != nil:
			t.Errorf("(%q, %q): unexpected %v", c.from, c.to, err)
		case c.wantIn != "" && (err == nil || !strings.Contains(err.Error(), c.wantIn)):
			t.Errorf("(%q, %q): err = %v, want it to mention %q", c.from, c.to, err, c.wantIn)
		}
	}
}

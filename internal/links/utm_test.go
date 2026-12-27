package links

import "testing"

func TestUTMOfReadsAllFiveAndDecodes(t *testing.T) {
	got := UTMOf("https://example.com/pricing?utm_source=news%20letter&utm_medium=email&utm_campaign=spring+sale&utm_content=hero&utm_term=crm")
	want := UTM{Source: "news letter", Medium: "email", Campaign: "spring sale", Content: "hero", Term: "crm"}
	if got != want {
		t.Fatalf("UTMOf = %+v, want %+v", got, want)
	}
}

func TestUTMOfIgnoresFragmentAndUnrelatedParameters(t *testing.T) {
	got := UTMOf("https://example.com/?ref=x&utm_campaign=launch#utm_source=nope")
	if got.Campaign != "launch" || got.Source != "" {
		t.Fatalf("UTMOf = %+v", got)
	}
}

func TestUTMOfFirstOccurrenceWins(t *testing.T) {
	got := UTMOf("https://example.com/?utm_campaign=first&utm_campaign=second")
	if got.Campaign != "first" {
		t.Fatalf("campaign = %q, want first", got.Campaign)
	}
}

func TestUTMOfWithoutQuery(t *testing.T) {
	if got := UTMOf("https://example.com/a"); got != (UTM{}) {
		t.Fatalf("UTMOf = %+v, want empty", got)
	}
}

func TestUTMOfKeepsMalformedEscapeRaw(t *testing.T) {
	if got := UTMOf("https://example.com/?utm_campaign=100%off"); got.Campaign != "100%off" {
		t.Fatalf("campaign = %q", got.Campaign)
	}
}

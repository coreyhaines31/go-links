package links

import (
	"fmt"
	"sort"
	"time"
)

// LinkClicks is the number of clicks on one short link.
type LinkClicks struct {
	Slug   string `json:"slug"`
	URL    string `json:"url"`
	Clicks uint64 `json:"clicks"`
}

// CampaignClicks is the number of clicks on links whose destination carries one
// utm_campaign.
type CampaignClicks struct {
	Campaign string `json:"utm_campaign"`
	Clicks   uint64 `json:"clicks"`
}

// NoCampaign is the campaign name reported for clicks whose destination has no
// utm_campaign.
const NoCampaign = "(none)"

// ClicksByLink counts clicks per link, most clicked first, including links nobody has
// clicked yet. Ties keep the order the links were created in.
func ClicksByLink(links []Link, clicks []Click) []LinkClicks {
	counts := map[string]uint64{}
	for _, c := range clicks {
		counts[c.Slug]++
	}
	out := make([]LinkClicks, 0, len(links))
	for _, l := range links {
		out = append(out, LinkClicks{Slug: l.Slug, URL: l.URL, Clicks: counts[l.Slug]})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Clicks > out[j].Clicks })
	return out
}

// ClicksByCampaign counts clicks per utm_campaign, most clicked first. Ties keep the order
// each campaign was first clicked in.
func ClicksByCampaign(clicks []Click) []CampaignClicks {
	index := map[string]int{}
	out := []CampaignClicks{}
	for _, c := range clicks {
		name := c.UTM.Campaign
		if name == "" {
			name = NoCampaign
		}
		i, ok := index[name]
		if !ok {
			i = len(out)
			index[name] = i
			out = append(out, CampaignClicks{Campaign: name})
		}
		out[i].Clicks++
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Clicks > out[j].Clicks })
	return out
}

// DateRange is an inclusive range of UTC dates, each YYYY-MM-DD or "" for no bound.
type DateRange struct {
	From string
	To   string
}

// BadDateRangeError says why a date range was refused.
type BadDateRangeError struct{ Message string }

func (e *BadDateRangeError) Error() string { return e.Message }

// NewDateRange checks that from and to are "" or strict YYYY-MM-DD dates and that from is
// not after to.
func NewDateRange(from, to string) (DateRange, error) {
	if err := checkDate("from", from); err != nil {
		return DateRange{}, err
	}
	if err := checkDate("to", to); err != nil {
		return DateRange{}, err
	}
	if from != "" && to != "" && from > to {
		return DateRange{}, &BadDateRangeError{fmt.Sprintf("from (%s) is after to (%s)", from, to)}
	}
	return DateRange{From: from, To: to}, nil
}

// ClicksIn returns the clicks whose UTC date is within r, both ends included.
func ClicksIn(clicks []Click, r DateRange) []Click {
	var out []Click
	for _, c := range clicks {
		day := c.At
		if len(day) >= 10 {
			day = day[:10]
		}
		if (r.From == "" || day >= r.From) && (r.To == "" || day <= r.To) {
			out = append(out, c)
		}
	}
	return out
}

func checkDate(name, value string) error {
	if value == "" {
		return nil
	}
	if _, err := time.Parse("2006-01-02", value); err != nil || len(value) != 10 {
		return &BadDateRangeError{fmt.Sprintf("%s must be a date like 2026-12-26, not '%s'", name, value)}
	}
	return nil
}

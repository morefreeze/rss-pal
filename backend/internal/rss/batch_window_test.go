package rss

import (
	"fmt"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/model"
	"github.com/mmcdole/gofeed"
)

func TestBatchInitialFairShares(t *testing.T) {
	for _, feeds := range []int{2, 30, 44, 50, 301, 5000} {
		total, smallest, largest := 0, 300, 0
		for i := 0; i < feeds; i++ {
			q := BatchInitialShare(feeds, i)
			total += q
			smallest, largest = min(smallest, q), max(largest, q)
		}
		if total != 300 || largest-smallest > 1 || (feeds <= 300 && smallest < 1) {
			t.Fatalf("%d feeds: shares %d..%d, total %d", feeds, smallest, largest, total)
		}
	}
}

func TestBatchInitialWindowAndCap(t *testing.T) {
	now := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *time.Time { ts := now.Add(d); return &ts }
	item := func(name string, d time.Duration) *gofeed.Item {
		return &gofeed.Item{Link: name, PublishedParsed: at(d)}
	}
	items := []*gofeed.Item{item("too old", -7*24*time.Hour-time.Second), {Link: "undated"}, {Link: "updated", UpdatedParsed: at(-2 * time.Hour)}, item("boundary", -7*24*time.Hour), item("newest", -time.Hour), item("future", time.Second), item("newest", -time.Hour)}
	for _, tc := range []struct {
		cap  int
		want string
	}{{0, "[]"}, {2, "[newest updated]"}, {10, "[newest updated boundary]"}} {
		var got []string
		for _, item := range SelectBatchInitialItems(items, now, tc.cap) {
			got = append(got, item.Link)
		}
		if fmt.Sprint(got) != tc.want {
			t.Errorf("budget %d: got %v, want %s", tc.cap, got, tc.want)
		}
	}
}

func TestSubscriptionFeedItemsPreservesSingleAndIncremental(t *testing.T) {
	now := time.Now().UTC()
	old := now.Add(-10 * 24 * time.Hour)
	items := []*gofeed.Item{{Link: "old", PublishedParsed: &old}, {Link: "undated"}}
	quota := 5
	for _, tc := range []struct {
		feed model.Feed
		want int
	}{
		{model.Feed{}, 2}, {model.Feed{BatchInitialRemaining: &quota}, 0}, {model.Feed{BatchInitialRemaining: &quota, BatchObservedAt: &now}, 2},
	} {
		if got := len(SubscriptionFeedItems(tc.feed, items, now)); got != tc.want {
			t.Errorf("got %d items, want %d", got, tc.want)
		}
	}
}

func TestBatchHistoricalItemPolicy(t *testing.T) {
	now := time.Now().UTC()
	old, recent := now.Add(-time.Second), now.Add(time.Second)
	seen := BatchUndatedKeys([]*gofeed.Item{{GUID: "abc", Link: "old"}, {Link: "no-guid"}, {Link: "dated", UpdatedParsed: &old}})
	for _, tc := range []struct {
		item gofeed.Item
		want bool
	}{
		{gofeed.Item{Link: "changed", GUID: "abc"}, true}, {gofeed.Item{Link: "no-guid"}, true}, {gofeed.Item{Link: "new"}, false},
		{gofeed.Item{Link: "dated", PublishedParsed: &old}, true}, {gofeed.Item{Link: "dated-new", PublishedParsed: &recent}, false},
		{gofeed.Item{Link: "dated", PublishedParsed: &now}, true}, {gofeed.Item{Link: "changed", GUID: "abc", PublishedParsed: &recent}, true},
	} {
		if got := BatchHistoricalItem(&tc.item, now, seen); got != tc.want {
			t.Errorf("%+v: got %v", tc.item, got)
		}
	}
}

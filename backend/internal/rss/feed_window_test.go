package rss

import (
	"fmt"
	"testing"
	"time"

	"github.com/mmcdole/gofeed"
)

func TestSelectInitialFeedItemsCapsAtTenOrNinetyDays(t *testing.T) {
	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)

	t.Run("more than 10 recent items keeps newest 10 even if oldest-first", func(t *testing.T) {
		var items []*gofeed.Item
		for i := 25; i >= 1; i-- {
			pub := now.AddDate(0, 0, -i)
			items = append(items, &gofeed.Item{
				Title:           fmt.Sprintf("Post %d", i),
				Link:            fmt.Sprintf("https://example.com/%d", i),
				PublishedParsed: &pub,
			})
		}
		got := SelectInitialFeedItems(items, now)
		if len(got) != InitialFetchMaxArticles {
			t.Fatalf("got %d items, want %d", len(got), InitialFetchMaxArticles)
		}
		if got[0].Link != "https://example.com/1" || got[9].Link != "https://example.com/10" {
			t.Fatalf("unexpected order: first=%s last=%s", got[0].Link, got[9].Link)
		}
	})

	t.Run("fewer than 10 within 90 days takes smaller set", func(t *testing.T) {
		var items []*gofeed.Item
		for _, ageDays := range []int{5, 30, 89, 91, 180, 400} {
			pub := now.AddDate(0, 0, -ageDays)
			items = append(items, &gofeed.Item{
				Title:           fmt.Sprintf("Age %d", ageDays),
				Link:            fmt.Sprintf("https://example.com/%d", ageDays),
				PublishedParsed: &pub,
			})
		}
		got := SelectInitialFeedItems(items, now)
		if len(got) != 3 {
			t.Fatalf("got %d items, want 3", len(got))
		}
		if got[0].Link != "https://example.com/5" || got[2].Link != "https://example.com/89" {
			t.Fatalf("unexpected items: %v", got)
		}
	})

	t.Run("all items older than 90 days yields empty", func(t *testing.T) {
		old := now.AddDate(0, 0, -120)
		got := SelectInitialFeedItems([]*gofeed.Item{{Link: "https://example.com/old", PublishedParsed: &old}}, now)
		if len(got) != 0 {
			t.Fatalf("got %d items, want 0", len(got))
		}
	})

	t.Run("undated items preserve order and cap at 10", func(t *testing.T) {
		var items []*gofeed.Item
		for i := 0; i < 15; i++ {
			items = append(items, &gofeed.Item{Link: fmt.Sprintf("https://example.com/%d", i)})
		}
		got := SelectInitialFeedItems(items, now)
		if len(got) != 10 {
			t.Fatalf("got %d items, want 10", len(got))
		}
		if got[0].Link != "https://example.com/0" || got[9].Link != "https://example.com/9" {
			t.Fatalf("undated order altered: first=%s last=%s", got[0].Link, got[9].Link)
		}
	})
}

func TestSubsequentFetchCutoff(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

	recentFeed := now.Add(-2 * time.Hour)
	got := SubsequentFetchCutoff(recentFeed, now)
	want := recentFeed.Add(-SubsequentFetchCreatedGrace)
	if !got.Equal(want) {
		t.Fatalf("recent feed cutoff = %v, want %v", got, want)
	}

	oldFeed := now.AddDate(-1, 0, 0)
	got = SubsequentFetchCutoff(oldFeed, now)
	want = now.Add(-InitialFetchMaxAge)
	if !got.Equal(want) {
		t.Fatalf("old feed cutoff = %v, want %v", got, want)
	}
}

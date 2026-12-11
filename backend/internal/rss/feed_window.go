package rss

import (
	"sort"
	"time"

	"github.com/mmcdole/gofeed"
)

const (
	// InitialFetchMaxArticles caps how many items are ingested on a feed's first fetch.
	InitialFetchMaxArticles = 10
	// InitialFetchMaxAge caps how old an item may be on a feed's first fetch and
	// serves as the lower bound for historical filtering on subsequent fetches.
	InitialFetchMaxAge = 90 * 24 * time.Hour
	// SubsequentFetchCreatedGrace keeps a 24h buffer before feed.CreatedAt so
	// date-only timestamps and timezone skew never drop newly published items.
	SubsequentFetchCreatedGrace = 24 * time.Hour
)

// SelectInitialFeedItems enforces the initial-subscription cap: retain at most
// InitialFetchMaxArticles items published within InitialFetchMaxAge of now
// (whichever is smaller). Dated items are ordered newest-first; undated items
// retain their original feed order.
func SelectInitialFeedItems(items []*gofeed.Item, now time.Time) []*gofeed.Item {
	cutoff := now.UTC().Add(-InitialFetchMaxAge)
	type candidate struct {
		item *gofeed.Item
		pub  *time.Time
	}
	filtered := make([]candidate, 0, len(items))
	for _, it := range items {
		if it == nil || it.Link == "" {
			continue
		}
		pub := PublishedTime(it.PublishedParsed, it.UpdatedParsed)
		if pub != nil && pub.UTC().Before(cutoff) {
			continue
		}
		filtered = append(filtered, candidate{item: it, pub: pub})
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		pi, pj := filtered[i].pub, filtered[j].pub
		if pi != nil && pj != nil {
			return pi.UTC().After(pj.UTC())
		}
		return pi != nil && pj == nil
	})
	if len(filtered) > InitialFetchMaxArticles {
		filtered = filtered[:InitialFetchMaxArticles]
	}
	out := make([]*gofeed.Item, len(filtered))
	for i, c := range filtered {
		out[i] = c.item
	}
	return out
}

// SubsequentFetchCutoff returns the earliest publication time eligible for
// creating new articles on an already-initialized feed, preventing historical
// items skipped during initial ingestion from trickling in on later polls.
func SubsequentFetchCutoff(feedCreatedAt, now time.Time) time.Time {
	cutoff := now.UTC().Add(-InitialFetchMaxAge)
	if !feedCreatedAt.IsZero() {
		createdFloor := feedCreatedAt.UTC().Add(-SubsequentFetchCreatedGrace)
		if createdFloor.After(cutoff) {
			cutoff = createdFloor
		}
	}
	return cutoff
}

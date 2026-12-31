package rss

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"sort"
	"time"

	"github.com/bytedance/rss-pal/internal/model"
	"github.com/mmcdole/gofeed"
)

const BatchInitialMaxArticles = 300
const BatchInitialMaxAge = 7 * 24 * time.Hour

// BatchInitialShare statically partitions the budget so independent workers,
// retries and fast publishers cannot take slots belonging to other feeds.
func BatchInitialShare(total, index int) int {
	if total < 1 || index < 0 || index >= total {
		return 0
	}
	share := BatchInitialMaxArticles / total
	if index < BatchInitialMaxArticles%total {
		share++
	}
	return share
}

func SelectBatchInitialItems(items []*gofeed.Item, now time.Time, limit int) []*gofeed.Item {
	if limit <= 0 {
		return nil
	}
	cutoff := now.Add(-BatchInitialMaxAge)
	type datedItem struct {
		item *gofeed.Item
		pub  time.Time
	}
	var recent []datedItem
	for _, item := range items {
		if item == nil || item.Link == "" {
			continue
		}
		if pub := PublishedTime(item.PublishedParsed, item.UpdatedParsed); pub != nil && !pub.Before(cutoff) && !pub.After(now) {
			recent = append(recent, datedItem{item, pub.UTC()})
		}
	}
	sort.SliceStable(recent, func(i, j int) bool { return recent[i].pub.After(recent[j].pub) })
	out := make([]*gofeed.Item, 0, min(limit, len(recent)))
	seen := make(map[string]bool)
	for _, entry := range recent {
		key := batchItemKey(entry.item)
		if seen[key] || seen[entry.item.Link] {
			continue
		}
		seen[key], seen[entry.item.Link] = true, true
		out = append(out, entry.item)
		if len(out) == limit {
			break
		}
	}
	return out
}

func batchItemKey(item *gofeed.Item) string {
	value := "url:" + item.Link
	if item.GUID != "" {
		value = "guid:" + item.GUID
	}
	key := sha256.Sum256([]byte(value))
	return hex.EncodeToString(key[:])
}

// BatchUndatedKeys records the initial undated snapshot so truly new undated
// items are still eligible on subsequent polls, but old undated items are not.
func BatchUndatedKeys(items []*gofeed.Item) []string {
	seen := map[string]struct{}{}
	for _, item := range items {
		if item != nil && item.Link != "" && PublishedTime(item.PublishedParsed, item.UpdatedParsed) == nil {
			seen[batchItemKey(item)] = struct{}{}
		}
	}
	keys := make([]string, 0, len(seen))
	for key := range seen {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func BatchHistoricalItem(item *gofeed.Item, observedAt time.Time, undatedKeys []string) bool {
	if pub := PublishedTime(item.PublishedParsed, item.UpdatedParsed); pub != nil && !pub.After(observedAt) {
		return true
	}
	_, seen := slices.BinarySearch(undatedKeys, batchItemKey(item))
	return seen
}

// SubscriptionFeedItems keeps the established single-feed policy and applies
// batch selection to both worker and user-triggered first checks.
func SubscriptionFeedItems(feed model.Feed, items []*gofeed.Item, now time.Time) []*gofeed.Item {
	if feed.BatchInitialRemaining != nil {
		if feed.BatchObservedAt == nil {
			return SelectBatchInitialItems(items, now, min(*feed.BatchInitialRemaining, InitialFetchMaxArticles))
		}
		return items
	}
	if feed.LastFetchedAt == nil {
		return SelectInitialFeedItems(items, now)
	}
	return items
}

package api

import (
	"log"
	"net/http"
	"sort"
	"strings"

	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/rss"
	"github.com/gin-gonic/gin"
)

const maxBatchFeeds = 5000 // the same limit as the OPML file parser

type feedImportResult struct {
	Status string      `json:"status"`
	Reason string      `json:"reason,omitempty"`
	Feed   *model.Feed `json:"feed,omitempty"`
}

// CreateBatch creates subscriptions only. Initial article ingestion happens
// off-request, under the limits assigned in this same RLS transaction.
func (h *FeedHandler) CreateBatch(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8<<20)
	var request struct {
		Feeds []model.AddFeedRequest `json:"feeds"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || len(request.Feeds) == 0 || len(request.Feeds) > maxBatchFeeds {
		c.JSON(http.StatusBadRequest, gin.H{"error": "每次可导入 1–5000 个订阅源"})
		return
	}
	owner := getOwnerID(c)
	results := make([]feedImportResult, len(request.Feeds))
	type candidate struct {
		index int
		feed  *model.Feed
	}
	candidates := make([]candidate, 0, len(request.Feeds))
	for i, entry := range request.Feeds {
		normalized, err := normalizeFeedURL(entry.URL)
		if err == nil {
			err = validatePublicURL(normalized)
		}
		feedType := entry.FeedType
		if feedType == "" {
			feedType = "rss"
		}
		if err != nil || len(normalized) > 8192 || !rss.IsNetworkFeedURL(normalized) ||
			(feedType != "rss" && feedType != "html" && feedType != "youtube" && feedType != "podcast") {
			results[i] = feedImportResult{Status: "failed", Reason: "无效的公开订阅地址或类型"}
			continue
		}
		candidates = append(candidates, candidate{i, &model.Feed{URL: normalized, Title: strings.TrimSpace(entry.Title), FeedType: feedType, OwnerID: owner, FetchIntervalMin: 60, IsActive: true, Status: "active", ExpandLinks: entry.ExpandLinks}})
	}
	// Stable order prevents reversed batches deadlocking on unique index locks;
	// returned results retain the original order.
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].feed.URL < candidates[j].feed.URL })
	repo := h.repo.WithCtx(c)
	ids := make([]int, 0, len(candidates))
	fail := func(err error) {
		log.Printf("batch feed import failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法保存本批订阅，请重试"})
	}
	for _, item := range candidates {
		created, err := repo.CreateImportFeed(item.feed)
		if err != nil {
			fail(err)
			return
		}
		if !created {
			results[item.index] = feedImportResult{Status: "duplicate", Reason: "已存在或批次内重复"}
			continue
		}
		ids = append(ids, item.feed.ID)
		results[item.index] = feedImportResult{Status: "success", Reason: "已添加", Feed: item.feed}
	}
	if len(ids) > 0 {
		shares := make([]int, len(ids))
		for i := range shares {
			shares[i] = rss.BatchInitialShare(len(ids), i)
		}
		if err := repo.AssignImportShares(ids, shares); err != nil {
			fail(err)
			return
		}
		if h.backup != nil {
			afterCommit(c, h.backup.TriggerAsync)
		}
	}
	jsonAfterCommit(c, http.StatusOK, gin.H{"results": results})
}

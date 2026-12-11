package api

import (
	"context"
	"errors"
	"time"

	"github.com/bytedance/rss-pal/internal/taskbudget"
	"github.com/gin-gonic/gin"
)

type AdminAIBudgetBucket struct {
	Bucket        string                  `json:"bucket"`
	Group         string                  `json:"group"`
	Label         string                  `json:"label"`
	Description   string                  `json:"description"`
	TodayAttempts int                     `json:"today_attempts"`
	ActiveLeases  int                     `json:"active_leases"`
	Overridden    bool                    `json:"overridden"`
	Effective     taskbudget.BucketLimits `json:"effective"`
	Default       taskbudget.BucketLimits `json:"default"`
}

type AdminAIBudgetsResponse struct {
	Revision    int64                 `json:"revision"`
	UTCDay      string                `json:"utc_day"`
	NextResetAt string                `json:"next_reset_at"`
	UpdatedAt   string                `json:"updated_at,omitempty"`
	Buckets     []AdminAIBudgetBucket `json:"buckets"`
}

type UpdateAdminAIBudgetsRequest struct {
	Revision  int64                               `json:"revision"`
	Overrides map[string]*taskbudget.BucketLimits `json:"overrides"`
}

type AdminAIBudgetsHandler struct {
	store *taskbudget.OverrideStore
}

func NewAdminAIBudgetsHandler(store *taskbudget.OverrideStore) *AdminAIBudgetsHandler {
	return &AdminAIBudgetsHandler{store: store}
}

func adminBudgetError(c *gin.Context, err error) {
	status, msg := 503, "任务额度配置暂时不可用，请稍后重试"
	var valErr *taskbudget.ValidationError
	if errors.As(err, &valErr) {
		status, msg = 400, valErr.Error()
	} else if errors.Is(err, taskbudget.ErrRevisionConflict) {
		status, msg = 409, err.Error()
	}
	c.JSON(status, gin.H{"error": msg})
}

func (h *AdminAIBudgetsHandler) buildResponse(ctx context.Context, rec taskbudget.OverrideRecord) (AdminAIBudgetsResponse, error) {
	bucketNames := make([]string, 0, len(taskbudget.EditableBuckets))
	for _, meta := range taskbudget.EditableBuckets {
		bucketNames = append(bucketNames, meta.Bucket)
	}
	utcDay, todayAttempts, activeLeases, err := h.store.UsageSnapshot(ctx, bucketNames)
	if err != nil {
		return AdminAIBudgetsResponse{}, err
	}

	nextResetAt := ""
	if dayTime, parseErr := time.Parse("2006-01-02", utcDay); parseErr == nil {
		nextResetAt = dayTime.UTC().Add(24 * time.Hour).Format(time.RFC3339)
	}
	updatedAt := ""
	if !rec.UpdatedAt.IsZero() {
		updatedAt = rec.UpdatedAt.UTC().Format(time.RFC3339)
	}

	basePolicies := h.store.BasePolicies()
	buckets := make([]AdminAIBudgetBucket, 0, len(taskbudget.EditableBuckets))
	for _, meta := range taskbudget.EditableBuckets {
		def := taskbudget.LimitsFromPolicy(basePolicies[meta.Bucket])
		eff := def
		overridden := false
		if ov, ok := rec.Overrides[meta.Bucket]; ok {
			eff = ov
			overridden = true
		}
		buckets = append(buckets, AdminAIBudgetBucket{
			Bucket:        meta.Bucket,
			Group:         meta.Group,
			Label:         meta.Label,
			Description:   meta.Description,
			TodayAttempts: todayAttempts[meta.Bucket],
			ActiveLeases:  activeLeases[meta.Bucket],
			Overridden:    overridden,
			Effective:     eff,
			Default:       def,
		})
	}

	return AdminAIBudgetsResponse{
		Revision:    rec.Revision,
		UTCDay:      utcDay,
		NextResetAt: nextResetAt,
		UpdatedAt:   updatedAt,
		Buckets:     buckets,
	}, nil
}

func (h *AdminAIBudgetsHandler) Get(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h == nil || h.store == nil {
		c.JSON(503, gin.H{"error": "任务额度配置暂时不可用，请稍后重试"})
		return
	}
	rec, err := h.store.Load(c.Request.Context())
	if err != nil {
		adminBudgetError(c, err)
		return
	}
	resp, err := h.buildResponse(c.Request.Context(), rec)
	if err != nil {
		adminBudgetError(c, err)
		return
	}
	c.JSON(200, resp)
}

func (h *AdminAIBudgetsHandler) Save(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h == nil || h.store == nil {
		c.JSON(503, gin.H{"error": "任务额度配置暂时不可用，请稍后重试"})
		return
	}
	var req UpdateAdminAIBudgetsRequest
	if !decodeAIConfig(c, &req) {
		return
	}
	rec, err := h.store.Save(c.Request.Context(), req.Revision, req.Overrides)
	if err != nil {
		adminBudgetError(c, err)
		return
	}
	resp, err := h.buildResponse(c.Request.Context(), rec)
	if err != nil {
		adminBudgetError(c, err)
		return
	}
	c.JSON(200, resp)
}

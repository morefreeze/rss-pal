package taskbudget

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Policies map[string]Policy

func LoadPolicies() (Policies, error) {
	overflow := true
	if raw := os.Getenv("TASK_PUBLIC_OVERFLOW"); raw != "" {
		var err error
		overflow, err = strconv.ParseBool(raw)
		if err != nil {
			return nil, fmt.Errorf("TASK_PUBLIC_OVERFLOW must be a boolean")
		}
	}
	out := Policies{}
	for key, limits := range map[string][4]int{
		"ai_auto": {100, 1000, 2, 4}, "ai_manual": {20, 1000, 2, 4}, "ai_briefing": {10, 200, 2, 4}, "interactive": {300, 10000, 2, 20},
		"fetch": {100, 5000, 2, 10}, "capture": {100, 5000, 2, 10}, "pdf": {10, 300, 1, 3}, "subscribe": {30, 1000, 2, 10},
		"subscription_fetch": {500, 5000, 2, 5},
		"background_fetch":   {500, 5000, 2, 5}, "background_ocr": {10, 100, 1, 2},
	} {
		for i, suffix := range []string{"DAILY", "GLOBAL_DAILY", "CONCURRENT", "GLOBAL_CONCURRENT"} {
			name := "TASK_" + strings.ToUpper(key) + "_" + suffix
			if raw := os.Getenv(name); raw != "" {
				v, err := strconv.Atoi(raw)
				if err != nil || v < 1 || v > 1000000 {
					return nil, EnvError(name)
				}
				limits[i] = v
			}
		}
		out[key] = Policy{Daily: limits[0], GlobalDaily: limits[1], Concurrent: limits[2], GlobalConcurrent: limits[3], Lease: 15 * time.Minute, PublicOverflow: overflow}
	}
	// Reserve 30% of the global ai_auto daily pool for other users/admin so one
	// heavy importer cannot borrow the entire platform budget via public overflow.
	aiAutoOverflowCap := 0.7
	if raw := os.Getenv("TASK_AI_AUTO_PUBLIC_OVERFLOW_MAX_RATIO"); raw != "" {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || v < 0 || v > 1 {
			return nil, fmt.Errorf("TASK_AI_AUTO_PUBLIC_OVERFLOW_MAX_RATIO must be a number in [0, 1]")
		}
		aiAutoOverflowCap = v
	}
	aiAuto := out["ai_auto"]
	aiAuto.PublicOverflowMaxRatio = aiAutoOverflowCap
	out["ai_auto"] = aiAuto

	for bucket, defaultAdminDaily := range map[string]int{
		"ai_auto":            500,
		"background_fetch":   2000,
		"subscription_fetch": 2000,
	} {
		name := "TASK_" + strings.ToUpper(bucket) + "_ADMIN_DAILY"
		adminDaily := defaultAdminDaily
		if raw := os.Getenv(name); raw != "" {
			v, err := strconv.Atoi(raw)
			if err != nil || v < 1 || v > 1000000 {
				return nil, EnvError(name)
			}
			adminDaily = v
		}
		p := out[bucket]
		p.AdminDaily = adminDaily
		out[bucket] = p
	}
	return out, nil
}

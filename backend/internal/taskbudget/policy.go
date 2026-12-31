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
		"ai_auto": {1000, 10000, 2, 4}, "ai_manual": {20, 1000, 2, 4}, "ai_briefing": {10, 200, 2, 4}, "interactive": {300, 10000, 2, 20},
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
	// Keep background_fetch isolated per user by default so a single heavy
	// importer cannot drain the global background_fetch budget via public overflow.
	bgOverflow := false
	if raw := os.Getenv("TASK_BACKGROUND_FETCH_PUBLIC_OVERFLOW"); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			return nil, fmt.Errorf("TASK_BACKGROUND_FETCH_PUBLIC_OVERFLOW must be a boolean")
		}
		bgOverflow = v
	}
	bg := out["background_fetch"]
	bg.PublicOverflow = bgOverflow
	out["background_fetch"] = bg

	for _, bucket := range []string{"background_fetch", "subscription_fetch"} {
		name := "TASK_" + strings.ToUpper(bucket) + "_ADMIN_DAILY"
		adminDaily := 2000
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

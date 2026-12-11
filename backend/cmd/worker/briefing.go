package main

import (
	"context"
	"github.com/bytedance/rss-pal/internal/taskbudget"
	"log"
	"os"
	"time"

	"github.com/bytedance/rss-pal/internal/ai"
	"github.com/bytedance/rss-pal/internal/api"
	"github.com/bytedance/rss-pal/internal/repository"
)

const briefingHourCST = 5

var briefingShanghai = time.FixedZone("Asia/Shanghai", 8*3600)

// nextBriefingFire returns the next 05:00 Asia/Shanghai strictly after `now`.
func nextBriefingFire(now time.Time) time.Time {
	n := now.In(briefingShanghai)
	target := time.Date(n.Year(), n.Month(), n.Day(), briefingHourCST, 0, 0, 0, briefingShanghai)
	if !target.After(n) {
		target = target.AddDate(0, 0, 1)
	}
	return target
}

func isMondayShanghai(t time.Time) bool {
	return t.In(briefingShanghai).Weekday() == time.Monday
}

type briefingDeps struct {
	articleRepo *repository.ArticleRepository
	dailyRepo   *repository.DailyDigestRepository
	weeklyRepo  *repository.WeeklyDigestRepository
	summarizer  *ai.Summarizer
}

// scheduleBriefingCron schedules paginated daily attempts every day at 05:00 Asia/Shanghai,
// and fireWeeklyForAllUsers additionally on Mondays. Mirrors scheduleDailyInterestCron.
// Dev hook: BRIEFING_RUN_NOW=1 fires both jobs immediately on startup.
func scheduleBriefingCron(deps briefingDeps) context.CancelFunc {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		runBriefingCatchUp(ctx, deps)
		if os.Getenv("BRIEFING_RUN_NOW") == "1" {
			log.Printf("briefing cron: BRIEFING_RUN_NOW=1 → firing immediately")
			fireBriefings(ctx, deps, time.Now())
		}
		for {
			next := nextBriefingFire(time.Now())
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Until(next)):
				log.Printf("briefing cron: firing at %s", time.Now().Format(time.RFC3339))
				fireBriefings(ctx, deps, time.Now())
			}
		}
	}()
	return cancel
}

// fireBriefings runs the daily job for the last 3 completed days (so a
// transient AI failure on one tick gets retried on the next), and the weekly
// job if `now` is Monday Asia/Shanghai. UserIDsMissing makes per-day work
// idempotent — already-generated users are skipped.
func fireBriefings(ctx context.Context, deps briefingDeps, now time.Time) {
	var weeks []time.Time
	if isMondayShanghai(now) {
		weeks = append(weeks, api.MondayLabel(now).AddDate(0, 0, -7))
	}
	runScheduledBriefings(ctx, deps, now, weeks)
}

// dailyBackoffSchedule is the exponential retry pattern after a failed AI
// call: wait 1m, 2m, 4m, 8m, 16m, 32m between attempts (7 total attempts
// ≈ 63 min). After all attempts are spent we write a SQL-Top-5 fallback row
// with no intro so the UI still surfaces articles for that day.
var dailyBackoffSchedule = []time.Duration{
	1 * time.Minute,
	2 * time.Minute,
	4 * time.Minute,
	8 * time.Minute,
	16 * time.Minute,
	32 * time.Minute,
}

// fireDailyAttemptForAllUsers makes one bounded pass over missing digests.
// The caller schedules any retry after other users, dates and weeklies run.
func fireDailyAttemptForAllUsers(ctx context.Context, deps briefingDeps, day time.Time, attempt int, final bool) bool {
	if deps.summarizer == nil {
		log.Printf("briefing: daily skipped, no summarizer (CLAUDE_API_KEY?)")
		return false
	}
	start, end := api.DailyWindow(day)
	retry, err := runDailyAttempt(ctx, attempt, final, func(after, limit int) ([]int, error) {
		return deps.dailyRepo.UserIDsMissingPage(day, after, limit)
	}, func(ctx context.Context, userID, attempt int) (bool, bool) {
		return generateOneDaily(ctx, deps, userID, day, start, end, attempt)
	}, func(ctx context.Context, userID int) {
		writeFallbackDaily(ctx, deps, userID, day, start, end)
	})
	if err != nil {
		log.Printf("briefing.daily: %v", err)
	}
	return retry
}

// generateOneDaily runs a single AI attempt. Returns (ok, fatal):
//   - ok=true: row written, done.
//   - fatal=true: no candidates / DB error — do not request a retry round.
//   - ok=false, fatal=false: AI parse / call failure — caller may retry.
func generateOneDaily(ctx context.Context, deps briefingDeps, userID int, day, start, end time.Time, attempt int) (ok, fatal bool) {
	arts, err := deps.articleRepo.GetTopArticlesInRange(userID, start, end, 20)
	if err != nil {
		log.Printf("briefing.daily user=%d: GetTopArticlesInRange: %v", userID, err)
		return false, true
	}
	if len(arts) == 0 {
		log.Printf("briefing.daily user=%d day=%s: no candidates, skip", userID, day.Format("2006-01-02"))
		return false, true
	}
	cands := make([]ai.DailyCandidate, len(arts))
	for i, a := range arts {
		cands[i] = ai.DailyCandidate{Idx: i, Title: a.Title, SummaryBrief: a.SummaryBrief}
	}
	cctx, cancel := context.WithTimeout(taskbudget.WithBucket(taskbudget.WithOwner(ctx, userID), "ai_briefing"), 3*time.Minute)
	defer cancel()
	select {
	case <-cctx.Done():
		return false, true
	case sumSem <- struct{}{}:
	}
	picks, intro, err := deps.summarizer.GenerateDailyDigest(cctx, cands)
	<-sumSem
	if err != nil {
		log.Printf("briefing.daily user=%d day=%s attempt=%d: ai parse: %v", userID, day.Format("2006-01-02"), attempt, err)
		return false, false
	}
	if len(picks) == 0 {
		return false, true
	}
	ids := make([]int, len(picks))
	for i, p := range picks {
		ids[i] = arts[p].ID
	}
	if err := deps.dailyRepo.Upsert(userID, day, intro, ids); err != nil {
		log.Printf("briefing.daily user=%d day=%s: upsert: %v", userID, day.Format("2006-01-02"), err)
		return false, true
	}
	log.Printf("briefing.daily user=%d day=%s: ok (%d picks, attempt=%d)", userID, day.Format("2006-01-02"), len(ids), attempt)
	return true, false
}

// writeFallbackDaily is invoked once all AI retries are spent. It writes a
// SQL Top 5 selection with an empty intro_text — frontend renders the article
// list and gracefully hides the intro card.
func writeFallbackDaily(ctx context.Context, deps briefingDeps, userID int, day, start, end time.Time) {
	arts, err := deps.articleRepo.GetTopArticlesInRange(userID, start, end, 5)
	if err != nil {
		log.Printf("briefing.daily user=%d day=%s: fallback GetTopArticlesInRange: %v", userID, day.Format("2006-01-02"), err)
		return
	}
	if len(arts) == 0 {
		log.Printf("briefing.daily user=%d day=%s: fallback: no candidates", userID, day.Format("2006-01-02"))
		return
	}
	ids := make([]int, len(arts))
	for i, a := range arts {
		ids[i] = a.ID
	}
	if err := deps.dailyRepo.Upsert(userID, day, "", ids); err != nil {
		log.Printf("briefing.daily user=%d day=%s: fallback upsert: %v", userID, day.Format("2006-01-02"), err)
		return
	}
	log.Printf("briefing.daily user=%d day=%s: fallback written (%d picks, no intro)", userID, day.Format("2006-01-02"), len(ids))
}

// fireWeeklyForAllUsers picks up users missing a weekly for `weekStart` and generates one each.
func fireWeeklyForAllUsers(ctx context.Context, deps briefingDeps, weekStart time.Time) {
	if deps.summarizer == nil {
		log.Printf("briefing: weekly skipped, no summarizer")
		return
	}
	end := weekStart.AddDate(0, 0, 7)
	err := forEachUserPage(ctx, func(after, limit int) ([]int, error) {
		return deps.weeklyRepo.UserIDsMissingPage(weekStart, after, limit)
	}, func(ctx context.Context, userID int) {
		select {
		case <-ctx.Done():
			return
		case sumSem <- struct{}{}:
		}
		defer func() { <-sumSem }()
		generateOneWeekly(ctx, deps, userID, weekStart, end)
	})
	if err != nil {
		log.Printf("briefing.weekly: %v", err)
	}
}

func generateOneWeekly(ctx context.Context, deps briefingDeps, userID int, weekStart, end time.Time) {
	arts, err := deps.articleRepo.GetTopArticlesInRange(userID, weekStart, end, 10)
	if err != nil {
		log.Printf("briefing.weekly user=%d: GetTopArticlesInRange: %v", userID, err)
		return
	}
	if len(arts) == 0 {
		log.Printf("briefing.weekly user=%d week=%s: no candidates, skip", userID, weekStart.Format("2006-01-02"))
		return
	}
	items := make([]ai.WeeklyDigestItem, len(arts))
	for i, a := range arts {
		items[i] = ai.WeeklyDigestItem{Title: a.Title, SummaryBrief: a.SummaryBrief}
	}
	cctx, cancel := context.WithTimeout(taskbudget.WithBucket(taskbudget.WithOwner(ctx, userID), "ai_briefing"), 3*time.Minute)
	defer cancel()
	intro, err := deps.summarizer.GenerateWeeklyIntro(cctx, items)
	if err != nil || intro == "" {
		if err != nil {
			log.Printf("briefing.weekly user=%d week=%s: ai: %v", userID, weekStart.Format("2006-01-02"), err)
		}
		return
	}
	ids := make([]int, len(arts))
	for i, a := range arts {
		ids[i] = a.ID
	}
	if err := deps.weeklyRepo.Upsert(userID, weekStart, intro, ids); err != nil {
		log.Printf("briefing.weekly user=%d week=%s: upsert: %v", userID, weekStart.Format("2006-01-02"), err)
		return
	}
	log.Printf("briefing.weekly user=%d week=%s: ok", userID, weekStart.Format("2006-01-02"))
}

// runBriefingCatchUp generates any missing dailies for the last 3 completed days
// and weeklies for the last 2 completed weeks. Called once at worker startup.
func runBriefingCatchUp(ctx context.Context, deps briefingDeps) {
	now := time.Now()
	runScheduledBriefings(ctx, deps, now, api.RecentCompletedWeekStarts(now, api.WeeklyCatchUpWeekCount))
}

func runScheduledBriefings(ctx context.Context, deps briefingDeps, now time.Time, weeks []time.Time) {
	today := api.TodayLabel(now)
	var days []time.Time
	for k := 1; k <= 3; k++ {
		days = append(days, today.AddDate(0, 0, -k))
	}
	runBriefingRounds(ctx, days, weeks, dailyBackoffSchedule, func(day time.Time, attempt int, final bool) bool {
		return fireDailyAttemptForAllUsers(ctx, deps, day, attempt, final)
	}, func(week time.Time) {
		fireWeeklyForAllUsers(ctx, deps, week)
	})
}

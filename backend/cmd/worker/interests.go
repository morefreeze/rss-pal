package main

import (
	"context"
	"github.com/bytedance/rss-pal/internal/taskbudget"
	"log"
	"os"
	"time"

	"github.com/bytedance/rss-pal/internal/ai"
	"github.com/bytedance/rss-pal/internal/repository"
)

// dailyHourCST is 04:00 UTC+8.
const dailyHourCST = 4

const decayFactor = 0.98

// scheduleDailyInterestCron arranges generateDailyInterests to run every 24h at
// 04:00 UTC+8. Stop the returned cancel func to abort. Survives missed wakeups
// (always reschedules from "now → next 04:00").
//
// Dev hook: setting INTERESTS_RUN_NOW=1 fires runDailyInterestJob once on startup
// before entering the regular schedule loop. INSIGHTS_RUN_NOW remains a legacy alias.
func scheduleDailyInterestCron(deps interestCronDeps) context.CancelFunc {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		if interestRunNowEnabled() {
			log.Printf("daily interest cron: INTERESTS_RUN_NOW=1 → firing immediately")
			runDailyInterestJob(ctx, deps)
		}
		for {
			next := nextDaily0400CST(time.Now())
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Until(next)):
				log.Printf("daily interest cron: firing at %s", time.Now().Format(time.RFC3339))
				runDailyInterestJob(ctx, deps)
			}
		}
	}()
	return cancel
}

func interestRunNowEnabled() bool {
	return os.Getenv("INTERESTS_RUN_NOW") == "1" || os.Getenv("INSIGHTS_RUN_NOW") == "1"
}

func nextDaily0400CST(now time.Time) time.Time {
	cst := time.FixedZone("CST", 8*3600)
	n := now.In(cst)
	target := time.Date(n.Year(), n.Month(), n.Day(), dailyHourCST, 0, 0, 0, cst)
	if !target.After(n) {
		target = target.Add(24 * time.Hour)
	}
	return target
}

type interestCronDeps struct {
	userRepo          *repository.UserRepository
	prefRepo          *repository.PreferenceRepository
	articleRepo       *repository.ArticleRepository
	userInterestsRepo *repository.UserInterestRepository
	templateRepo      *repository.TemplateRepository
	summarizer        *ai.Summarizer
	defaultModel      string
}

func runDailyInterestJob(ctx context.Context, deps interestCronDeps) {
	if err := deps.prefRepo.DecayAllTopics(decayFactor); err != nil {
		log.Printf("daily interest cron: DecayAllTopics: %v", err)
	}
	if err := deps.prefRepo.DecayAllTags(decayFactor); err != nil {
		log.Printf("daily interest cron: DecayAllTags: %v", err)
	}
	generateDailyInterests(ctx, deps)
}

func generateDailyInterests(ctx context.Context, deps interestCronDeps) {
	after := 0
	for ctx.Err() == nil {
		users, err := deps.userRepo.ListPage(after, workerPageSize)
		if err != nil {
			log.Printf("daily interest cron: ListPage users: %v", err)
			return
		}
		if len(users) == 0 {
			return
		}
		after = users[len(users)-1].ID
		for _, u := range users {
			if ctx.Err() != nil {
				return
			}
			topics, _ := deps.prefRepo.GetTopics(u.ID)
			tags, _ := deps.prefRepo.GetTags(u.ID)
			if len(topics) == 0 && len(tags) == 0 {
				continue
			}
			titles, _ := deps.prefRepo.GetRecentReadTitles(u.ID, 20)
			candidates, err := deps.articleRepo.GetInterestCandidates(u.ID, 40, 10)
			if err != nil {
				log.Printf("daily interest cron: user %d GetInterestCandidates: %v", u.ID, err)
				candidates = nil
			}

			prompt := ai.BuildInterestPrompt(topics, tags, titles, candidates)
			id, err := deps.userInterestsRepo.InsertPending(u.ID, "auto", deps.defaultModel)
			if err != nil {
				log.Printf("daily interest cron: user %d InsertPending: %v", u.ID, err)
				continue
			}
			raw, err := deps.summarizer.GenerateUserInterestJSON(taskbudget.WithOwner(ctx, u.ID), prompt)
			if err != nil {
				log.Printf("daily interest cron: user %d generate: %v", u.ID, err)
				_ = deps.userInterestsRepo.MarkFailed(id, err.Error())
				continue
			}
			idSet := make(map[int]bool, len(candidates))
			for _, c := range candidates {
				idSet[c.Article.ID] = true
			}
			markdown, recs, dropped := ai.ParseInterestJSON(raw, idSet)
			if len(dropped) > 0 {
				log.Printf("daily interest cron: user %d dropped %d entries: %v", u.ID, len(dropped), dropped)
			}
			if err := deps.userInterestsRepo.MarkDoneWithRecs(id, markdown, recs); err != nil {
				log.Printf("daily interest cron: user %d MarkDoneWithRecs: %v", u.ID, err)
				continue
			}
			log.Printf("daily interest cron: user %d ok (topics=%d tags=%d, %dB md, %d recs)",
				u.ID, len(topics), len(tags), len(markdown), len(recs))
			select {
			case <-ctx.Done():
				return
			case <-time.After(200 * time.Millisecond):
			}
		}
	}
}

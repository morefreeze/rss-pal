package main

import (
	"context"
	"log"
	"time"

	"github.com/bytedance/rss-pal/internal/ai"
	"github.com/bytedance/rss-pal/internal/api"
	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/bytedance/rss-pal/internal/service"
)

const (
	classifyBatchSize       = 50
	classifyTimeout         = 60 * time.Second
	topTagVocabularySize    = 100
	autoTagLogSampleMaxTags = 3
)

var seedTopics = []string{"AI", "金融", "编程", "创业", "科技", "时事", "文化", "健康"}

// runClassifyCycle finds articles with strong signals but no cached topic and
// asks the AI to classify them in one JSON call per article. After classification,
// every user with a strong signal against that article gets the topic + tags
// applied to their interest_topics / interest_tags tables.
func runClassifyCycle(ctx context.Context, articleRepo *repository.ArticleRepository,
	prefRepo *repository.PreferenceRepository, summarizer *ai.Summarizer,
	autoTagger *service.AutoTagService) {
	if summarizer == nil {
		return
	}

	candidates, err := articleRepo.FindArticlesNeedingClassification(classifyBatchSize)
	if err != nil {
		log.Printf("classify: find candidates: %v", err)
		return
	}
	if len(candidates) == 0 {
		return
	}

	vocab := buildVocab(articleRepo)
	tagVocab := buildTagVocab(articleRepo)
	log.Printf("classify: %d articles to classify; vocab=%v", len(candidates), vocab[:min(len(vocab), 5)])

	for i := range candidates {
		if ctx.Err() != nil {
			return
		}
		art := &candidates[i]
		ownerCtx, ownerErr := articleRepo.TaskContext(ctx, art.ID)
		if ownerErr != nil {
			continue
		}
		cCtx, cancel := context.WithTimeout(ownerCtx, classifyTimeout)
		token, err := articleRepo.ClaimClassification(cCtx, art.ID)
		if err != nil {
			cancel()
			continue
		}
		cls, err := classifyBackground(cCtx, summarizer, articleRepo, art, vocab)
		cancel()
		if err != nil {
			if saveErr := articleRepo.FailClassification(art.ID, token, err); saveErr != nil {
				log.Printf("classify: record failure for %d: %v", art.ID, saveErr)
			}
			log.Printf("classify: article %d failed: %v", art.ID, err)
			continue
		}

		// Empty/invalid categories consume the claimed attempt for retry backoff
		// without persisting or propagating potentially garbled topic/tags.
		if cls == nil || !model.IsValidCategory(cls.Category) {
			if cls != nil {
				log.Printf("classify: article %d returned empty/invalid category (topic=%q tags=%v); skipping persist for retry",
					art.ID, cls.Topic, cls.Tags)
			} else {
				log.Printf("classify: article %d returned nil classification; skipping persist for retry", art.ID)
			}
			continue
		}

		updated, err := articleRepo.CompleteClassification(art.ID, token, cls.Topic, cls.Tags, cls.Category)
		if err != nil {
			log.Printf("classify: SetClassification(%d): %v", art.ID, err)
			continue
		}
		if !updated {
			continue
		}

		after, userCount := 0, 0
		for ctx.Err() == nil {
			users, err := prefRepo.GetUsersWithStrongSignalPage(art.ID, after, workerPageSize)
			if err != nil {
				log.Printf("classify: GetUsersWithStrongSignal(%d): %v", art.ID, err)
				break
			}
			if len(users) == 0 {
				break
			}
			after = users[len(users)-1].UserID
			userCount += len(users)
			for _, u := range users {
				tw := api.SignalToTopicWeight(u.Strength)
				gw := api.SignalToTagWeight(u.Strength)
				if cls.Topic != "" {
					_ = prefRepo.UpsertTopic(u.UserID, cls.Topic, tw)
				}
				if cls.Category != "" {
					_ = prefRepo.UpsertCategory(u.UserID, cls.Category, tw)
				}
				for _, t := range cls.Tags {
					_ = prefRepo.UpsertTag(u.UserID, t, gw)
				}
				if autoTagger != nil {
					decisions, err := autoTagger.BindGeneratedTags(art.ID, u.UserID, cls.Tags, tagVocab)
					if err != nil {
						log.Printf("classify: auto-tag article %d user %d: %v", art.ID, u.UserID, err)
					} else if len(decisions) > 0 {
						log.Printf("classify: auto-tag article %d user %d tags=%v",
							art.ID, u.UserID, decisions[:min(len(decisions), autoTagLogSampleMaxTags)])
					}
				}
			}
		}
		log.Printf("classify: article %d → topic=%q category=%q tags=%v users=%d",
			art.ID, cls.Topic, cls.Category, cls.Tags, userCount)
	}
}

func buildVocab(articleRepo *repository.ArticleRepository) []string {
	top, err := articleRepo.GetTopTopicVocabulary(20)
	if err != nil {
		log.Printf("classify: GetTopTopicVocabulary: %v", err)
		top = nil
	}
	seen := make(map[string]struct{}, len(top)+len(seedTopics))
	out := make([]string, 0, len(top)+len(seedTopics))
	for _, t := range top {
		if _, ok := seen[t]; !ok {
			seen[t] = struct{}{}
			out = append(out, t)
		}
	}
	for _, t := range seedTopics {
		if _, ok := seen[t]; !ok {
			seen[t] = struct{}{}
			out = append(out, t)
		}
	}
	return out
}

func buildTagVocab(articleRepo *repository.ArticleRepository) []string {
	top, err := articleRepo.GetTopTagVocabulary(topTagVocabularySize)
	if err != nil {
		log.Printf("classify: GetTopTagVocabulary: %v", err)
		return nil
	}
	return top
}

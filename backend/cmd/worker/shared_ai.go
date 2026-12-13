package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"sync"

	"github.com/bytedance/rss-pal/internal/ai"
	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/bytedance/rss-pal/internal/rss"
)

// Fixed stripes bound synchronization memory; waiting respects task deadlines.
// Persistent results work across restarts, coalescing in-flight work is local
// to this worker process (the established deployment runs one worker).
var sharedAILocks [64]chan struct{}
var sharedAILocksOnce sync.Once

func reuseDefaultAI[T any](ctx context.Context, repo *repository.ArticleRepository, input *repository.BackgroundAIInput,
	id int, title, content, kind, config string, generate func() (*T, error), valid func(*T) bool) (*T, error) {
	if !input.PublicDefault {
		return generate()
	}
	b, _ := json.Marshal([]string{"public-ai-v1", rss.SharedURLKey(input.FeedURL), rss.SharedURLKey(input.URL), title, content, kind, config})
	hash := sha256.Sum256(b)
	key := hex.EncodeToString(hash[:])
	sharedAILocksOnce.Do(func() {
		for i := range sharedAILocks {
			sharedAILocks[i] = make(chan struct{}, 1)
		}
	})
	lock := sharedAILocks[int(hash[0])%len(sharedAILocks)]
	select {
	case lock <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-lock }()
	// A waiter may have spent minutes behind generation. Recheck its current
	// configuration and content before giving it another tenant's output.
	current, err := repo.BackgroundAIInput(ctx, id, title, content)
	if err != nil {
		return nil, err
	}
	if !current.PublicDefault || current.URL != input.URL || current.FeedURL != input.FeedURL {
		return nil, errors.New("background AI input changed while waiting")
	}
	if data, err := repo.ReadSharedAI(ctx, key); err == nil && len(data) > 0 {
		var result T
		if json.Unmarshal(data, &result) == nil && valid(&result) {
			log.Printf("Reused public default %s for article %d", kind, id)
			return &result, nil
		}
	}
	result, err := generate()
	if err != nil || result == nil || !valid(result) {
		return result, err
	}
	// Do not publish if the article/config changed while AI was running.
	current, checkErr := repo.BackgroundAIInput(ctx, id, title, content)
	if checkErr == nil && current.PublicDefault && current.URL == input.URL && current.FeedURL == input.FeedURL {
		if data, err := json.Marshal(result); err == nil {
			_ = repo.WriteSharedAI(ctx, key, data)
		}
	}
	return result, nil
}

func summarizeBackground(ctx context.Context, s *ai.Summarizer, repo *repository.ArticleRepository, id int, title, content string,
	vision bool, fallback func() (*ai.SummaryResult, error)) (*ai.SummaryResult, error) {
	input, err := repo.BackgroundAIInput(ctx, id, title, content)
	if err != nil {
		return nil, err
	}
	if input.Template != nil {
		t := input.Template
		result, err := s.SummarizeWithTemplate(ctx, title, content, t.BriefPrompt, t.DetailedPrompt)
		if err == nil && result.Generation != nil {
			result.Generation.BindTemplate(t.ID, t.BriefPrompt, t.DetailedPrompt)
		}
		return result, err
	}
	if vision || !input.PublicDefault {
		return fallback()
	}
	selected, identity, err := s.ForDefaultReuse(ctx, content)
	if err != nil {
		return nil, err
	}
	result, err := reuseDefaultAI(ctx, repo, input, id, title, content, "summary", identity, func() (*ai.SummaryResult, error) {
		return selected.Summarize(ctx, title, content)
	}, func(r *ai.SummaryResult) bool {
		return r.Brief != "" && r.Detailed != "" && r.Generation != nil && r.Generation.TemplateKind == "default" && r.Generation.Execution == "server"
	})
	if err == nil && result != nil && result.Generation != nil {
		// SourceTitle intentionally is not serialized. The cache key binds the
		// exact title; restore it for the destination article's existing CAS.
		result.Generation.SourceTitle = title
	}
	return result, err
}

func classifyBackground(ctx context.Context, s *ai.Summarizer, repo *repository.ArticleRepository, a *model.Article, vocab []string) (*model.Classification, error) {
	input, err := repo.BackgroundAIInput(ctx, a.ID, a.Title, a.Content)
	if err != nil {
		return nil, err
	}
	if !input.PublicDefault {
		return s.ClassifyArticle(ctx, a.Title, a.Content, vocab)
	}
	selected, identity, err := s.ForDefaultClassificationReuse(ctx)
	if err != nil {
		return nil, err
	}
	// Vocabulary is part of the prompt; never reuse across vocabulary changes.
	b, _ := json.Marshal(vocab)
	return reuseDefaultAI(ctx, repo, input, a.ID, a.Title, a.Content, "classification-v3", identity+string(b), func() (*model.Classification, error) {
		return selected.ClassifyArticle(ctx, a.Title, a.Content, vocab)
	}, func(c *model.Classification) bool { return model.IsValidCategory(c.Category) })
}

package service

import (
	"context"

	"github.com/bytedance/rss-pal/internal/ai"
	"github.com/bytedance/rss-pal/internal/model"
)

type SummarizerService struct {
	summarizer *ai.Summarizer
}

func NewSummarizerService(summarizer *ai.Summarizer) *SummarizerService {
	return &SummarizerService{summarizer: summarizer}
}

func (s *SummarizerService) Summarize(ctx context.Context, article *model.Article) (brief, detailed string, err error) {
	result, err := s.summarizer.Summarize(ctx, article.Title, article.Content)
	if err != nil {
		return "", "", err
	}

	article.SummaryGeneration = result.Generation
	return result.Brief, result.Detailed, nil
}

func (s *SummarizerService) SummarizeWithTemplate(ctx context.Context, article *model.Article, briefPrompt, detailedPrompt string) (brief, detailed string, err error) {
	result, err := s.summarizer.SummarizeWithTemplate(ctx, article.Title, article.Content, briefPrompt, detailedPrompt)
	if err != nil {
		return "", "", err
	}

	article.SummaryGeneration = result.Generation
	return result.Brief, result.Detailed, nil
}

func (s *SummarizerService) SummarizeStream(ctx context.Context, article *model.Article,
	onBriefDelta, onDetailedDelta func(string), onBriefReady ...func()) (brief, detailed string, err error) {
	result, err := s.summarizer.SummarizeStream(ctx, article.Title, article.Content, onBriefDelta, onDetailedDelta, onBriefReady...)
	if err != nil {
		return "", "", err
	}
	article.SummaryGeneration = result.Generation
	return result.Brief, result.Detailed, nil
}

func (s *SummarizerService) SummarizeWithTemplateStream(ctx context.Context, article *model.Article,
	briefPrompt, detailedPrompt string,
	onBriefDelta, onDetailedDelta func(string), onBriefReady ...func()) (brief, detailed string, err error) {
	result, err := s.summarizer.SummarizeWithTemplateStream(ctx, article.Title, article.Content, briefPrompt, detailedPrompt, onBriefDelta, onDetailedDelta, onBriefReady...)
	if err != nil {
		return "", "", err
	}
	article.SummaryGeneration = result.Generation
	return result.Brief, result.Detailed, nil
}

func (s *SummarizerService) ExtractTopics(ctx context.Context, article *model.Article) ([]string, error) {
	content := article.Content
	if content == "" {
		content = article.Title
	}

	return s.summarizer.ExtractTopics(ctx, article.Title, content)
}

// SummarizeWithImages routes through the vision path. imagePaths are local
// files (typically from imagefetch.FetchAndStore); imageURLs are the matching
// source URLs (same slice from FetchAndStore) used to instruct the model to
// embed markdown image references in the summary.
func (s *SummarizerService) SummarizeWithImages(ctx context.Context, article *model.Article, imagePaths, imageURLs []string) (brief, detailed string, err error) {
	result, err := s.summarizer.SummarizeWithImages(ctx, article.Title, article.Content, imagePaths, imageURLs)
	if err != nil {
		return "", "", err
	}
	article.SummaryGeneration = result.Generation
	return result.Brief, result.Detailed, nil
}

// SummarizeWithImagesStream is the streaming variant.
func (s *SummarizerService) SummarizeWithImagesStream(ctx context.Context, article *model.Article, imagePaths, imageURLs []string,
	onBriefDelta, onDetailedDelta func(string), onBriefReady ...func()) (brief, detailed string, err error) {
	result, err := s.summarizer.SummarizeWithImagesStream(ctx, article.Title, article.Content, imagePaths, imageURLs, onBriefDelta, onDetailedDelta, onBriefReady...)
	if err != nil {
		return "", "", err
	}
	article.SummaryGeneration = result.Generation
	return result.Brief, result.Detailed, nil
}

// Summarizer returns the underlying *ai.Summarizer (for VisionModel inspection
// at handler-construction time).
func (s *SummarizerService) Summarizer() *ai.Summarizer { return s.summarizer }

// GenerateTOC derives the reader table of contents for one article. Hard-rule
// rejections never reach the model; transient upstream failures return an
// error so nothing bogus is cached.
func (s *SummarizerService) GenerateTOC(ctx context.Context, title, content, mediaType string, admit ai.Admission) (model.ArticleTOCGeneration, error) {
	return s.summarizer.GenerateArticleTOC(ctx, title, content, mediaType, admit)
}

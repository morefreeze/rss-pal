# model

## Overview
Defines core backend domain entities, API request/response DTOs, explore discovery/event constants, closed feed category constants, and pure in-memory helpers for article source resolution and summary template binding.

## Interface
- AI & summary types: `SummaryTemplate` `[ai_config.go:SummaryTemplate]`, `ArticleSummaryHistory` `[article_summary_history.go:ArticleSummaryHistory]`, `SummaryGeneration` `[summary_generation.go:SummaryGeneration]`, `SummaryGenerationStage` `[summary_generation.go:SummaryGenerationStage]`, `(*SummaryGeneration).BindTemplate(id, brief, detailed)` `[summary_generation.go:SummaryGeneration.BindTemplate]`.
- Sharing & source types: `ArticleShareSnapshot` `[article_share.go:ArticleShareSnapshot]`, `ArticleShare` `[article_share.go:ArticleShare]`, `ArticleSource` `[article_source.go:ArticleSource]`, `(*Article).ResolveSource()` `[article_source.go:Article.ResolveSource]`.
- User & auth DTOs: `User` `[user.go:User]`, `InviteCode` `[user.go:InviteCode]`, `RegisterRequest` `[user.go:RegisterRequest]`, `LoginRequest` `[user.go:LoginRequest]`, `CreateInviteCodeRequest` `[user.go:CreateInviteCodeRequest]`.
- Feed, article, preference, tag & explore types: `Feed`, `Article`, `TopicGroup`, `GroupedArticles`, `UserPreference`, `InterestTopic`, `HostSignalSet`, `ReadingProgress`, `AddFeedRequest`, `UpdateProgressRequest`, `PreferenceRequest`, `InterestTag`, `UserInterest`, `ArticleRecommendation`, `RecommendationDirection`, `InterestCandidate`, `Classification`, `InterestCategory`, `PlaybackProgress`, `ArticleEvent`, `UserTag`, `ArticleTagsResponse`, `ArticleTagSource`, `CreateTagRequest`, `RenameTagRequest`, `AddArticleTagRequest`, `DismissSuggestionRequest`, `ExploreRegistryProvider`, `ExploreSourceObservation`, `ExploreFetchRun`, `ExploreFetchTask`, `ExploreSource`, `ExploreArticle`, `ExploreBatch`, `ExploreBatchSource`, `ExploreFeedback`, `ExploreArticleEvent` `[model.go:ExploreRegistryProvider]`–`[model.go:DismissSuggestionRequest]`.
- Constants & category helpers: `ExploreProviderKind*`, `ExploreValidation*`, `ExploreFetchRun*`, `ExploreFetchTask*`, `ExploreBatch*`, `ExploreFeedback*`, `ExploreArticleEvent*`, `EventType*` `[model.go:ExploreProviderKindOPML]`–`[model.go:EventTypeCompletedRead]`; `ValidCategories` `[model.go:ValidCategories]`; `IsValidCategory(c string) bool` `[model.go:IsValidCategory]`.

## Invariants
- `Article.ResolveSource` clears `a.Source = nil` and populates `ArticleSource` (`Key: "host:" + host`, lowercased host without `"www."`) only when `a.ParentArticleID != nil` and `a.URL` has scheme `http`/`https` and a non-empty hostname `[article_source.go:Article.ResolveSource]`.
- `IsValidCategory` restricts categories to the 10 closed values in `ValidCategories` (`ai_eng`, `ai`, `cn_tech`, `enterprise`, `youtube`, `podcast`, `news`, `blog`, `health`, `business`) `[model.go:ValidCategories]`, `[model.go:IsValidCategory]`.
- `SummaryGeneration.BindTemplate` is a no-op when `g == nil || id <= 0` and sets `TemplateKind = "custom"` along with template ID and prompts `[summary_generation.go:SummaryGeneration.BindTemplate]`.
- Gin validation tags constrain `RegisterRequest` (`Username` required/max 64, `Password` required/min 6, `ShareRef` max 256, `Code` max 32, captcha/turnstile responses max 2048) and `LoginRequest` (`Username` max 254, `Email` max 254, `Password` required; handler requires at least one of `Username`/`Email`) `[user.go:RegisterRequest]`, `[user.go:LoginRequest]`.
- Sensitive/internal fields are omitted from JSON via `json:"-"`: `User.PasswordHash` `[user.go:User]`, `ExploreFetchTask.SeedURL`/`LeaseToken` `[model.go:ExploreFetchTask]`, `ExploreArticle.ContentVersion` `[model.go:ExploreArticle]`, and `SummaryGeneration.SourceTemplateBrief`/`SourceTemplateDetailed`/`SourceTitle` `[summary_generation.go:SummaryGeneration]`.

## Side Effects
- None (pure data structs and in-memory field mutations on `*Article` and `*SummaryGeneration`).

## Verification
- Run: `cd backend && go test ./internal/model`

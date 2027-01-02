package main

import (
	"context"
	"errors"
	"github.com/bytedance/rss-pal/internal/airouting"
	"github.com/bytedance/rss-pal/internal/aiusage"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/bytedance/rss-pal/internal/ai"
	"github.com/bytedance/rss-pal/internal/backup"
	"github.com/bytedance/rss-pal/internal/config"
	"github.com/bytedance/rss-pal/internal/englife"
	"github.com/bytedance/rss-pal/internal/imagefetch"
	"github.com/bytedance/rss-pal/internal/mobilepush"
	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/opsmonitor"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/bytedance/rss-pal/internal/rss"
	"github.com/bytedance/rss-pal/internal/service"
	"github.com/bytedance/rss-pal/internal/taskbudget"
	"github.com/bytedance/rss-pal/internal/transcript"
	"github.com/mmcdole/gofeed"
)

var cycleMu sync.Mutex

const (
	maxConcurrentFeeds            = 5
	maxConcurrentContent          = 3
	maxConcurrentSummary          = 2
	feedTimeout                   = 3 * time.Minute
	maxRefetchPerCycle            = 20
	maxNewArticlesPerFeed         = 10
	maxBackfillPerCycle           = 5
	maxTranscriptBackfillPerCycle = 5
)

// Global semaphore for AI summary calls to avoid hammering the API
var sumSem = make(chan struct{}, maxConcurrentSummary)

type heartbeatWriter interface {
	Beat(component string) error
}

func beatWorker(repo heartbeatWriter) {
	if err := repo.Beat("worker"); err != nil {
		log.Printf("worker heartbeat: %v", err)
	}
}

func startWorkerHeartbeat(ctx context.Context, repo heartbeatWriter) {
	startWorkerHeartbeatWithInterval(ctx, repo, time.Minute)
}

func startWorkerHeartbeatWithInterval(ctx context.Context, repo heartbeatWriter, interval time.Duration) {
	beatWorker(repo)

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			default:
			}

			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				beatWorker(repo)
			}
		}
	}()
}

func main() {
	cfg := config.Load()

	db, err := repository.NewBypassDB(&cfg.Database)
	if err != nil {
		log.Fatalf("Failed to connect to database: %v", err)
	}
	defer db.Close()
	workerPolicies, err = taskbudget.LoadPolicies()
	if err != nil {
		log.Fatal(err)
	}
	workerBudgets = taskbudget.New(db)
	workerOverrides = taskbudget.NewOverrideStore(db, workerPolicies)
	workerBudgets.SetPolicyResolver(workerOverrides.EffectivePolicy)
	_, err = opsmonitor.LoadConfig()
	if err != nil {
		log.Fatal(err)
	}
	monitorRecorder := opsmonitor.NewRecorder(db)
	stopStability := opsmonitor.StartStabilityMonitor("worker", db, nil)
	defer stopStability()
	defer monitorRecorder.Close()
	stopTermination := monitorRecorder.InstallTerminationHandler(nil)
	defer stopTermination()
	workerBudgets.SetObserver(func(owner int, bucket, reason string, retry *time.Time) {
		monitorRecorder.Record(opsmonitor.Event{Kind: "limit", Reason: reason, TaskType: bucket, UserID: owner, RetryAt: retry})
	})
	workerBudgets.SetAdmissionObserver(monitorRecorder.RecordTaskAdmission)
	ai.ConfigureUsageRecorder(aiusage.Recorder(db))
	if len(cfg.Share.Secret) < 32 {
		log.Fatal("SHARE_SECRET must be at least 32 bytes for AI credential encryption")
	}
	articleAI := airouting.NewStore(db, cfg.Share.Secret, cfg.Claude.APIKey, cfg.Claude.BaseURL, cfg.Claude.Model)
	ai.ConfigureAdmission(func(ctx context.Context) (func(), error) {
		bucket := taskbudget.Bucket(ctx, "ai_auto")
		return workerBudgets.Acquire(ctx, taskbudget.Owner(ctx), bucket, 1, workerPolicies[bucket])
	})

	// Explicit maintenance invocation: one bounded refresh batch, followed by
	// fresh snapshots. Never starts personal subscription/AI/background loops.
	if len(os.Args) == 2 && os.Args[1] == "--refresh-explore-once" {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
		defer cancel()
		cfg.Explore.FetchBatchLimit = 60
		cycle := newProductionExploreCycle(db, cfg)
		now := time.Now().UTC()
		window := now.In(time.FixedZone("Asia/Shanghai", 8*60*60))
		cycle.runProviderWindow(ctx, window, now)
		cycle.runQueueBatch(ctx)
		if ctx.Err() != nil {
			log.Fatal(ctx.Err())
		}
		result := cycle.deps.snapshots.GenerateAll(ctx, window, time.Now().UTC())
		if result.NeedsRetry() {
			log.Fatalf("explore refresh snapshot incomplete: %+v", result)
		}
		log.Printf("explore refresh complete: snapshots=%d", result.Done)
		return
	}

	feedRepo := repository.NewFeedRepository(db)
	articleRepo := repository.NewArticleRepository(db)
	articleRepo.SetImageBaseDir(cfg.Backup.Dir)
	prefRepo := repository.NewPreferenceRepository(db)
	userTagRepo := repository.NewUserTagRepository(db)
	articleUserTagRepo := repository.NewArticleUserTagRepository(db)
	userRepo := repository.NewUserRepository(db)
	templateRepo := repository.NewTemplateRepository(db)
	userInterestsRepo := repository.NewUserInterestRepository(db)
	dailyDigestRepo := repository.NewDailyDigestRepository(db)
	weeklyDigestRepo := repository.NewWeeklyDigestRepository(db)
	heartbeatRepo := repository.NewServiceHeartbeatRepository(db)
	rootCtx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	heartbeatCtx, cancelHeartbeat := context.WithCancel(rootCtx)
	defer cancelHeartbeat()
	startWorkerHeartbeat(heartbeatCtx, heartbeatRepo)
	pushCtx, cancelPush := context.WithCancel(rootCtx)
	defer cancelPush()
	go mobilepush.Run(pushCtx, db)

	exploreCtx, cancelExplore := context.WithCancel(rootCtx)
	explore := newProductionExploreCycle(db, cfg)
	defer func() {
		cancelExplore()
		explore.Wait(exploreLeaseShutdownGrace)
	}()
	startExploreWorker(exploreCtx, explore)

	fetcher := rss.NewPublicFetcher(cfg.RSSHub.BaseURL)
	contentFetcher := rss.NewContentFetcher()

	englifeService, err := englife.NewService(englife.NewSQLStore(db), cfg.EnglifeSessionKey)
	if err != nil {
		log.Fatal(err)
	}
	transcriptFetcher := &transcript.EnglifeFallback{Service: englifeService, Primary: &transcript.MultiFetcher{
		Strategies: []transcript.Fetcher{
			&transcript.YouTubeCC{},
			&transcript.BilibiliCC{},
			&transcript.YTDLP{},
			&transcript.HTMLPageScraper{Docs: contentFetcher},
		},
	}}

	summarizer := ai.NewSummarizerWithModel(cfg.Claude.APIKey, cfg.Claude.BaseURL, cfg.Claude.Model)
	if err := summarizer.ConfigureFailover(cfg.AI.Failover); err != nil {
		log.Fatal(err)
	}
	if err := summarizer.ConfigureAdaption(cfg.AI.Adaption); err != nil {
		log.Fatal(err)
	}
	if cfg.AI.Adaption.Enabled() {
		log.Printf("Adaption AI priority channel enabled (model=%s)", cfg.AI.Adaption.Model)
	}
	summarizer.SetVisionModel(cfg.AI.Vision.Model)
	summarizer.SetArticleResolver(articleAI.Resolve)
	log.Println("Article AI uses admin provider configuration")

	if cfg.Claude.APIKey != "" || cfg.AI.Adaption.Enabled() {
		stopCron := scheduleDailyInterestCron(interestCronDeps{
			userRepo:          userRepo,
			prefRepo:          prefRepo,
			articleRepo:       articleRepo,
			userInterestsRepo: userInterestsRepo,
			templateRepo:      templateRepo,
			summarizer:        summarizer,
			defaultModel:      cfg.Claude.Model,
		})
		defer stopCron()
	}

	if cfg.Claude.APIKey != "" || cfg.AI.Adaption.Enabled() {
		stopBriefing := scheduleBriefingCron(briefingDeps{
			articleRepo: articleRepo,
			dailyRepo:   dailyDigestRepo,
			weeklyRepo:  weeklyDigestRepo,
			summarizer:  summarizer,
		})
		defer stopBriefing()
	}

	backupRunner := backup.NewRunner(cfg.Database, cfg.Backup)
	stopBackup := backupRunner.ScheduleDaily(rootCtx)
	defer stopBackup()

	eventRepo := repository.NewEventRepository(db)
	eventCleanupCtx, cancelEventCleanup := context.WithCancel(rootCtx)
	defer cancelEventCleanup()
	go func() {
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for {
			if deleted, err := eventRepo.DeleteExpired(eventCleanupCtx, time.Now().UTC(), 1000); err != nil {
				log.Printf("article_events cleanup error: %v", err)
			} else if deleted > 0 {
				log.Printf("article_events cleanup deleted %d expired rows", deleted)
			}
			select {
			case <-eventCleanupCtx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	autoTagger := service.NewAutoTagService(userTagRepo, articleUserTagRepo)

	// Async PDF OCR loop: runs every 60s, drains up to maxPDFOCRPerCycle
	// scanned-PDF clip articles per tick. Lives in its own goroutine so a
	// long Tesseract pass on one PDF doesn't delay the main feed-fetch
	// cycle (and vice versa).
	pdfOCRCtx, cancelPDFOCR := context.WithCancel(rootCtx)
	defer cancelPDFOCR()
	go func() {
		t := time.NewTicker(60 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-pdfOCRCtx.Done():
				return
			case <-t.C:
				processPDFOCR(pdfOCRCtx, articleRepo, *cfg)
			}
		}
	}()

	linkFetchCtx, cancelLinkFetch := context.WithCancel(rootCtx)
	defer cancelLinkFetch()
	go runLinkFetchLoop(linkFetchCtx, 3*time.Second, func(ctx context.Context) {
		processQueuedChildren(ctx, articleRepo, contentFetcher, cfg.Backup.Dir)
	})

	runWorkerLoops(rootCtx, time.Minute,
		func(ctx context.Context) {
			fetchAllFeeds(ctx, feedRepo, articleRepo, fetcher, contentFetcher, summarizer)
		},
		func(ctx context.Context) {
			runFetchCycle(ctx, cfg, articleRepo, prefRepo, contentFetcher, summarizer, transcriptFetcher, autoTagger)
		},
		func(ctx context.Context) {
			if summarizer != nil {
				backfillSummaries(ctx, cfg, articleRepo, summarizer)
			}
		},
	)
}

func runFetchCycle(ctx context.Context, cfg *config.Config, articleRepo *repository.ArticleRepository, prefRepo *repository.PreferenceRepository, contentFetcher *rss.ContentFetcher, summarizer *ai.Summarizer, transcriptFetcher transcript.Fetcher, autoTagger *service.AutoTagService) {
	if !cycleMu.TryLock() {
		log.Println("Previous fetch cycle still running, skipping")
		return
	}
	defer cycleMu.Unlock()

	detectLinkSetCandidates(ctx, articleRepo, contentFetcher)
	detectLinkSetSuggestions(ctx, articleRepo, contentFetcher)
	refetchShortContent(ctx, articleRepo, contentFetcher, summarizer)
	if transcriptFetcher != nil {
		backfillTranscripts(ctx, articleRepo, transcriptFetcher)
	}
	if summarizer != nil {
		runClassifyCycle(ctx, articleRepo, prefRepo, summarizer, autoTagger)
	}

	// AI summary image cache TTL sweep. Cheap walk; safe to call every cycle.
	ifCfg := imagefetch.Config{
		Dir:                   cfg.AI.Vision.CacheDir,
		LocalArticleImagesDir: filepath.Join(cfg.Backup.Dir, "article_images"),
		MaxLongSide:           cfg.AI.Vision.MaxLongSide,
		TTL:                   cfg.AI.Vision.CacheTTL,
	}
	if removed, err := imagefetch.CleanupExpired(ctx, ifCfg); err != nil {
		log.Printf("imagefetch cleanup: %v", err)
	} else if removed > 0 {
		log.Printf("imagefetch cleanup: removed %d expired files", removed)
	}
}

func asyncSummarize(summarizer *ai.Summarizer, articleRepo *repository.ArticleRepository, articleID int, title, content string) {
	// Do not allocate an unbounded goroutine queue. Backfill retries skipped work.
	select {
	case sumSem <- struct{}{}:
	default:
		return
	}
	go func() {
		defer func() { <-sumSem }()
		ownerCtx, err := articleRepo.TaskContext(context.Background(), articleID)
		if err != nil {
			return
		}
		sCtx, cancel := context.WithTimeout(ownerCtx, 6*time.Minute)
		defer cancel()
		token, claimErr := articleRepo.ClaimSummary(sCtx, articleID, false)
		if claimErr != nil {
			return
		}
		failure := errors.New("总结未完成，请重试")
		defer func() { _ = articleRepo.FailSummary(articleID, token, failure) }()
		result, err := summarizeBackground(sCtx, summarizer, articleRepo, articleID, title, content, false, func() (*ai.SummaryResult, error) {
			return summarizer.Summarize(sCtx, title, content)
		})
		if err != nil {
			failure = err
			log.Printf("Failed to summarize article %d: %v", articleID, err)
			return
		}
		if result.Generation != nil {
			result.Generation.EntryPoint = "worker-auto"
		}
		updated, err := articleRepo.CompleteSummary(articleID, token, content, result.Brief, result.Detailed, result.Generation)
		if err != nil {
			log.Printf("Failed to save summary for article %d: %v", articleID, err)
		} else if !updated {
			log.Printf("Skipped stale summary for article %d: content changed", articleID)
		} else {
			log.Printf("Summarized article %d", articleID)
		}
	}()
}

func backfillSummaries(ctx context.Context, cfg *config.Config, articleRepo *repository.ArticleRepository, summarizer *ai.Summarizer) {
	articles, err := articleRepo.GetArticlesWithoutSummary(ctx, maxBackfillPerCycle)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("Failed to get articles without summary: %v", err)
		}
		return
	}

	if len(articles) == 0 {
		return
	}

	log.Printf("Backfilling summaries for %d articles", len(articles))

	var wg sync.WaitGroup
	for i := range articles {
		a := &articles[i]
		if a.Content == "" {
			continue
		}
		wg.Add(1)
		go func(article *model.Article) {
			defer wg.Done()
			select {
			case sumSem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sumSem }()
			ownerCtx, ownerErr := articleRepo.TaskContext(ctx, article.ID)
			if ownerErr != nil {
				return
			}
			sCtx, cancel := context.WithTimeout(ownerCtx, 6*time.Minute)
			defer cancel()

			token, claimErr := articleRepo.ClaimSummary(sCtx, article.ID, false)
			if claimErr != nil {
				return
			}
			failure := errors.New("总结未完成，请重试")
			defer func() { _ = articleRepo.FailSummary(article.ID, token, failure) }()
			var result *ai.SummaryResult
			var err error

			visionCfg := cfg.AI.Vision
			result, err = summarizeBackground(sCtx, summarizer, articleRepo, article.ID, article.Title, article.Content, ai.ShouldUseVisionAuto(article.Content, visionCfg), func() (*ai.SummaryResult, error) {
				var result *ai.SummaryResult
				var err error
				if ai.ShouldUseVisionAuto(article.Content, visionCfg) {
					urls := ai.ExtractImageURLs(article.Content)
					urls = filterCandidateImageURLs(urls, visionCfg.MaxImages)
					if len(urls) > 0 {
						ifCfg := imagefetch.Config{
							Dir:                   visionCfg.CacheDir,
							LocalArticleImagesDir: filepath.Join(cfg.Backup.Dir, "article_images"),
							MaxLongSide:           visionCfg.MaxLongSide,
							TTL:                   visionCfg.CacheTTL,
						}
						paths, gotURLs, _ := imagefetch.FetchAndStore(sCtx, article.ID, urls, ifCfg)
						if len(paths) > 0 {
							log.Printf("Vision-summarizing article %d with %d images", article.ID, len(paths))
							result, err = summarizer.SummarizeWithImages(sCtx, article.Title, article.Content, paths, gotURLs)
						}
					}
				}
				if result == nil && err == nil {
					result, err = summarizer.Summarize(sCtx, article.Title, article.Content)
				}
				return result, err
			})
			if err != nil {
				failure = err
				log.Printf("Failed to backfill summary for article %d: %v", article.ID, err)
				return
			}
			if result.Generation != nil {
				result.Generation.EntryPoint = "worker-auto"
			}
			updated, err := articleRepo.CompleteSummary(article.ID, token, article.Content, result.Brief, result.Detailed, result.Generation)
			if err != nil {
				log.Printf("Failed to save backfill summary for article %d: %v", article.ID, err)
			} else if !updated {
				log.Printf("Skipped stale backfill summary for article %d: content changed", article.ID)
			} else {
				log.Printf("Backfilled summary for article %d", article.ID)
			}
		}(a)
	}
	wg.Wait()
}

// filterCandidateImageURLs drops avatar / unsupported / out-of-budget URLs.
// Local /api/articles/<id>/images/<idx>.<ext> URLs pass through unchanged —
// imagefetch resolves them to on-disk paths without downloading.
func filterCandidateImageURLs(urls []string, maxImages int) []string {
	out := make([]string, 0, len(urls))
	for _, u := range urls {
		if rss.IsAvatarImageURL(u, "") {
			continue
		}
		if isAcceptableImageURL(u) {
			out = append(out, u)
		}
		if len(out) >= maxImages {
			break
		}
	}
	return out
}

func isAcceptableImageURL(u string) bool {
	if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
		return true
	}
	if strings.HasPrefix(u, "/api/articles/") && strings.Contains(u, "/images/") {
		return true
	}
	return false
}

func backfillTranscripts(ctx context.Context, articleRepo *repository.ArticleRepository, fetcher transcript.Fetcher) {
	articles, err := articleRepo.GetMediaArticlesWithoutTranscript(maxTranscriptBackfillPerCycle)
	if err != nil {
		log.Printf("Failed to get media articles without transcript: %v", err)
		return
	}
	if len(articles) == 0 {
		return
	}
	log.Printf("Fetching transcripts for %d media articles", len(articles))

	var wg sync.WaitGroup
	sem := make(chan struct{}, maxConcurrentContent)
	for i := range articles {
		a := &articles[i]
		wg.Add(1)
		go func(article *model.Article) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			ownerCtx, ownerErr := articleRepo.TaskContext(ctx, article.ID)
			if ownerErr != nil {
				return
			}
			release, budgetErr := admitBackground(ownerCtx, "background_fetch", func(ctx context.Context) (bool, error) {
				return articleRepo.FetchRetryDue(ctx, article.ID, true)
			})
			if budgetErr != nil {
				return
			}
			defer release()
			tCtx, cancel := context.WithTimeout(ownerCtx, 90*time.Second)
			defer cancel()

			result, err := fetcher.Fetch(tCtx, article)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				log.Printf("Transcript fetch error for article %d: %v", article.ID, err)
				if deferErr := articleRepo.DeferTranscriptRetry(article.ID, errors.Is(err, englife.ErrPending)); deferErr != nil {
					log.Printf("Transcript retry scheduling failed for article %d", article.ID)
				}
				return
			}
			if result == nil || strings.TrimSpace(result.Text) == "" {
				if err := articleRepo.MarkTranscriptFetchAttempted(article.ID); err != nil {
					log.Printf("Failed to mark transcript attempt for article %d: %v", article.ID, err)
				}
				return
			}
			newContent := buildContentWithTranscript(article.Content, result)
			wc, rm := rss.ComputeMetrics(newContent)
			if err := articleRepo.UpdateTranscriptContent(article.ID, newContent, wc, rm, result.DurationSeconds); err != nil {
				log.Printf("Failed to save transcript for article %d: %v", article.ID, err)
				return
			}
			log.Printf("Transcript fetched for article %d (source=%s, %d chars)", article.ID, result.Source, len(result.Text))
		}(a)
	}
	wg.Wait()
}

// buildContentWithTranscript appends the transcript to existing article
// content using the markdown separator pattern documented in the spec.
func buildContentWithTranscript(existing string, r *transcript.Result) string {
	existing = strings.TrimSpace(existing)
	var b strings.Builder
	if existing != "" {
		b.WriteString(existing)
		b.WriteString("\n\n---\n\n")
	}
	b.WriteString("## " + r.Heading() + "\n\n")
	if r.Source != "" {
		b.WriteString("> 来源：")
		b.WriteString(r.Source)
		b.WriteString("\n\n")
	}
	b.WriteString(strings.TrimSpace(r.Text))
	return b.String()
}

func fetchAllFeeds(ctx context.Context, feedRepo *repository.FeedRepository, articleRepo *repository.ArticleRepository, fetcher *rss.Fetcher, contentFetcher *rss.ContentFetcher, summarizer *ai.Summarizer) {
	after := 0
	for ctx.Err() == nil {
		feeds, err := feedRepo.GetActivePage(after, workerPageSize)
		if err != nil {
			log.Printf("Failed to get feeds: %v", err)
			return
		}

		if len(feeds) == 0 {
			return
		}
		after = feeds[len(feeds)-1].ID
		due := make([]model.Feed, 0, len(feeds))
		for _, feed := range feeds {
			if shouldFetch(&feed) {
				due = append(due, feed)
			}
		}
		policy := effectiveWorkerPolicy(ctx, "subscription_fetch")
		globalLimit, ownerLimit := policy.GlobalConcurrent, policy.Concurrent
		if globalLimit <= 0 {
			globalLimit = maxConcurrentFeeds
		}
		if ownerLimit <= 0 {
			ownerLimit = 2
		}
		dispatchSubscriptionFeeds(ctx, due, globalLimit, ownerLimit, policy.PublicOverflow, func(ctx context.Context, feed model.Feed) {
			processFeed(ctx, feedRepo, articleRepo, fetcher, contentFetcher, summarizer, feed)
		})
	}
}

func processFeed(ctx context.Context, feedRepo *repository.FeedRepository, articleRepo *repository.ArticleRepository, fetcher *rss.Fetcher, contentFetcher *rss.ContentFetcher, summarizer *ai.Summarizer, feed model.Feed) {
	owner := 0
	if feed.OwnerID != nil {
		owner = *feed.OwnerID
	}
	ctx = taskbudget.WithOwner(ctx, owner)
	release, err := admitBackground(ctx, "subscription_fetch", func(ctx context.Context) (bool, error) {
		return feedRepo.SubscriptionFetchDue(ctx, feed.ID)
	})
	if err != nil {
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, feedTimeout)
	defer cancel()
	if !rss.IsNetworkFeedURL(feed.URL) {
		_ = feedRepo.RecordFetchFailure(feed.ID, "订阅地址无效，请删除后重新添加有效的 http/https RSS 地址")
		return
	}
	if err := feedRepo.LoadBatchImport(&feed); err != nil {
		log.Printf("Failed to load batch policy for feed %d: %v", feed.ID, err)
		return
	}
	log.Printf("Fetching feed: %s", feed.URL)

	if feed.FeedType == "html" {
		processHTMLFeed(ctx, feedRepo, articleRepo, fetcher, contentFetcher, summarizer, feed)
		return
	}

	canShareFetch := feedRepo.CanShareFetch(ctx, feed)
	fetch := fetcher.Fetch
	if canShareFetch {
		fetch = fetcher.FetchShared
	}
	result, err := fetch(ctx, feed.URL, feed.ETag, feed.LastModified)
	if err != nil {
		log.Printf("Failed to fetch feed %s: %v", feed.URL, err)
		_ = feedRepo.RecordFetchFailure(feed.ID, "订阅请求失败："+err.Error())
		return
	}

	if result == nil {
		// A 304 is a successful check. Keep validators and wait for the next
		// configured interval instead of spending quota on every worker tick.
		if err := feedRepo.UpdateFetchInfo(feed.ID, feed.ETag, feed.LastModified, time.Now().UTC()); err != nil {
			log.Printf("Failed to update unchanged feed check: %v", err)
		}
		return
	}

	if result.Feed != nil && result.Feed.Title != "" {
		if err := feedRepo.UpdateTitle(feed.ID, result.Feed.Title); err != nil {
			log.Printf("Failed to update feed title: %v", err)
		}
	}

	now := time.Now().UTC()
	isInitialFetch := feed.LastFetchedAt == nil
	initialSnapshot := result.Feed.Items
	items := rss.SubscriptionFeedItems(feed, initialSnapshot, now)
	var subsequentCutoff time.Time
	if !isInitialFetch {
		subsequentCutoff = rss.SubsequentFetchCutoff(feed.CreatedAt, now)
	}

	var (
		wg            sync.WaitGroup
		sem           = make(chan struct{}, maxConcurrentContent)
		newCount      int64
		queuedCount   int
		pending       bool
		seenStored    bool
		storageFailed atomic.Bool
	)

	for _, item := range items {
		if item.Link == "" {
			continue
		}
		storedURL, existsErr := articleRepo.SubscriptionArticleURL(feed.ID, item.Link, item.GUID)
		if existsErr != nil {
			storageFailed.Store(true)
			break
		}
		if storedURL != "" && storedURL != item.Link {
			seenStored = true
			continue
		}
		mediaInfo := rss.ExtractVideoMedia(item.Link)
		if mediaInfo == nil {
			mediaInfo = rss.ExtractMedia(item)
		}
		if storedURL != "" {
			seenStored = true
			if err := articleRepo.RememberSubscriptionGUID(feed.ID, item.Link, item.GUID); err != nil {
				storageFailed.Store(true)
				log.Printf("Failed to remember subscription item identity for feed %d: %v", feed.ID, err)
				break
			}
			content, enriched := rss.BuildItemContent(item.Description, item.Content, item.Link)
			if enriched {
				wordCount, readingMinutes := rss.ComputeMetrics(content)
				updated, err := articleRepo.UpdateEnrichedContentIfChanged(feed.ID, item.Link, content, wordCount, readingMinutes)
				if err != nil {
					log.Printf("Failed to refresh enriched content for %s: %v", item.Link, err)
				} else if updated {
					log.Printf("Refreshed enriched content for: %s", item.Link)
				}
			}
			articleRepo.UpdatePublishedAtIfNull(feed.ID, item.Link, parsePublishedTime(item.PublishedParsed, item.UpdatedParsed))
			if mediaInfo != nil {
				if err := articleRepo.UpdateMediaIfNull(feed.ID, item.Link, mediaInfo.URL, mediaInfo.Type, mediaInfo.Duration); err != nil {
					log.Printf("Failed to backfill media for %s: %v", item.Link, err)
				}
			}
			continue
		}

		if feed.BatchObservedAt != nil && rss.BatchHistoricalItem(item, *feed.BatchObservedAt, feed.BatchUndatedKeys) {
			continue
		}
		if !isInitialFetch {
			pubAt := parsePublishedTime(item.PublishedParsed, item.UpdatedParsed)
			if pubAt != nil && pubAt.UTC().Before(subsequentCutoff) {
				continue
			}
			if pubAt == nil && seenStored && feed.NextAttemptAt == nil {
				break
			}
		}

		if queuedCount >= maxNewArticlesPerFeed {
			pending = true
			break
		}
		queuedCount++

		wg.Add(1)
		go func(item *gofeed.Item, mediaInfo *rss.MediaInfo) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			content, _ := rss.BuildItemContent(item.Description, item.Content, item.Link)
			mediaType := ""
			if mediaInfo != nil {
				mediaType = mediaInfo.Type
			}

			if rss.ShouldDeepFetchArticle(feed.FeedType, item.Link, mediaType) && item.Link != "" {
				reused := ""
				if canShareFetch {
					if r, err := articleRepo.FindReusablePublicContent(ctx, feed.URL, item.Link, 300); err == nil {
						reused = r
					}
				}
				if len(reused) > len(content) {
					content = reused
				} else {
					log.Printf("Fetching full content for: %s", item.Link)
					fullContent, err := contentFetcher.FetchContent(ctx, item.Link)
					if err != nil {
						log.Printf("Failed to fetch content from %s: %v", item.Link, err)
					} else if len(fullContent) > len(content) {
						content = fullContent
						log.Printf("Got full content: %d chars", len(content))
					}
				}
			}

			article := &model.Article{
				FeedID:      feed.ID,
				Title:       item.Title,
				URL:         item.Link,
				Content:     content,
				PublishedAt: parsePublishedTime(item.PublishedParsed, item.UpdatedParsed),
			}
			article.WordCount, article.ReadingMinutes = rss.ComputeMetrics(content)
			if mediaInfo != nil {
				article.MediaURL = mediaInfo.URL
				article.MediaType = mediaInfo.Type
				article.MediaDurationSeconds = mediaInfo.Duration
				// If this is a video and the body also mentions the same video,
				// strip the in-body placeholder so it isn't rendered twice.
				if strings.HasPrefix(mediaInfo.Type, "video/") {
					if v, ok := rss.ParseEmbedURL(mediaInfo.URL); ok {
						article.Content = rss.StripDuplicateVideo(article.Content, v)
					}
				}
			}

			if created, err := articleRepo.CreateSubscriptionArticle(article, item.GUID); err != nil {
				storageFailed.Store(true)
				log.Printf("Failed to create article: %v", err)
			} else if created {
				atomic.AddInt64(&newCount, 1)
				if summarizer != nil && shouldAsyncSummarizeAfterCreate(article.MediaType) {
					asyncSummarize(summarizer, articleRepo, article.ID, article.Title, article.Content)
				}
			}
		}(item, mediaInfo)
	}

	wg.Wait()
	if storageFailed.Load() {
		_ = feedRepo.RecordFetchFailure(feed.ID, "文章入库失败，稍后重试")
	} else if feed.BatchInitialRemaining != nil && feed.BatchObservedAt == nil {
		if err := feedRepo.CompleteBatchInitialFetch(feed.ID, result.ETag, result.LastModified, now, rss.BatchUndatedKeys(initialSnapshot)); err != nil {
			log.Printf("Failed to acknowledge batch feed %d: %v", feed.ID, err)
		}
	} else if err := feedRepo.CompleteFetch(feed.ID, result.ETag, result.LastModified, pending); err != nil {
		log.Printf("Failed to acknowledge feed: %v", err)
	}
	log.Printf("Feed %s fetched, %d new articles", feed.URL, newCount)
}

func shouldAsyncSummarizeAfterCreate(mediaType string) bool {
	return !strings.HasPrefix(mediaType, "video/") && !strings.HasPrefix(mediaType, "audio/")
}

type feedBodyFetcher interface {
	FetchContent(context.Context, string) (string, error)
}

func processHTMLFeed(ctx context.Context, feedRepo *repository.FeedRepository, articleRepo *repository.ArticleRepository, fetcher *rss.Fetcher, contentFetcher feedBodyFetcher, summarizer *ai.Summarizer, feed model.Feed) {
	htmlFeed, err := fetcher.FetchHTML(ctx, feed.URL)
	if err != nil {
		log.Printf("Failed to scrape HTML feed %s: %v", feed.URL, err)
		_ = feedRepo.RecordFetchFailure(feed.ID, "网页订阅请求失败："+err.Error())
		return
	}

	if htmlFeed.Title != "" {
		_ = feedRepo.UpdateTitle(feed.ID, htmlFeed.Title)
	}

	now := time.Now().UTC()
	isInitialFetch := feed.LastFetchedAt == nil
	initialSnapshot := htmlFeed.Items
	items := rss.SubscriptionFeedItems(feed, initialSnapshot, now)
	var subsequentCutoff time.Time
	if !isInitialFetch {
		subsequentCutoff = rss.SubsequentFetchCutoff(feed.CreatedAt, now)
	}

	var (
		wg            sync.WaitGroup
		sem           = make(chan struct{}, maxConcurrentContent)
		newCount      int64
		queuedCount   int
		pending       bool
		seenStored    bool
		storageFailed atomic.Bool
	)

	for _, item := range items {
		if item.Link == "" {
			continue
		}
		publishedAt := parsePublishedTime(item.PublishedParsed, item.UpdatedParsed)
		exists, existsErr := articleRepo.Exists(feed.ID, item.Link)
		if existsErr != nil {
			storageFailed.Store(true)
			break
		}
		if exists {
			seenStored = true
			articleRepo.UpdatePublishedAtIfNull(feed.ID, item.Link, publishedAt)
			continue
		}
		if feed.BatchObservedAt != nil && rss.BatchHistoricalItem(item, *feed.BatchObservedAt, feed.BatchUndatedKeys) {
			continue
		}
		if !isInitialFetch {
			if publishedAt != nil && publishedAt.UTC().Before(subsequentCutoff) {
				continue
			}
			if publishedAt == nil && seenStored && feed.NextAttemptAt == nil {
				break
			}
		}
		if queuedCount >= maxNewArticlesPerFeed {
			pending = true
			break
		}
		queuedCount++
		wg.Add(1)
		go func(link, title string, pubAt *time.Time) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			content, _ := contentFetcher.FetchContent(ctx, link)
			article := &model.Article{
				FeedID:      feed.ID,
				Title:       title,
				URL:         link,
				Content:     content,
				PublishedAt: pubAt,
			}
			article.WordCount, article.ReadingMinutes = rss.ComputeMetrics(content)
			if created, err := articleRepo.CreateSubscriptionArticle(article, ""); err != nil {
				storageFailed.Store(true)
				log.Printf("Failed to create HTML article: %v", err)
			} else if created {
				atomic.AddInt64(&newCount, 1)
				if summarizer != nil {
					asyncSummarize(summarizer, articleRepo, article.ID, article.Title, article.Content)
				}
			}
		}(item.Link, item.Title, publishedAt)
	}

	wg.Wait()
	if storageFailed.Load() {
		_ = feedRepo.RecordFetchFailure(feed.ID, "文章入库失败，稍后重试")
	} else if feed.BatchInitialRemaining != nil && feed.BatchObservedAt == nil {
		if err := feedRepo.CompleteBatchInitialFetch(feed.ID, "", "", now, rss.BatchUndatedKeys(initialSnapshot)); err != nil {
			log.Printf("Failed to acknowledge batch feed %d: %v", feed.ID, err)
		}
	} else if err := feedRepo.CompleteFetch(feed.ID, "", "", pending); err != nil {
		log.Printf("Failed to acknowledge HTML feed: %v", err)
	}
	log.Printf("HTML feed %s scraped, %d new articles", feed.URL, newCount)
}

func refetchShortContent(ctx context.Context, articleRepo *repository.ArticleRepository, contentFetcher *rss.ContentFetcher, summarizer *ai.Summarizer) {
	articles, err := articleRepo.GetArticlesWithShortContent(300)
	if err != nil {
		log.Printf("Failed to get articles with short content: %v", err)
		return
	}

	if len(articles) == 0 {
		return
	}

	if len(articles) > maxRefetchPerCycle {
		articles = articles[:maxRefetchPerCycle]
	}

	log.Printf("Found %d articles with short content, re-fetching...", len(articles))

	var (
		wg              sync.WaitGroup
		sem             = make(chan struct{}, maxConcurrentContent)
		exhaustedMu     sync.Mutex
		exhaustedOwners = make(map[int]bool)
		globalExhausted atomic.Bool
	)

	for i := range articles {
		if globalExhausted.Load() {
			break
		}
		if articles[i].URL == "" {
			continue
		}
		if !rss.ShouldDeepFetchArticle("", articles[i].URL, articles[i].MediaType) {
			log.Printf("refetchShortContent: skipping article excluded by deep-fetch policy article=%d url=%s", articles[i].ID, articles[i].URL)
			continue
		}
		// Twitter / X captures come from the bookmarklet's tweet-aware
		// parser; the short-content backfill (which calls Direct → Jina)
		// would clobber a byline-only image-only capture with an unrelated
		// Jina-extracted article, losing structure and ruining the title.
		// Better to leave the byline as-is than overwrite with garbage.
		if _, ok := rss.IsTwitterStatusURL(articles[i].URL); ok {
			log.Printf("refetchShortContent: skipping Twitter status URL article=%d url=%s", articles[i].ID, articles[i].URL)
			continue
		}

		wg.Add(1)
		go func(article *model.Article) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			if reused, reuseErr := articleRepo.FindReusablePublicContentForArticle(ctx, article.ID, 300); reuseErr == nil && len(reused) > len(article.Content) {
				wc, rm := rss.ComputeMetrics(reused)
				replaced, err := articleRepo.ReplaceFetchedContent(article.ID, article.Content, reused, wc, rm)
				if err != nil {
					log.Printf("Failed to reuse public content for article %d: %v", article.ID, err)
				} else if replaced {
					log.Printf("Reused public content for article %d: %d chars", article.ID, len(reused))
					if summarizer != nil {
						asyncSummarize(summarizer, articleRepo, article.ID, article.Title, reused)
					}
					return
				}
			}

			ownerCtx, ownerErr := articleRepo.TaskContext(ctx, article.ID)
			if ownerErr != nil {
				return
			}
			owner := taskbudget.Owner(ownerCtx)
			if globalExhausted.Load() {
				return
			}
			exhaustedMu.Lock()
			ownerExhausted := exhaustedOwners[owner]
			exhaustedMu.Unlock()
			if ownerExhausted {
				return
			}
			release, budgetErr := admitBackground(ownerCtx, "background_fetch", func(ctx context.Context) (bool, error) {
				return articleRepo.ContentRefetchDue(ctx, article.ID, article.Content)
			})
			if budgetErr != nil {
				var limitErr *taskbudget.LimitError
				if errors.As(budgetErr, &limitErr) {
					switch limitErr.Reason {
					case "global_daily":
						globalExhausted.Store(true)
					case "user_daily":
						exhaustedMu.Lock()
						exhaustedOwners[owner] = true
						exhaustedMu.Unlock()
					}
				}
				return
			}
			defer release()
			articleCtx, cancel := context.WithTimeout(ownerCtx, 30*time.Second)
			defer cancel()

			log.Printf("Re-fetching content for article %d: %s", article.ID, article.URL)
			content, err := contentFetcher.FetchContent(articleCtx, article.URL)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				log.Printf("Failed to re-fetch content for article %d: %v", article.ID, err)
				if err := articleRepo.DeferContentRetry(article.ID); err != nil {
					log.Printf("Content retry scheduling failed for article %d: %v", article.ID, err)
				}
				return
			}

			if len(content) > len(article.Content) {
				wc, rm := rss.ComputeMetrics(content)
				replaced, err := articleRepo.ReplaceFetchedContent(article.ID, article.Content, content, wc, rm)
				if err != nil {
					log.Printf("Failed to update content for article %d: %v", article.ID, err)
				} else if replaced {
					log.Printf("Updated content for article %d: %d chars", article.ID, len(content))
					if summarizer != nil {
						asyncSummarize(summarizer, articleRepo, article.ID, article.Title, content)
					}
				}
			} else {
				if err := articleRepo.DeferContentRetry(article.ID); err != nil {
					log.Printf("Content retry scheduling failed for article %d: %v", article.ID, err)
				}
			}
		}(&articles[i])
	}

	wg.Wait()
}

func shouldFetch(feed *model.Feed) bool {
	if feed.NextAttemptAt != nil {
		return !time.Now().Before(*feed.NextAttemptAt)
	}
	if feed.LastFetchedAt == nil {
		return true
	}

	elapsed := time.Since(*feed.LastFetchedAt)
	return elapsed >= time.Duration(feed.FetchIntervalMin)*time.Minute
}

func parsePublishedTime(published, updated *time.Time) *time.Time {
	return rss.PublishedTime(published, updated)
}

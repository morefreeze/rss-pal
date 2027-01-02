package main

import (
	"context"
	"errors"
	"github.com/bytedance/rss-pal/internal/airouting"
	"github.com/bytedance/rss-pal/internal/aiusage"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/bytedance/rss-pal/internal/ai"
	"github.com/bytedance/rss-pal/internal/api"
	"github.com/bytedance/rss-pal/internal/backup"
	"github.com/bytedance/rss-pal/internal/config"
	"github.com/bytedance/rss-pal/internal/englife"
	explorelogic "github.com/bytedance/rss-pal/internal/explore"
	"github.com/bytedance/rss-pal/internal/explorecontent"
	"github.com/bytedance/rss-pal/internal/feedback"
	"github.com/bytedance/rss-pal/internal/feedcatalog"
	"github.com/bytedance/rss-pal/internal/opsmonitor"
	"github.com/bytedance/rss-pal/internal/registrationpolicy"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/bytedance/rss-pal/internal/rss"
	"github.com/bytedance/rss-pal/internal/service"
	"github.com/bytedance/rss-pal/internal/sharetoken"
	"github.com/bytedance/rss-pal/internal/sourcedirectory"
	"github.com/bytedance/rss-pal/internal/taskbudget"
	"github.com/bytedance/rss-pal/internal/transcript"
	"github.com/bytedance/rss-pal/internal/useranalytics"
	"github.com/bytedance/rss-pal/internal/version"
	"github.com/bytedance/rss-pal/internal/youtuberelay"
	"github.com/bytedance/rss-pal/internal/zaiquota"
	"github.com/gin-gonic/gin"
)

func main() {
	cfg := config.Load()
	shortShareOrigin, err := config.ValidateShortShareOrigin(cfg.Share.ShortOrigin)
	if err != nil {
		log.Fatalf("invalid SHORT_SHARE_ORIGIN: %v", err)
	}
	cfg.Share.ShortOrigin = shortShareOrigin

	db, err := repository.NewDB(&cfg.Database)
	if err != nil {
		log.Fatalf("Failed to connect to database: %v", err)
	}
	defer db.Close()

	adminDB, err := repository.NewAdminDB(&cfg.Database)
	if err != nil {
		log.Fatalf("Failed to connect to admin database: %v", err)
	}
	defer adminDB.Close()
	policies, err := taskbudget.LoadPolicies()
	if err != nil {
		log.Fatal(err)
	}
	taskBudgets := taskbudget.New(adminDB)
	budgetOverrides := taskbudget.NewOverrideStore(adminDB, policies)
	taskBudgets.SetPolicyResolver(budgetOverrides.EffectivePolicy)
	if len(os.Args) == 2 && os.Args[1] == "--initialize-feed-catalog" {
		if err := initializeFeedCatalog(adminDB, cfg.RSSHub.BaseURL, taskBudgets, policies); err != nil {
			log.Fatal(err)
		}
		return
	}
	monitorConfig, err := opsmonitor.LoadConfig()
	if err != nil {
		log.Fatal(err)
	}
	monitorConfig.ExploreBatchLimit = cfg.Explore.FetchBatchLimit
	monitorService := opsmonitor.NewService(adminDB, monitorConfig, policies).WithAppDB(db).WithPolicyResolver(budgetOverrides.ObservedPolicies)
	stopStability := opsmonitor.StartStabilityMonitor("api", db, monitorService)
	defer stopStability()
	stopFeishuBot := opsmonitor.StartFeishuAlertBot(adminDB)
	defer stopFeishuBot()
	monitorRecorder := opsmonitor.NewRecorder(adminDB)
	defer monitorRecorder.Close()
	httpServer := newHTTPServer(cfg.Server)
	quiesced := make(chan struct{})
	stopTermination := monitorRecorder.InstallTerminationHandler(func(ctx context.Context) { _ = httpServer.Shutdown(ctx); close(quiesced) })
	defer stopTermination()
	taskBudgets.SetObserver(func(owner int, bucket, reason string, retry *time.Time) {
		monitorRecorder.Record(opsmonitor.Event{Kind: "limit", Reason: reason, TaskType: bucket, UserID: owner, RetryAt: retry})
	})
	taskBudgets.SetAdmissionObserver(monitorRecorder.RecordTaskAdmission)
	ai.ConfigureUsageRecorder(aiusage.Recorder(adminDB))
	articleAI := airouting.NewStore(adminDB, cfg.Share.Secret, cfg.Claude.APIKey, cfg.Claude.BaseURL, cfg.Claude.Model)
	ai.ConfigureAdmission(func(ctx context.Context) (func(), error) {
		// Handler-selected bucket, defaulting to manual summaries. On-demand
		// article TOC derivation opts into ai_auto (automatic enrichment of a
		// shared article) so a heavy reading day cannot starve explicit
		// manual summary requests.
		bucket := taskbudget.Bucket(ctx, "ai_manual")
		policy, ok := policies[bucket]
		if !ok {
			bucket, policy = "ai_manual", policies["ai_manual"]
		}
		return taskBudgets.Acquire(ctx, taskbudget.Owner(ctx), bucket, 1, policy)
	})

	feedRepo := repository.NewFeedRepository(db)
	articleRepo := repository.NewArticleRepository(db)
	articleRepo.SetSummaryJobDB(adminDB)
	articleRepo.SetImageBaseDir(cfg.Backup.Dir)
	prefRepo := repository.NewPreferenceRepository(db)
	playbackRepo := repository.NewPlaybackProgressRepository(db)
	progressRepo := repository.NewProgressRepository(db)
	statsRepo := repository.NewStatsRepository(db)
	userRepo := repository.NewUserRepository(db)
	refreshTokenRepo := repository.NewRefreshTokenRepository(db)
	templateRepo := repository.NewTemplateRepository(db)
	shareRepo := repository.NewShareRepository(db)
	weeklyDigestRepo := repository.NewWeeklyDigestRepository(db)
	dailyDigestRepo := repository.NewDailyDigestRepository(db)
	eventRepo := repository.NewEventRepository(db)
	feedHealthRepo := repository.NewFeedHealthRepository(db)
	userTagRepo := repository.NewUserTagRepository(db)
	articleUserTagRepo := repository.NewArticleUserTagRepository(db)
	tagSuggestRepo := repository.NewTagSuggestionRepository(db)
	clipRepo := repository.NewClipRepository(db)
	hiddenRepo := repository.NewHiddenArticleRepository(db)
	heartbeatRepo := repository.NewServiceHeartbeatRepository(db)
	shareSigner, err := sharetoken.NewSigner(cfg.Share.Secret)
	if err != nil {
		log.Fatalf("invalid SHARE_SECRET: %v", err)
	}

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
	summarizerService := service.NewSummarizerService(summarizer)

	backupRunner := backup.NewRunner(cfg.Database, cfg.Backup)

	contentFetcher := rss.NewContentFetcher()
	englifeService, err := englife.NewService(englife.NewSQLStore(adminDB), cfg.EnglifeSessionKey)
	if err != nil {
		log.Fatal(err)
	}
	englifeHandler := api.NewEnglifeHandler(adminDB, englifeService)
	transcriptFetcher := &transcript.EnglifeFallback{Service: englifeService, Primary: &transcript.MultiFetcher{
		Strategies: []transcript.Fetcher{
			&transcript.YouTubeCC{},
			&transcript.BilibiliCC{},
			&transcript.YTDLP{},
			&transcript.HTMLPageScraper{Docs: contentFetcher},
		},
	}}

	pdfImgHandler := api.NewArticleImageHandler(cfg.Backup.Dir,
		api.ArticleImageAccess(articleRepo))
	authHandler := api.NewAuthHandler(cfg, userRepo, refreshTokenRepo)
	accountAuth := api.NewAccountAuthHandler(authHandler, repository.NewAccountAuthRepository(db))
	feedHandler := api.NewFeedHandler(feedRepo, articleRepo, cfg.RSSHub.BaseURL).WithBackupRunner(backupRunner)
	adminHandler := api.NewAdminHandler(adminDB, backupRunner, cfg)
	captureNoteRepo := repository.NewCaptureNoteRepository(db)
	articleHandler := api.NewArticleHandler(articleRepo, articleUserTagRepo, progressRepo, prefRepo, hiddenRepo, summarizerService, contentFetcher).WithCaptureNotes(captureNoteRepo).WithTOCBudget(taskBudgets, policies["interactive"])
	articleHandler.SetTemplateRepo(templateRepo, cfg)
	articleHandler.SetTranscriptFetcher(transcriptFetcher)
	clipFeedHandler := api.NewClipFeedHandler(articleRepo, feedRepo, cfg.RSSHub.BaseURL)
	prefHandler := api.NewPreferenceHandler(prefRepo, articleRepo)
	progressHandler := api.NewProgressHandler(progressRepo, eventRepo)
	rssFetcher := rss.NewFetcher(cfg.RSSHub.BaseURL)
	contentHandler := api.NewContentHandler(articleRepo, feedRepo, rssFetcher)
	statsHandler := api.NewStatsHandler(statsRepo)
	settingsHandler := api.NewSettingsHandler(cfg, templateRepo, userRepo)
	shareHandler := api.NewShareHandler(shareRepo, articleRepo, shareSigner, pdfImgHandler, &api.ShareHandlerOptions{
		Now:                time.Now,
		ShortOrigin:        cfg.Share.ShortOrigin,
		RegistrationPolicy: registrationpolicy.Parse(cfg.Auth.ShareRegistrationMode, cfg.Auth.ShareRegistrationOwners),
	})
	userInterestsRepo := repository.NewUserInterestRepository(db)
	interestsHandler := api.NewInterestsHandler(prefRepo, articleRepo, templateRepo, userInterestsRepo, summarizer, cfg)
	exploreRepo := repository.NewExploreRepository(db)
	exploreSubscriber := explorelogic.NewSubscribeService(db).WithContentCache(adminDB)
	exploreHandler := api.NewExploreHandlerWithSubscriber(exploreRepo, exploreSubscriber).WithContentService(explorecontent.NewArticleContentService(adminDB, nil), taskBudgets, policies)
	weeklyHandler := api.NewWeeklyHandler(articleRepo, weeklyDigestRepo)
	dailyHandler := api.NewDailyHandler(articleRepo, dailyDigestRepo)
	briefingHandler := api.NewBriefingHandler(userRepo)
	briefingIndexHandler := api.NewBriefingIndexHandler(dailyDigestRepo, weeklyDigestRepo)
	bookmarkletHandler := api.NewBookmarkletHandler(userRepo, feedRepo, articleRepo).WithCaptureNotes(captureNoteRepo).
		WithBackupRunner(backupRunner).
		WithImageBaseDir(cfg.Backup.Dir)
	playbackHandler := api.NewPlaybackHandler(playbackRepo, prefRepo)
	eventHandler := api.NewEventHandler(eventRepo)
	feedHealthHandler := api.NewFeedHealthHandler(feedHealthRepo, feedRepo)
	systemHealthHandler := api.NewSystemHealthHandler(heartbeatRepo, time.Now)
	userTagHandler := api.NewUserTagHandler(userTagRepo, articleUserTagRepo, tagSuggestRepo)
	clipHandler := api.NewClipHandler(clipRepo, articleUserTagRepo)
	extensionIngestHandler := api.NewExtensionIngestHandler(feedRepo, articleRepo, userRepo)
	youtubeRelayService := youtuberelay.NewService(youtuberelay.ServiceOptions{
		Resolver: youtuberelay.NewYTDLPResolver(),
	})
	defer youtubeRelayService.Close()
	youtubePlaybackHandler := api.NewYouTubePlaybackHandler(
		api.NewRepositoryYouTubeArticleSource(articleRepo),
		youtubeRelayService,
	)

	router := gin.New()
	router.Use(
		api.RedactedAccessLogger(gin.DefaultWriter),
		api.RedactedRecovery(gin.DefaultErrorWriter),
	)
	// Compress JSON/text responses for clients that opt in. Defensive
	// when the API is reached directly (no nginx); skip already-compressed
	// content types and the streaming summary endpoint that controls its
	// own framing.
	router.Use(api.ResponseCompression())
	// Trust only requests from localhost/private networks (running behind nginx).
	// nginx uses $proxy_add_x_forwarded_for, so Gin walks the chain right-to-left
	// and selects the first untrusted address. This assumes the API port remains
	// reachable only through controlled proxies: a private-network client that
	// can connect directly to the API could still supply a forged XFF chain.
	router.SetTrustedProxies([]string{"127.0.0.1", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"})

	router.Use(func(c *gin.Context) {
		c.Writer.Header().Set("Access-Control-Allow-Origin", "*")
		c.Writer.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		c.Writer.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, If-None-Match, X-Captcha-Response")
		c.Writer.Header().Set("Access-Control-Expose-Headers", "X-New-Token, Retry-After, ETag")
		c.Writer.Header().Set("Access-Control-Allow-Credentials", "true")
		if c.Request.Method == "OPTIONS" {
			c.AbortWithStatus(204)
			return
		}
		c.Next()
	})

	// Health check (public, no auth)
	router.GET("/api/health", func(c *gin.Context) {
		c.JSON(200, gin.H{"status": "ok", "version": version.Version})
	})
	router.GET("/api/internal/health/worker", systemHealthHandler.Worker)

	// Public routes
	readCache := api.NewReadCache()
	trafficHandler := api.NewSiteTrafficHandler(adminDB, cfg.Auth.PublicOrigin, shortShareOrigin)
	trafficLimiter := api.NewShareRateLimiter(120, time.Minute, 4096, time.Now)
	router.POST("/api/traffic/page-view", trafficLimiter, trafficHandler.Post)
	router.POST("/api/traffic/funnel", trafficLimiter, trafficHandler.PostFunnel)
	router.POST("/api/s/funnel", trafficLimiter, trafficHandler.PostFunnel)
	router.GET("/api/public/telemetry-config", api.NewTelemetryConfigHandler(cfg.Telemetry).Get)
	authBudgetRepo := repository.NewAuthRateLimitRepository(db)
	feedbackHandler := api.NewFeedbackHandler(repository.NewFeedbackRepository(db), adminDB, authBudgetRepo,
		api.NewRegistrationVerifier(cfg.Auth), cfg.Backup.Dir, feedback.NewNotifier(cfg.Feedback, opsmonitor.NewSQLFeishuTargetStore(adminDB)))
	router.POST("/api/public/feedback", feedbackHandler.CreatePublic)
	authGuard := api.NewAuthAbuseGuard(authBudgetRepo, cfg.JWT.Secret)
	authHandler.SetAuthAbuseGuard(authGuard)
	authHandler.SetMonitor(monitorRecorder)
	authGuard.SetMonitor(monitorRecorder)
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for range ticker.C {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			if err := authBudgetRepo.Prune(ctx); err != nil {
				log.Print("auth budget cleanup failed")
			}
			cancel()
		}
	}()
	router.GET("/api/auth/registration-config", authHandler.RegistrationConfig)
	router.GET("/api/auth/methods", accountAuth.Methods)
	router.POST("/api/auth/email/code", authGuard.Middleware("register"), accountAuth.EmailCode)
	router.POST("/api/auth/email/verify", authGuard.Middleware("verified"), accountAuth.EmailVerify)
	router.POST("/api/auth/oauth/:provider/start", authGuard.Middleware("verified"), accountAuth.OAuthStart)
	router.GET("/api/auth/oauth/:provider/callback", accountAuth.OAuthCallback)
	router.POST("/api/auth/oauth/:provider/callback", accountAuth.OAuthCallback)
	router.POST("/api/auth/oauth/exchange", authGuard.Middleware("verified"), accountAuth.OAuthExchange)
	router.POST("/api/auth/init", authGuard.Middleware("init"), authHandler.InitAdmin)
	router.POST("/api/auth/login", authGuard.Middleware("login"), authHandler.Login)
	router.POST("/api/auth/register", authGuard.Middleware("register"), authHandler.Register)
	// refresh / logout are also public (no JWT yet on refresh; logout is best-
	// effort and shouldn't 401 if the access JWT is already expired).
	router.POST("/api/auth/refresh", authGuard.Middleware("refresh"), authHandler.Refresh)
	router.POST("/api/auth/logout", authGuard.Middleware("logout"), authHandler.Logout)

	// Public image proxy (no auth — <img> tags can't reliably carry auth headers).
	router.GET("/api/proxy/image", api.NewImageProxy().Handle)
	// Public media proxy for browser audio/video requests. It preserves Range
	// headers and injects a source-origin Referer for hotlink-protected CDNs.
	mediaProxy := api.NewMediaProxy()
	router.GET("/api/proxy/media", mediaProxy.Handle)
	router.HEAD("/api/proxy/media", mediaProxy.Handle)

	// YouTube media URLs are protected by high-entropy, short-lived tickets.
	// They stay outside JWT middleware because browser media requests do not
	// reliably attach the app's Authorization header.
	router.GET("/api/media/youtube/:ticket/manifest.mpd", youtubePlaybackHandler.Manifest)
	router.GET("/api/media/youtube/:ticket/:kind", youtubePlaybackHandler.Media)
	router.HEAD("/api/media/youtube/:ticket/:kind", youtubePlaybackHandler.Media)

	sharePageLimit, shareAssetLimit := api.NewPublicShareRateLimiters(time.Now)
	router.GET("/internal/share-page/long/:token", sharePageLimit, shareHandler.GetLongHTML)
	packHTMLHandler := api.NewPackHTMLHandler()
	router.GET("/internal/pack-page", packHTMLHandler.GetHTML)
	router.GET("/internal/pack-page/:slug", packHTMLHandler.GetHTML)
	router.GET("/internal/share-page/short/:shortCode", sharePageLimit, shareHandler.GetShortHTML)
	router.GET("/api/share/:token", sharePageLimit, shareHandler.GetPublic)
	router.GET("/api/share/:token/assets/:asset", shareAssetLimit, shareHandler.GetAsset)
	router.GET("/api/s/:short_code", sharePageLimit, shareHandler.GetShortPublic)
	router.GET("/api/s/:short_code/assets/:asset", shareAssetLimit, shareHandler.GetShortAsset)
	publicTryHandler := api.NewPublicTrySummaryHandler(contentFetcher, summarizerService, authBudgetRepo, cfg.JWT.Secret)
	feedHandler.WithTrySummaryLookup(publicTryHandler.LookupCached)
	router.POST("/api/public/try-summary", publicTryHandler.Handle)

	shortcutHandler := api.NewShortcutHandler(repository.NewShortcutRepository(db))
	router.POST("/api/shortcuts/connect", shortcutHandler.Connect)
	router.POST("/api/shortcuts/capture",
		api.PublicTokenMiddleware(db, shortcutHandler.ResolveOwner, readCache),
		api.TaskBudgetMiddleware(taskBudgets, policies),
		feedHandler.CaptureFromShortcut)

	// Public bookmarklet capture (CORS + per-user token auth, no JWT).
	// PublicTokenMiddleware resolves the owning user from the bearer
	// bookmarklet_token, opens a per-request tx, and sets app.user_id so
	// every repository.WithCtx call inside the handler runs under RLS.
	router.POST("/api/bookmarklet/capture",
		api.PublicTokenMiddleware(db, bookmarkletHandler.ResolveOwner, readCache),
		api.TaskBudgetMiddleware(taskBudgets, policies),
		bookmarkletHandler.Capture)
	// PDF capture variants share the same per-user bookmarklet token auth.
	// capture-pdf takes multipart form-data with the PDF bytes from the
	// browser; capture-pdf-url asks the server to fetch the PDF itself.
	router.POST("/api/bookmarklet/capture-pdf",
		api.PublicTokenMiddleware(db, bookmarkletHandler.ResolveOwner, readCache),
		api.TaskBudgetMiddleware(taskBudgets, policies),
		bookmarkletHandler.CapturePDF)
	router.POST("/api/bookmarklet/capture-pdf-url",
		api.PublicTokenMiddleware(db, bookmarkletHandler.ResolveOwner, readCache),
		api.TaskBudgetMiddleware(taskBudgets, policies),
		bookmarkletHandler.CapturePDFURL)

	// Extension ingest uses the same per-user bookmarklet token as the
	// bookmarklet capture path (not JWT), so the popup's configured token
	// works for both ⭐ capture-html and ⚡ adapter-driven ingest.
	router.POST("/api/extension/ingest",
		api.PublicTokenMiddleware(db, extensionIngestHandler.ResolveOwner, readCache),
		api.TaskBudgetMiddleware(taskBudgets, policies),
		extensionIngestHandler.Ingest)

	// E-ink desk display bitmap (416x240 1-bit monochrome, 12,480 bytes).
	// Accepts either ?token=<bookmarklet_token>, Authorization: Bearer <token>,
	// or a standard HS256 JWT via PublicTokenMiddleware + RLS transaction.
	einkHandler := api.NewEinkHandler(articleRepo, cfg.JWT.Secret)
	router.GET("/api/eink/rss.bin",
		api.PublicTokenMiddleware(db, einkHandler.ResolveOwner),
		einkHandler.GetRSSBitmap)

	// Public-token authentication plus admin check precedes shared catalog writes.
	redditBrowserHandler := api.NewRedditBrowserHandler(extensionIngestHandler, repository.NewRedditBrowserRepository(adminDB))
	router.POST("/api/extension/reddit-subreddits", redditBrowserHandler.RegisterSubreddit)
	router.GET("/api/extension/reddit-subreddits", redditBrowserHandler.ListSubreddits)
	router.DELETE("/api/extension/reddit-subreddits/:name", redditBrowserHandler.RemoveSubreddit)
	router.POST("/api/extension/reddit-discovery",
		redditBrowserHandler.Ingest)

	router.POST("/api/integrations/englife/complete", englifeHandler.Complete)

	// Protected routes
	apiGroup := router.Group("/api")
	// Register analytics before the shared JWT chain so safety headers also
	// cover authentication failures, without read cache, task budgets or RLS.
	adminUsers := api.NewAdminUsersHandler(adminDB, useranalytics.NewService(adminDB))
	adminUsersGroup := apiGroup.Group("/admin/users", api.AdminUsersHeadersMiddleware(), authHandler.AuthMiddleware())
	adminUsersGroup.GET("/overview", adminUsers.Overview)
	adminUsersGroup.GET("/list", adminUsers.List)
	apiGroup.Use(api.ArticleImageCacheControl())
	apiGroup.Use(authHandler.AuthMiddleware())
	apiGroup.Use(readCache.Middleware())
	apiGroup.GET("/auth/identities", accountAuth.Identities)
	apiGroup.POST("/auth/identities/email/code", authGuard.Middleware("verified"), accountAuth.BindEmailCode)
	apiGroup.POST("/auth/identities/email/verify", authGuard.Middleware("verified"), accountAuth.BindEmailVerify)
	apiGroup.POST("/auth/identities/:provider/start", authGuard.Middleware("verified"), accountAuth.BindOAuthStart)
	monitoringHandler := api.NewAdminMonitoringHandler(adminDB, monitorService)
	apiGroup.GET("/admin/monitoring", monitoringHandler.Get)
	apiGroup.POST("/admin/monitoring/ai-retries/reset", monitoringHandler.ResetAIRetries)
	apiGroup.GET("/admin/integrations/englife", englifeHandler.Get)
	apiGroup.POST("/admin/integrations/englife/pair", englifeHandler.Pair)
	apiGroup.POST("/admin/integrations/englife/check", englifeHandler.Check)
	apiGroup.DELETE("/admin/integrations/englife", englifeHandler.Disconnect)
	adminAI := api.NewAdminAIHandler(adminDB, articleAI)
	zaiQuotaService := zaiquota.NewService(articleAI, zaiquota.EnvConfig{
		ClaudeAPIKey:    cfg.Claude.APIKey,
		ClaudeBaseURL:   cfg.Claude.BaseURL,
		FailoverAPIKey:  cfg.AI.Failover.APIKey,
		FailoverBaseURL: cfg.AI.Failover.BaseURL,
		ReaderAPIKey:    cfg.AI.Reader.APIKey,
		ReaderMCPURL:    cfg.AI.Reader.MCPURL,
	})
	adminZAIQuota := api.NewAdminZAIQuotaHandler(zaiQuotaService)
	redditAdmin := apiGroup.Group("/admin/explore/subreddits", adminAI.RequireAdmin)
	redditAdmin.GET("", redditBrowserHandler.ListManagedSubreddits)
	redditAdmin.DELETE("/:name", redditBrowserHandler.RemoveManagedSubreddit)
	adminAIBudgets := api.NewAdminAIBudgetsHandler(budgetOverrides)
	adminAIGroup := apiGroup.Group("/admin/ai", adminAI.RequireAdmin)
	adminAIGroup.GET("", adminAI.Get)
	adminAIGroup.PUT("", adminAI.Save)
	adminAIGroup.POST("/models", adminAI.Models)
	adminAIGroup.GET("/zai-quota", adminZAIQuota.Get)
	adminAIGroup.GET("/budgets", adminAIBudgets.Get)
	adminAIGroup.PUT("/budgets", adminAIBudgets.Save)
	adminAIGroup.POST("/budgets/release-backlog", adminAIBudgets.ReleaseBacklog)
	catalogService := feedcatalog.NewFeedCatalogService(repository.NewFeedCatalogRepository(adminDB), feedcatalog.CatalogRSSVerifier(cfg.RSSHub.BaseURL))
	catalogHandler := api.NewFeedCatalogHandler(adminDB, catalogService)
	apiGroup.GET("/source-directory", api.NewSourceDirectoryHandler(sourcedirectory.New()).Get)
	apiGroup.GET("/feed-catalog", catalogHandler.PublicList)
	catalogAdmin := apiGroup.Group("/admin/feed-catalog", catalogHandler.RequireAdmin, api.TaskBudgetMiddleware(taskBudgets, policies))
	catalogAdmin.GET("", catalogHandler.List)
	catalogAdmin.POST("", catalogHandler.Create)
	catalogAdmin.PUT("/:id", catalogHandler.Update)
	catalogAdmin.POST("/:id/check", catalogHandler.Check)
	catalogAdmin.POST("/:id/publication", catalogHandler.Publication)
	feedbackAdmin := apiGroup.Group("/admin/feedback", feedbackHandler.RequireAdmin)
	feedbackAdmin.GET("", feedbackHandler.ListAdmin)
	feedbackAdmin.GET("/:id", feedbackHandler.GetAdmin)
	feedbackAdmin.PATCH("/:id", feedbackHandler.UpdateAdmin)
	feedbackAdmin.DELETE("/:id", feedbackHandler.DeleteAdmin)
	feedbackAdmin.GET("/:id/attachments/:attachment_id", feedbackHandler.GetAdminAttachment)
	feedbackUser := apiGroup.Group("/feedback", api.RLSTxMiddleware(db))
	feedbackUser.POST("", feedbackHandler.Create)
	feedbackUser.GET("", feedbackHandler.ListMine)
	feedbackUser.GET("/:id/attachments/:attachment_id", feedbackHandler.GetAttachment)
	userTaskBudget := api.TaskBudgetMiddleware(taskBudgets, policies)
	userRLS := api.RLSTxMiddleware(db)
	// Restrict previews before charging any task budget or opening the user's RLS transaction.
	registerPreviewRoutes(apiGroup.Group("", api.AdminPreviewOnly(adminDB), userTaskBudget, userRLS),
		exploreHandler, dailyHandler, weeklyHandler, briefingHandler, briefingIndexHandler)
	newsletterHandler := api.NewNewsletterHandler(adminDB, summarizer, cfg.Auth.PublicOrigin)
	newsletterHandler.Public(router)
	newsletterHandler.Admin(apiGroup.Group("/admin/newsletter", newsletterHandler.RequireAdmin))
	apiGroup.Use(userTaskBudget, userRLS)
	{
		// Private PDF assets use JWT and the owning article RLS boundary.
		apiGroup.GET("/articles/:id/images/:idx", pdfImgHandler.Serve)
		// User
		apiGroup.GET("/auth/me", authHandler.GetMe)
		apiGroup.PUT("/auth/nickname", authHandler.SetNickname)
		apiGroup.PUT("/auth/nickname/prompted", authHandler.MarkNicknamePrompted)
		apiGroup.PUT("/auth/password", authHandler.ChangePassword)
		apiGroup.PUT("/auth/visibility-floor", authHandler.UpdateVisibilityFloor)
		apiGroup.POST("/auth/invite-codes", authHandler.CreateInviteCode)
		apiGroup.GET("/auth/invite-codes", authHandler.ListInviteCodes)

		// Feeds
		apiGroup.GET("/feeds", feedHandler.GetAll)
		apiGroup.GET("/feeds/export/opml", feedHandler.ExportOPML)
		apiGroup.GET("/feeds/:id", feedHandler.GetByID)
		apiGroup.POST("/feeds", feedHandler.Create)
		apiGroup.POST("/feeds/batch", feedHandler.CreateBatch)
		apiGroup.POST("/feeds/preview", feedHandler.Preview)
		apiGroup.POST("/feeds/oneoff_link_set", feedHandler.CreateOneoffLinkSet)
		apiGroup.PUT("/feeds/:id", feedHandler.Update)
		apiGroup.DELETE("/feeds/:id", feedHandler.Delete)
		apiGroup.POST("/feeds/:id/fetch", feedHandler.FetchNow)
		apiGroup.PATCH("/feeds/:id/status", feedHandler.UpdateStatus)
		apiGroup.PATCH("/feeds/:id/weight", feedHandler.UpdateWeight)
		apiGroup.GET("/feeds/health", feedHealthHandler.Get)

		// Manual tags
		apiGroup.GET("/tags", userTagHandler.ListTags)
		apiGroup.POST("/tags", userTagHandler.CreateTag)
		// /tags/sidebar must be before /tags/:id so Gin doesn't match :id=sidebar
		apiGroup.GET("/tags/sidebar", userTagHandler.GetTagSidebar)
		apiGroup.PATCH("/tags/:id", userTagHandler.RenameTag)
		apiGroup.DELETE("/tags/:id", userTagHandler.DeleteTag)

		// Reading history
		historyHandler := api.NewReadingHistoryHandler(repository.NewReadingHistoryRepository(db))
		apiGroup.GET("/reading-history", historyHandler.List)
		apiGroup.POST("/reading-history/:kind/:id", historyHandler.Record)

		// Articles
		apiGroup.GET("/articles", articleHandler.GetAll)
		apiGroup.GET("/articles/grouped", articleHandler.GetGrouped)
		apiGroup.GET("/articles/search", articleHandler.Search)
		apiGroup.GET("/articles/recommended/link_set", articleHandler.GetLinkSetRecommended)
		apiGroup.GET("/articles/recommended", articleHandler.GetRecommended)
		apiGroup.GET("/articles/unread-count", articleHandler.GetUnreadCount)
		apiGroup.POST("/articles/mark-all-read", articleHandler.MarkAllRead)
		apiGroup.POST("/articles/mark-read-range", articleHandler.MarkReadRange)
		apiGroup.POST("/articles/undo-read", articleHandler.UndoMarkRead)
		apiGroup.GET("/articles/:id", articleHandler.GetByID)
		apiGroup.GET("/articles/:id/summaries", articleHandler.GetSummaries)
		apiGroup.GET("/articles/:id/feed-suggestion", clipFeedHandler.Get)
		apiGroup.GET("/articles/:id/capture-drafts", articleHandler.CaptureDrafts)
		apiGroup.DELETE("/articles/:id/capture-drafts", articleHandler.DeleteCaptureDrafts)
		apiGroup.PATCH("/articles/:id/note", articleHandler.UpdateCaptureNote)
		apiGroup.POST("/articles/:id/youtube-playback", youtubePlaybackHandler.Start)
		apiGroup.POST("/articles/:id/summary", articleHandler.GenerateSummary)
		apiGroup.POST("/articles/:id/toc", articleHandler.GetArticleTOC)
		apiGroup.GET("/articles/:id/summary/input", articleHandler.LocalSummaryInput)
		apiGroup.PUT("/articles/:id/summary/result", articleHandler.SaveLocalSummary)
		apiGroup.POST("/articles/:id/content", contentHandler.FetchContent)
		apiGroup.GET("/articles/:id/export/md", contentHandler.ExportMarkdown)
		apiGroup.POST("/articles/:id/shares", shareHandler.Create)
		apiGroup.GET("/articles/:id/shares", shareHandler.List)
		apiGroup.DELETE("/articles/:id/shares/:share_id", shareHandler.Revoke)
		apiGroup.GET("/articles/:id/playback", playbackHandler.Get)
		apiGroup.PUT("/articles/:id/playback", playbackHandler.Put)
		apiGroup.GET("/articles/:id/tags", userTagHandler.GetArticleTags)
		apiGroup.POST("/articles/:id/tags", userTagHandler.AddArticleTag)
		apiGroup.DELETE("/articles/:id/tags/:tagId", userTagHandler.RemoveArticleTag)
		apiGroup.POST("/articles/:id/suggestions/dismiss", userTagHandler.DismissSuggestion)
		apiGroup.POST("/articles/:id/expand", articleHandler.ExpandChild)
		apiGroup.GET("/articles/:id/candidates", articleHandler.GetCandidates)
		apiGroup.POST("/articles/:id/batch_fetch", articleHandler.BatchFetch)
		apiGroup.DELETE("/articles/:id/fetch-tasks/:childId", articleHandler.CancelLinkFetch)
		apiGroup.POST("/articles/:id/confirm_link_set", articleHandler.ConfirmLinkSetSuggestion)
		apiGroup.POST("/articles/:id/hide", articleHandler.Hide)
		apiGroup.DELETE("/articles/:id/hide", articleHandler.Unhide)

		// (PDF clip image route is registered above as a public endpoint —
		// <img> tags can't carry Bearer tokens, so JWT-gated wouldn't render.)

		// Clip articles (filtered by tags / source / untagged)
		apiGroup.GET("/clip", clipHandler.List)

		// Preferences
		apiGroup.POST("/preferences/like", prefHandler.Like)
		apiGroup.POST("/preferences/dislike", prefHandler.Dislike)
		apiGroup.POST("/preferences/save", prefHandler.Save)
		apiGroup.DELETE("/preferences/save", prefHandler.Unsave)
		apiGroup.POST("/preferences/read-duration", prefHandler.RecordReadDuration)
		apiGroup.GET("/preferences/topics", prefHandler.GetTopics)
		apiGroup.GET("/preferences/tags", prefHandler.GetTags)
		apiGroup.DELETE("/preferences/topics/:id", prefHandler.DeleteTopic)
		apiGroup.DELETE("/preferences/tags/:id", prefHandler.DeleteTag)

		// Progress
		apiGroup.GET("/progress/:article_id", progressHandler.Get)
		apiGroup.POST("/progress/:article_id", progressHandler.Update)
		apiGroup.POST("/progress/:article_id/reset", progressHandler.Reset)

		// Behavioral events (exposure/click)
		apiGroup.POST("/events", eventHandler.Create)

		// Stats
		apiGroup.GET("/stats", statsHandler.GetStats)
		apiGroup.GET("/stats/progress", statsHandler.GetProgress)

		// Interests (with one-version legacy aliases)
		registerInterestRoutes(apiGroup, interestsHandler)

		// Templates
		apiGroup.GET("/templates", settingsHandler.GetTemplates)
		apiGroup.POST("/templates", settingsHandler.CreateTemplate)
		apiGroup.DELETE("/templates/:id", settingsHandler.DeleteTemplate)

		// Settings
		apiGroup.GET("/settings/ai", settingsHandler.GetAIConfig)
		apiGroup.PUT("/settings/ai", settingsHandler.SaveAIConfig)
		apiGroup.PUT("/settings/template", settingsHandler.SetDefaultTemplate)
		apiGroup.POST("/settings/polish-prompt", settingsHandler.PolishPrompt)
		mobilePush := api.NewMobilePushHandler(adminDB)
		apiGroup.POST("/settings/mobile-push/status", mobilePush.Status)
		apiGroup.PUT("/settings/mobile-push", mobilePush.Enroll)
		apiGroup.PATCH("/settings/mobile-push/preferences", mobilePush.UpdatePreferences)
		apiGroup.DELETE("/settings/mobile-push", mobilePush.Remove)
		apiGroup.GET("/settings/shortcuts", shortcutHandler.Status)
		apiGroup.POST("/settings/shortcuts/pair", shortcutHandler.Pair)
		apiGroup.DELETE("/settings/shortcuts", shortcutHandler.Revoke)
		apiGroup.GET("/settings/bookmarklet-token", settingsHandler.GetBookmarkletToken)
		apiGroup.POST("/settings/bookmarklet-token/regenerate", settingsHandler.RegenerateBookmarkletToken)

		// Admin: subscription backup + restore (host-mounted /backups dir)
		apiGroup.GET("/admin/backups", adminHandler.ListBackups)
		apiGroup.POST("/admin/backups", adminHandler.CreateBackupNow)
		apiGroup.POST("/admin/backups/restore", adminHandler.RestoreBackup)
		apiGroup.POST("/admin/backups/restore-upload", adminHandler.RestoreBackupUpload)
		apiGroup.GET("/admin/backups/download/:name", adminHandler.DownloadBackup)
	}

	log.Printf("Server starting on port %s", cfg.Server.Port)
	httpServer.Handler = preserveStreaming(router)
	if err := httpServer.ListenAndServe(); err != nil {
		if errors.Is(err, http.ErrServerClosed) {
			<-quiesced
		} else {
			monitorRecorder.Close()
			log.Fatalf("Failed to start server: %v", err)
		}
	}
}

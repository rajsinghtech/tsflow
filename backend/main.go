package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"
	"github.com/rajsinghtech/tsflow/backend/frontend"
	"github.com/rajsinghtech/tsflow/backend/internal/access"
	"github.com/rajsinghtech/tsflow/backend/internal/accesslog"
	"github.com/rajsinghtech/tsflow/backend/internal/audit"
	"github.com/rajsinghtech/tsflow/backend/internal/config"
	"github.com/rajsinghtech/tsflow/backend/internal/database"
	"github.com/rajsinghtech/tsflow/backend/internal/handlers"
	"github.com/rajsinghtech/tsflow/backend/internal/mcpserver"
	"github.com/rajsinghtech/tsflow/backend/internal/metrics"
	"github.com/rajsinghtech/tsflow/backend/internal/middleware"
	"github.com/rajsinghtech/tsflow/backend/internal/services"
	"github.com/rajsinghtech/tsflow/backend/internal/tsnetserve"
	"net/http"
)

// customLoggingMiddleware provides structured request logging for production
func customLoggingMiddleware() gin.HandlerFunc {
	return gin.LoggerWithConfig(gin.LoggerConfig{
		Formatter: func(param gin.LogFormatterParams) string {
			return fmt.Sprintf("[%s] %s %s %d %s %s\n",
				param.TimeStamp.Format("2006/01/02 - 15:04:05"),
				param.Method,
				param.Path,
				param.StatusCode,
				param.Latency,
				param.ClientIP,
			)
		},
		Output:    os.Stdout,
		SkipPaths: []string{"/health", "/ready"}, // Skip health checks to reduce noise
	})
}

var (
	// Version is set at build time via ldflags by GoReleaser
	Version = "dev"
)

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "--help" || os.Args[1] == "-h") {
		fmt.Println("TSFlow - Tailscale network flow visualizer")
		fmt.Println("Usage: tsflow [--help]")
		fmt.Println("Configuration is supplied through environment variables; see the README for details.")
		return
	}

	// Configure logging to stdout for container visibility
	log.SetOutput(os.Stdout)
	log.SetFlags(log.LstdFlags | log.Lshortfile)

	if err := godotenv.Load("../.env"); err != nil {
		log.Println("No .env file found, using environment variables")
	}

	cfg := config.Load()
	if err := cfg.Validate(); err != nil {
		log.Fatalf("Configuration error: %v", err)
	}

	port := os.Getenv("PORT")
	if port == "" {
		port = cfg.Port
	}

	// Listeners start before the database opens. Opening and loading a large
	// database can take many minutes, and a probe that cannot connect gets
	// the pod restarted. Until the routers are handed over below, /health
	// answers 200 with status starting, /ready answers 503, and every other
	// path answers 503 starting.
	gate := newStartupGate(Version)
	mainHandler := newHandoff(gate)
	var metricsHandler, healthHandler *handoff
	var metricsSrv, healthSrv, httpSrv, tlsSrv *http.Server
	var tsnetSrv *tsnetserve.Server
	if cfg.MetricsEnabled() && !cfg.MetricsSharesMainPort() {
		metricsHandler = newHandoff(gate)
		metricsSrv = newMetricsServer(cfg.MetricsListenAddr(), metricsHandler)
		go func() {
			if err := metricsSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Fatalf("FATAL metrics listener failed: %v", err)
			}
		}()
		log.Printf("Metrics: http://%s/metrics", cfg.MetricsListenAddr())
	}

	requestWhoIs, lazyWhoIs := openAccessWhoIs(cfg)

	if cfg.TsnetServe {
		// Probes cannot reach the tailnet. The health listener serves only
		// /health and /ready, so no data route is exposed off the tailnet.
		// It starts before tsnet joins so a slow join is not killed as
		// unhealthy.
		if cfg.TsnetHealthPort != "" {
			healthHandler = newHandoff(gate)
			healthSrv = newHTTPServer("0.0.0.0:"+cfg.TsnetHealthPort, healthHandler)
			go func() {
				if err := healthSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
					log.Fatalf("FATAL health listener failed: %v", err)
				}
			}()
			log.Printf("Health: http://0.0.0.0:%s/health and /ready (no other routes)", cfg.TsnetHealthPort)
		}

		gate.SetPhase("joining tailnet")
		tsnetCtx, tsnetCancel := context.WithTimeout(context.Background(), 60*time.Second)
		var err error
		tsnetSrv, err = tsnetserve.New(tsnetCtx, cfg)
		tsnetCancel()
		if err != nil {
			log.Fatalf("Failed to start tsnet server: %v", err)
		}
		if lazyWhoIs != nil {
			localClient, err := tsnetSrv.LocalClient()
			if err != nil {
				log.Fatalf("Failed to open tsnet local client: %v", err)
			}
			lazyWhoIs.Set(localClient)
		}

		tlsSrv = newHTTPServer("", mainHandler)
		httpSrv = newHTTPServer("", mainHandler)
		go func() {
			if err := tlsSrv.Serve(tsnetSrv.TLSListener()); err != nil && err != http.ErrServerClosed {
				log.Fatalf("FATAL tsnet TLS serve failed: %v", err)
			}
		}()
		go func() {
			if err := httpSrv.Serve(tsnetSrv.HTTPListener()); err != nil && err != http.ErrServerClosed {
				log.Fatalf("FATAL tsnet HTTP serve failed: %v", err)
			}
		}()
	} else {
		httpSrv = newHTTPServer("0.0.0.0:"+port, mainHandler)
		go func() {
			if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Fatalf("FATAL Failed to start server: %v", err)
			}
		}()
		log.Printf("Listening on port %s; /ready answers 503 until the database is loaded", port)
	}

	// Initialize SQLite database
	gate.SetPhase("opening database")
	dbPath := os.Getenv("TSFLOW_DB_PATH")
	if dbPath == "" {
		// Default to data directory
		dbPath = filepath.Join(".", "data", "tsflow.db")
	}

	// Ensure data directory exists
	if err := os.MkdirAll(filepath.Dir(dbPath), 0755); err != nil {
		log.Fatalf("Failed to create data directory: %v", err)
	}

	sqliteCache, err := cfg.SQLiteCacheBytes()
	if err != nil {
		log.Fatalf("Invalid configuration: %v", err)
	}
	sqliteMmap, err := cfg.SQLiteMmapBytes()
	if err != nil {
		log.Fatalf("Invalid configuration: %v", err)
	}
	store, err := database.NewSQLiteStoreWithOptions(dbPath, database.SQLiteOptions{
		WriterCacheBytes: sqliteCache,
		MmapBytes:        sqliteMmap,
	})
	if err != nil {
		log.Fatalf("Failed to create database store: %v", err)
	}
	log.Printf("SQLite: writer cache %d MiB, mmap %d MiB", sqliteCache>>20, sqliteMmap>>20)

	cacheBytes, err := cfg.GraphCacheBytes()
	if err != nil {
		log.Fatalf("Invalid configuration: %v", err)
	}
	store.SetClosedHourCacheBytes(cacheBytes)
	if cacheBytes > 0 {
		log.Printf("Graph cache: up to %d MiB of closed hours", cacheBytes>>20)
	} else {
		log.Printf("Graph cache: disabled")
	}

	// Initialize database schema
	gate.SetPhase("loading database")
	ctx := context.Background()
	initStarted := time.Now()
	if err := store.Init(ctx); err != nil {
		log.Fatalf("Failed to initialize database: %v", err)
	}
	initDuration := time.Since(initStarted)

	gate.SetPhase("starting tailnets")
	// Create one service and poller per tailnet. Env-only configuration is a
	// single entry with id default, which is what the current API reads.
	tailnets, err := cfg.ResolveTailnets()
	if err != nil {
		log.Fatalf("Configuration error: %v", err)
	}
	pollerConfig, err := services.PollerConfigFrom(cfg)
	if err != nil {
		log.Fatalf("Configuration error: %v", err)
	}
	newRegistry := services.NewRegistry
	if isolate, _ := config.LoadIsolateTailnetFailures(); isolate { // checked by cfg.Validate
		newRegistry = services.NewIsolatingRegistry
	}
	registry, err := newRegistry(ctx, tailnets, store, pollerConfig)
	if err != nil {
		log.Fatalf("Failed to configure tailnets: %v", err)
	}
	registry.LogConfigured()

	// Metrics stay nil, and add nothing to any path, unless
	// TSFLOW_METRICS_ADDR is set.
	var promMetrics *metrics.Metrics
	if cfg.MetricsEnabled() {
		promMetrics = metrics.New(metrics.Options{
			Version:    Version,
			Registry:   registry,
			Store:      metrics.SQLiteStore(store),
			Traffic:    cfg.MetricsTraffic,
			TopTalkers: cfg.MetricsTopTalkerCount(),
		})
		promMetrics.SetDBInitDuration(initDuration)
		promMetrics.Instrument(registry)
	}

	pollerCtx, pollerCancel := context.WithCancel(context.Background())
	defer pollerCancel()
	// Count pair rows stored before the per-minute counters existed. Until
	// this finishes, the data range and poller status count node_pairs as
	// before.
	go func() {
		started := time.Now()
		err := store.BuildPairRowCounts(pollerCtx)
		if err != nil && pollerCtx.Err() == nil {
			log.Printf("Warning: pair row counters not built, row counts will scan node_pairs: %v", err)
		}
		if promMetrics != nil {
			promMetrics.PairRowCountersDone(time.Since(started), err)
		}
	}()
	if err := registry.Start(pollerCtx); err != nil {
		log.Printf("Warning: Failed to start poller: %v", err)
	}

	// Data routes resolve ?tailnet= from the registry on each request. The
	// service and poller fields stay pointed at id default when it exists so
	// a handler constructed without the registry still matches that path.
	var tailscaleService *services.TailscaleService
	var poller *services.Poller
	if entry, ok := registry.Default(); ok {
		tailscaleService = entry.Service
		poller = entry.Poller
	} else if len(tailnets) > 1 {
		log.Printf("No tailnet with id %s is configured. Data routes need a tailnet query parameter.", database.DefaultTailnetID)
	}

	handlerService := handlers.NewHandlers(tailscaleService, store, poller, Version)
	handlerService.UseRegistry(registry)

	// Configuration audit logs are off unless TSFLOW_AUDIT_ENABLED is set.
	// They live in their own SQLite file so they never wait on flow writes.
	auditCfg, err := config.LoadAudit(dbPath)
	if err != nil {
		log.Fatalf("Configuration error: %v", err)
	}
	auditMgr := startAudit(ctx, pollerCtx, auditCfg, tailnets, registry)
	if promMetrics != nil && auditCfg.Enabled {
		promMetrics.InstrumentAudit(auditMgr, auditCfg.DBPath)
	}
	handlerService.UseAudit(auditMgr, handlers.NewAuditGate(auditMgr != nil, auditCfg.Viewers))

	// Configure Gin logging
	var router *gin.Engine
	if cfg.Environment == "production" {
		// In production, use custom logging middleware instead of completely disabling logs
		gin.SetMode(gin.ReleaseMode)
		gin.DefaultWriter = os.Stdout
		gin.DefaultErrorWriter = os.Stderr
		router = gin.New()
		router.Use(gin.Recovery())
		router.Use(customLoggingMiddleware())
	} else {
		router = gin.Default()
	}
	if promMetrics != nil {
		router.Use(promMetrics.Middleware())
	}
	accessLogMode, err := config.LoadAccessLogMode()
	if err != nil {
		log.Fatalf("Configuration error: %v", err)
	}
	if accessLogMode != config.AccessLogOff {
		router.Use(accesslog.Middleware(os.Stdout, accessLogMode == config.AccessLogAll))
		log.Printf("Access log: %s", accessLogMode)
	}
	trustedProxies, err := cfg.ClientIPTrustedProxies()
	if err == nil {
		err = middleware.ConfigureClientIP(router, trustedProxies)
	}
	if err != nil {
		log.Fatalf("Invalid trusted proxies: %v", err)
	}
	router.Use(middleware.WarnUntrustedForwarded(trustedProxies))

	router.HandleMethodNotAllowed = true

	// Add gzip compression middleware. /mcp is left uncompressed so
	// streamable HTTP responses are not wrapped.
	router.Use(gzip.Gzip(gzip.DefaultCompression, gzip.WithExcludedPaths([]string{"/mcp"})))

	corsConfig := middleware.CORSConfig(cfg.Environment, cfg.AllowedCORSOrigins)
	router.Use(cors.New(corsConfig))

	// Add CSP middleware for security
	router.Use(middleware.CSPMiddleware())

	router.GET("/health", handlerService.HealthCheck)
	router.GET("/ready", handlerService.Readiness)

	api := router.Group("/api")
	api.Use(middleware.RateLimitMiddleware(middleware.DefaultRateLimitConfig()))
	{
		api.GET("/health", handlerService.HealthCheck)
		if cfg.Access.Enabled {
			api.Use(access.Middleware(cfg.Access, requestWhoIs))
		}
		api.GET("/whoami", handlerService.WhoAmI)
		// Existing endpoints (live API queries) - short cache
		liveCache := middleware.CacheMiddleware(middleware.ShortCacheConfig())
		api.GET("/devices", liveCache, handlerService.GetDevices)
		api.GET("/services-records", liveCache, handlerService.GetServicesAndRecords)
		api.GET("/network-logs", liveCache, handlerService.GetNetworkLogs)
		api.GET("/network-map", liveCache, handlerService.GetNetworkMap)
		api.GET("/devices/:deviceId/flows", handlerService.GetDeviceFlows)
		api.GET("/dns/nameservers", liveCache, handlerService.GetDNSNameservers)

		// Stored historical data - longer cache for time-series
		histCache := handlerService.SkipCacheWhileUnfilled(middleware.CacheMiddleware(middleware.LongCacheConfig()), false)
		api.GET("/flow-logs", handlerService.GetStoredFlowLogs)
		api.GET("/flow-logs/aggregated", histCache, handlerService.GetAggregatedFlowLogs)
		api.GET("/flow-logs/range", handlerService.GetDataRange)
		api.GET("/bandwidth", histCache, handlerService.GetBandwidthAggregated)

		// Stats endpoints - longer cache for aggregated analytics
		statsCache := handlerService.SkipCacheWhileUnfilled(middleware.CacheMiddleware(middleware.LongCacheConfig()), true)
		stats := api.Group("/stats")
		{
			stats.GET("/overview", statsCache, handlerService.GetStatsOverview)
			stats.GET("/top-talkers", statsCache, handlerService.GetTopTalkers)
			stats.GET("/top-pairs", statsCache, handlerService.GetTopPairs)
			stats.GET("/node/:id", statsCache, handlerService.GetNodeDetailStats)
		}
		analytics := api.Group("/analytics")
		{
			analytics.GET("/talkers", statsCache, handlerService.GetRankedTalkers)
			analytics.GET("/pairs", statsCache, handlerService.GetRankedPairs)
			analytics.GET("/new-pairs", statsCache, handlerService.GetNewPairs)
			analytics.GET("/device-timeline", statsCache, handlerService.GetDeviceTimeline)
			analytics.GET("/me", statsCache, handlerService.GetViewerSummary)
		}

		// Policy endpoints
		api.GET("/policy", liveCache, handlerService.GetPolicy)
		api.GET("/users", liveCache, handlerService.GetUsers)

		// Status endpoints - no cache
		noCache := middleware.CacheMiddleware(middleware.NoCacheConfig())
		api.GET("/tailnets", noCache, handlerService.ListTailnets)
		api.GET("/poller/status", noCache, handlerService.GetPollerStatus)
		api.POST("/poller/trigger", handlerService.TriggerPoll)

		// Configuration audit logs. Every route answers 404 when audit is
		// off and 403 for a viewer outside TSFLOW_AUDIT_VIEWERS.
		auditRoutes := api.Group("/audit")
		{
			auditRoutes.GET("/status", noCache, handlerService.GetAuditStatus)
			auditRoutes.GET("/events", noCache, handlerService.GetAuditEvents)
			auditRoutes.GET("/events/:id", noCache, handlerService.GetAuditEvent)
			auditRoutes.GET("/groups/:groupId", noCache, handlerService.GetAuditGroup)
			auditRoutes.GET("/facets", noCache, handlerService.GetAuditFacets)
			auditRoutes.GET("/users/:login", noCache, handlerService.GetAuditUser)
			auditRoutes.GET("/nodes/:nodeId", noCache, handlerService.GetAuditNode)
			auditRoutes.GET("/catalog", handlerService.GetAuditCatalog)
			auditRoutes.GET("/insights", noCache, handlerService.GetAuditInsights)
			auditRoutes.GET("/export", noCache, handlerService.GetAuditExport)
		}
	}

	var mcpToolObserver func(string, time.Duration, bool)
	if promMetrics != nil {
		mcpToolObserver = promMetrics.ObserveMCPTool
	}
	mcpserver.Mount(router, mcpserver.Options{
		Enabled:  cfg.MCPEnabled,
		Access:   cfg.Access,
		WhoIs:    requestWhoIs,
		Handlers: handlerService,
		Version:  Version,
		// A separate budget from /api so MCP agents and the UI don't starve
		// each other.
		RateLimit:    middleware.RateLimitMiddleware(middleware.DefaultRateLimitConfig()),
		ToolObserver: mcpToolObserver,
	})

	// Metrics normally get their own listener. Pointing TSFLOW_METRICS_ADDR
	// at PORT serves /metrics next to the UI instead, outside /api and its
	// access checks.
	if promMetrics != nil {
		if cfg.MetricsSharesMainPort() {
			router.GET("/metrics", gin.WrapH(promMetrics.Handler()))
			log.Printf("Metrics: /metrics on the main port %s", cfg.Port)
		} else if metricsHandler != nil {
			metricsHandler.Set(promMetrics.Handler())
		}
	}

	// Register embedded frontend (must be after API routes)
	if err := frontend.RegisterFrontend(router); err != nil {
		if errors.Is(err, frontend.ErrFrontendNotIncluded) {
			log.Println("Frontend not embedded in build, skipping frontend registration")
			log.Println("Run `npm run build` in frontend/ then rebuild Go binary to embed frontend")
		} else {
			log.Fatalf("Failed to register frontend: %v", err)
		}
	} else {
		log.Println("Embedded frontend registered successfully")
	}

	log.Printf("=== TSFlow Server Starting ===")
	log.Printf("Port: %s", port)
	if len(tailnets) == 1 {
		log.Printf("Tailnet: %s", tailnets[0].Name)
	} else {
		log.Printf("Tailnets: %d", len(tailnets))
	}
	log.Printf("API URL: %s", cfg.TailscaleAPIURL)
	log.Printf("Environment: %s", cfg.Environment)
	log.Printf("Database: %s", dbPath)
	log.Printf("Poll Interval: %s", pollerConfig.PollInterval)
	if pollerConfig.FlowBackend == config.FlowBackendAPI {
		log.Printf("Poll Delay: %s", pollerConfig.PollDelay)
	}
	log.Printf("Retention: %s", pollerConfig.Retention)
	log.Printf("Flow Backend: %s", pollerConfig.FlowBackend)
	if pollerConfig.FlowBackend == "s3" || pollerConfig.FlowBackend == "gcs" {
		authMode := pollerConfig.ObjectStore.AuthMode
		if authMode == "" {
			authMode = "static"
		}
		log.Printf("Flow Object Store: bucket=%s prefix=%s endpoint=%s auth=%s maxObjectsPerPoll=%d",
			pollerConfig.ObjectStore.Bucket,
			pollerConfig.ObjectStore.Prefix,
			pollerConfig.ObjectStore.Endpoint,
			authMode,
			pollerConfig.ObjectStore.MaxObjects,
		)
	}

	// Log authentication method being used. The single-tailnet env path keeps
	// the original line. A tailnet file logs only the method, not the secret.
	if cfg.TailnetsFile == "" {
		switch {
		case cfg.TailscaleAuth == config.TailscaleAuthWIF:
			maskedID := cfg.TailscaleWIFClientID
			if len(maskedID) > 4 {
				maskedID = "****" + maskedID[len(maskedID)-4:]
			}
			log.Printf("Authentication: workload identity federation (Client ID: %s)", maskedID)
		case cfg.TailscaleOAuthClientID != "" && cfg.TailscaleOAuthClientSecret != "":
			maskedID := cfg.TailscaleOAuthClientID
			if len(maskedID) > 4 {
				maskedID = "****" + maskedID[len(maskedID)-4:]
			}
			log.Printf("Authentication: OAuth Client Credentials (Client ID: %s)", maskedID)
		default:
			log.Printf("Authentication: API Key")
		}
	} else {
		for _, spec := range tailnets {
			method := "API key"
			switch spec.AuthMode {
			case config.TailscaleAuthOAuth:
				method = "OAuth"
			case config.TailscaleAuthWIF:
				method = "workload identity federation"
			}
			log.Printf("Tailnet %s authentication: %s", spec.ID, method)
		}
	}

	if cfg.Access.Enabled {
		log.Printf("Access control: mode=%s", cfg.Access.Mode)
		if cfg.Access.Grants == config.AccessGrantsIdentity {
			log.Printf("Access control: grants=identity")
		}
		if cfg.Access.Capability != "" {
			log.Printf("Access control: capability=%s", cfg.Access.Capability)
		}
		if cfg.Access.Autoscope != config.AccessAutoscopeOff {
			log.Printf("Access control: autoscope=%s", cfg.Access.Autoscope)
		}
		if cfg.TsnetFunnel {
			log.Printf("Access control: funnel has no tailnet identity, so those requests are denied")
		}
	}

	if cfg.TsnetServe {
		log.Printf("Mode: tsnet (embedded Tailscale node)")
		log.Printf("Hostname: %s", cfg.TsnetHostname)
		if len(cfg.TsnetTags) > 0 {
			log.Printf("Tags: %v", cfg.TsnetTags)
		}
		if cfg.TsnetClientID != "" {
			log.Printf("tsnet auth: workload identity federation (TS_CLIENT_ID)")
		} else {
			log.Printf("tsnet auth: OAuth client secret")
		}
		log.Printf("Funnel: %v", cfg.TsnetFunnel)
	} else {
		log.Printf("Server ready at http://0.0.0.0:%s", port)
	}
	// Hand the listeners their real routers. From here /health reports
	// healthy and /ready answers 200.
	if healthHandler != nil {
		healthRouter := gin.New()
		healthRouter.Use(gin.Recovery())
		healthRouter.GET("/health", handlerService.HealthCheck)
		healthRouter.GET("/ready", handlerService.Readiness)
		healthHandler.Set(healthRouter)
	}
	mainHandler.Set(router)
	gate.SetPhase("ready")
	log.Printf("=== Server Started Successfully === (startup took %s)", time.Since(gate.started).Round(time.Millisecond))

	// Graceful shutdown handling
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	log.Println("Shutting down server...")

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	if tlsSrv != nil {
		tlsSrv.Shutdown(shutdownCtx)
	}
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		log.Printf("Error shutting down HTTP server: %v", err)
	}
	if healthSrv != nil {
		healthSrv.Shutdown(shutdownCtx)
	}
	if metricsSrv != nil {
		metricsSrv.Shutdown(shutdownCtx)
	}
	shutdownCancel()
	if tsnetSrv != nil {
		tsnetSrv.Close()
	}

	// Stop the pollers gracefully. Each poller cancels its own requests.
	pollerCancel()
	registry.Stop()
	if auditMgr != nil {
		auditMgr.Stop()
		if err := auditMgr.Store().Close(); err != nil {
			log.Printf("Error closing audit database: %v", err)
		}
	}

	// Close database connection
	if err := store.Close(); err != nil {
		log.Printf("Error closing database: %v", err)
	}

	log.Println("Server stopped")
}

// openAccessWhoIs prepares the WhoIs client for an enabled access mode.
// Header mode probes the local tailscaled socket and falls back to
// identity headers when it is not there. tsnet mode fills the client
// in after the node is up.
func openAccessWhoIs(cfg *config.Config) (access.WhoIsClient, *access.LazyWhoIs) {
	if cfg == nil || !cfg.Access.Enabled {
		return nil, nil
	}
	if cfg.Access.Mode == config.AccessModeHeader {
		client, err := access.OpenLocalWhoIs(cfg.Access)
		if err != nil {
			log.Fatalf("Configuration error: %v", err)
		}
		if client != nil {
			log.Printf("Access control: WhoIs for proxied peers via local tailscaled")
			return client, nil
		}
		if cfg.Access.LocalWhoIs != "off" {
			log.Printf("Access control: local tailscaled not reachable; trusting identity headers from trusted proxies")
		}
		return nil, nil
	}
	if cfg.Access.Mode == config.AccessModeTsnet {
		lazy := access.NewLazyWhoIs()
		return lazy, lazy
	}
	return nil, nil
}

// startAudit opens audit.db and starts one audit poller per tailnet. It
// returns nil when audit is off or cannot start; a broken audit setup logs
// and leaves the flow viewer running.
func startAudit(initCtx, runCtx context.Context, cfg config.Audit, tailnets []config.TailnetSpec, registry *services.Registry) *services.AuditManager {
	if !cfg.Enabled {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(cfg.DBPath), 0755); err != nil {
		log.Printf("ERROR audit logs disabled: %v", err)
		return nil
	}
	auditStore, err := audit.Open(cfg.DBPath)
	if err == nil {
		err = auditStore.Init(initCtx)
	}
	if err != nil {
		log.Printf("ERROR audit logs disabled: %v", err)
		return nil
	}
	mgr, err := services.NewAuditManager(initCtx, cfg, tailnets, registry, auditStore)
	if err != nil {
		auditStore.Close()
		log.Printf("ERROR audit logs disabled: %v", err)
		return nil
	}
	mgr.Start(runCtx)
	log.Printf("Audit logs: %s, retention %s, %d viewers listed", cfg.DBPath, config.FormatLongDuration(cfg.Retention), len(cfg.Viewers))
	return mgr
}

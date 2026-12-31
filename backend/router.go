package main

import (
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
	"github.com/rajsinghtech/tsflow/backend/frontend"
	"github.com/rajsinghtech/tsflow/backend/internal/access"
	"github.com/rajsinghtech/tsflow/backend/internal/accesslog"
	"github.com/rajsinghtech/tsflow/backend/internal/config"
	"github.com/rajsinghtech/tsflow/backend/internal/handlers"
	"github.com/rajsinghtech/tsflow/backend/internal/mcpserver"
	"github.com/rajsinghtech/tsflow/backend/internal/metrics"
	"github.com/rajsinghtech/tsflow/backend/internal/middleware"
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

// newRouter builds the main HTTP router: middleware, API routes, /mcp and
// the embedded frontend. promMetrics and metricsHandler may be nil.
func newRouter(cfg *config.Config, handlerService *handlers.Handlers, requestWhoIs access.WhoIsClient, promMetrics *metrics.Metrics, metricsHandler *handoff) (*gin.Engine, error) {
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
	accessLogMode, err := config.LoadAccessLogMode(cfg.Access.Enabled)
	if err != nil {
		return nil, fmt.Errorf("Configuration error: %w", err)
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
		return nil, fmt.Errorf("Invalid trusted proxies: %w", err)
	}
	router.Use(middleware.WarnUntrustedForwarded(trustedProxies))

	router.HandleMethodNotAllowed = true

	router.Use(middleware.CheckHost(cfg.ChecksHost(), cfg.AllowedHosts))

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
		noCache := middleware.CacheMiddleware(middleware.NoCacheConfig())
		api.GET("/whoami", noCache, handlerService.WhoAmI)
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
		api.GET("/flow-logs/range", noCache, handlerService.GetDataRange)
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
		// CheckHost above, or access control, already covers /mcp.
		HostChecked: true,
	})

	// Metrics normally get their own listener. Pointing TSFLOW_METRICS_ADDR
	// at PORT serves /metrics next to the UI instead, which config allows
	// only while access control is off.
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
			return nil, fmt.Errorf("Failed to register frontend: %w", err)
		}
	} else {
		log.Println("Embedded frontend registered successfully")
	}

	return router, nil
}

// newHealthRouter serves only the probes, for the plain listener next to
// tsnet.
func newHealthRouter(handlerService *handlers.Handlers) *gin.Engine {
	healthRouter := gin.New()
	healthRouter.Use(gin.Recovery())
	healthRouter.GET("/health", handlerService.HealthCheck)
	healthRouter.GET("/ready", handlerService.Readiness)
	return healthRouter
}

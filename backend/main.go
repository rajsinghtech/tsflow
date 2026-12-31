package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/joho/godotenv"
	"github.com/rajsinghtech/tsflow/backend/internal/access"
	"github.com/rajsinghtech/tsflow/backend/internal/audit"
	"github.com/rajsinghtech/tsflow/backend/internal/config"
	"github.com/rajsinghtech/tsflow/backend/internal/database"
	"github.com/rajsinghtech/tsflow/backend/internal/handlers"
	"github.com/rajsinghtech/tsflow/backend/internal/metrics"
	"github.com/rajsinghtech/tsflow/backend/internal/services"
	"github.com/rajsinghtech/tsflow/backend/internal/tsnetserve"
	"net/http"
)

var (
	// Version is set at build time via ldflags by GoReleaser
	Version = "dev"
)

func main() {
	if len(os.Args) > 1 {
		if os.Args[1] == "--help" || os.Args[1] == "-h" {
			printUsage(os.Stdout)
			return
		}
		fmt.Fprintf(os.Stderr, "tsflow: unknown argument %q\n\n", os.Args[1])
		printUsage(os.Stderr)
		os.Exit(2)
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
	for _, warning := range cfg.Warnings(os.Environ()) {
		log.Printf("Warning: %s", warning)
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
	var metricsSrv, healthSrv, httpSrv, tlsSrv, extraSrv *http.Server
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
		httpSrv = newHTTPServer(cfg.ListenAddress(port), mainHandler)
		go func() {
			if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Fatalf("FATAL Failed to start server: %v", err)
			}
		}()
		log.Printf("Listening on %s; /ready answers 503 until the database is loaded", httpSrv.Addr)
		if extra := cfg.ExtraListenAddress(port); extra != "" {
			extraSrv = newHTTPServer(extra, mainHandler)
			go func() {
				// IPv6 may be off on this host; the IPv4 listener still serves.
				if err := extraSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
					log.Printf("Warning: cannot listen on %s: %v", extra, err)
				}
			}()
			log.Printf("Also listening on %s for the trusted IPv6 proxy", extra)
		}
	}
	if warning := cfg.ExposureWarning(); warning != "" {
		log.Printf("Warning: %s", warning)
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
	if err := services.CheckRetentionDefault(ctx, store, cfg, tailnets, pollerConfig, time.Now()); err != nil {
		store.Close()
		log.Fatalf("Configuration error: %v", err)
	}
	if path, age, ok := store.MigrationBackup(); ok && pollerConfig.Retention > 0 && age > pollerConfig.Retention {
		log.Printf("Warning: the pre-migration backup %s is older than retention (%s) and still holds that data. Delete it if you no longer need it.", path, pollerConfig.Retention)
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

	router, err := newRouter(cfg, handlerService, requestWhoIs, promMetrics, metricsHandler)
	if err != nil {
		log.Fatal(err)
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
	}

	if cfg.TsnetServe {
		log.Printf("Mode: tsnet (embedded Tailscale node)")
		log.Printf("Hostname: %s", cfg.TsnetHostname)
		if len(cfg.TsnetTags) > 0 {
			log.Printf("Tags: %v", cfg.TsnetTags)
		}
		if cfg.TsnetClientID != "" {
			log.Printf("tsnet auth: workload identity federation (TS_CLIENT_ID)")
		} else if cfg.TsnetAuthKey != "" {
			log.Printf("tsnet auth: auth key (TS_AUTHKEY)")
		} else if cfg.TsnetClientSecret != "" {
			log.Printf("tsnet auth: separate OAuth client secret (TS_CLIENT_SECRET)")
		} else {
			log.Printf("tsnet auth: OAuth client secret")
		}
	} else {
		log.Printf("Server ready at http://%s", httpSrv.Addr)
	}
	// Hand the listeners their real routers. From here /health reports
	// healthy and /ready answers 200.
	if healthHandler != nil {
		healthHandler.Set(newHealthRouter(handlerService))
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
	if extraSrv != nil {
		extraSrv.Shutdown(shutdownCtx)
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

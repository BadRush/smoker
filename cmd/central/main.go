package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"smoker/internal/central/alerts"
	"smoker/internal/central/auth"
	"smoker/internal/central/cache"
	"smoker/internal/central/config"
	"smoker/internal/central/db"
	"smoker/internal/central/httpapi"
	"smoker/internal/central/ingest"
	"smoker/internal/central/ingress"
	"smoker/internal/central/wshub"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	})))

	cfg, err := config.LoadCentral()
	if err != nil {
		slog.Error("invalid central configuration", "err", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := db.NewPool(ctx, cfg.DatabaseURL)
	if err != nil {
		slog.Error("database connection failed", "err", err)
		os.Exit(1)
	}
	defer pool.Close()

	if err := db.RunMigrations(ctx, pool); err != nil {
		slog.Error("database migration failed", "err", err)
		os.Exit(1)
	}

	store := db.NewStore(pool)
	if err := store.EnsureBootstrap(ctx, cfg); err != nil {
		slog.Error("bootstrap failed", "err", err)
		os.Exit(1)
	}

	rollingCache := ingest.NewRollingCache(10 * time.Minute)
	ingestor := ingest.NewIngestor(pool, rollingCache)
	if err := ingestor.WarmCache(ctx); err != nil {
		slog.Warn("warm cache failed", "err", err)
	}

	seriesCache := cache.NewService(
		cache.NewResilientCache(ctx, cfg.RedisURL, cache.NewMemoryCache(256, 32<<20)),
	)
	defer func() { _ = seriesCache.Close() }()
	slog.Info("series query cache initialized", "backend", seriesCache.Backend())

	hub := wshub.NewHub(store, ingestor, cfg.JWTSecret)
	hub.SetNocTVAllowUnauth(cfg.NocTVAllowUnauth)
	hub.SetNocTVKioskToken(cfg.NocTVKioskToken)
	notifier := alerts.NewNotifier()
	aesKey := auth.DeriveAESKey(cfg.AppEncryptionKey)
	evaluator := alerts.NewEvaluator(store, rollingCache, hub, notifier, aesKey, nil)
	evaluator.SetPublicBaseURL(cfg.PublicBaseURL)
	evaluator.SetShareSigningSecret(cfg.JWTSecret)

	trustedProxies := auth.DefaultTrustedProxyMatcher()
	aclEval := auth.NewACLEvaluator()
	if aclSt, err := store.GetSecurityACLSettings(ctx); err == nil {
		if err := aclEval.SetPolicy(ingress.ACLPolicyFromSettings(aclSt)); err != nil {
			slog.Warn("invalid persisted IP ACL policy ignored", "err", err)
		}
	} else {
		slog.Warn("load security ACL settings failed", "err", err)
	}
	edgeClient := ingress.NewCaddyClient(cfg.GatewayAdminURL)
	ingressMgr := ingress.NewManager(store, edgeClient, aesKey, cfg.GatewayPublicPortsEnabled, cfg.AppPort, cfg.LocalGatewayPort)
	ingressMgr.SetCachedACL(aclEval.Policy())
	ingressMgr.OnSync(func(st db.IngressSettings) {
		if len(st.TrustedProxyCIDRs) > 0 {
			_ = trustedProxies.SetCIDRs(st.TrustedProxyCIDRs)
		}
		// CF-Connecting-IP is only trustworthy behind Cloudflare Tunnel; strip trust in every other mode.
		trustedProxies.SetTrustCloudflare(st.IngressMode == "tunnel")
		var allowedHosts []string
		if st.Domain != "" {
			allowedHosts = append(allowedHosts, st.Domain)
		}
		allowedHosts = append(allowedHosts, st.AliasDomains...)
		hub.SetAllowedOrigins(allowedHosts)
		evaluator.SetPublicBaseURL(ingress.EffectivePublicBaseURL(st, "", cfg.PublicBaseURL))
	})
	ingressMgr.StartStartupReconciler(ctx)

	go hub.RunStalenessMonitor(ctx)
	go evaluator.Run(ctx)

	router := httpapi.NewRouter(httpapi.Dependencies{
		Config:         cfg,
		Store:          store,
		Cache:          rollingCache,
		SeriesCache:    seriesCache,
		Hub:            hub,
		Notifier:       notifier,
		IncidentState:  evaluator,
		Ingress:        ingressMgr,
		TrustedProxies: trustedProxies,
		ACLEvaluator:   aclEval,
		AESKey:         aesKey,
	})

	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	go func() {
		slog.Info("smoker central starting", "listen_addr", cfg.ListenAddr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("http server stopped unexpectedly", "err", err)
			stop()
		}
	}()

	<-ctx.Done()
	slog.Info("shutting down smoker central")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("http shutdown failed", "err", err)
	}
}

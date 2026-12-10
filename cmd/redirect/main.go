// Command redirect runs the public redirect service.
//
// Usage:
//
//	redirect              start the HTTP server
//	redirect healthcheck  probe the local health endpoint (container healthcheck)
//	redirect version      print the version and exit
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/url-shortener-team/url-shortener-redirect/internal/config"
	"github.com/url-shortener-team/url-shortener-redirect/internal/events"
	"github.com/url-shortener-team/url-shortener-redirect/internal/httpapi"
	"github.com/url-shortener-team/url-shortener-redirect/internal/linkclient"
	"github.com/url-shortener-team/url-shortener-redirect/internal/logging"
	"github.com/url-shortener-team/url-shortener-redirect/internal/metrics"
	"github.com/url-shortener-team/url-shortener-redirect/internal/ratelimit"
)

// Set at build time with -ldflags "-X main.version=... -X main.revision=..."
// (see Dockerfile); local builds report "dev".
var (
	version  = "dev"
	revision = "unknown"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) > 0 && args[0] == "version" {
		fmt.Printf("redirect %s (%s)\n", version, revision)
		return 0
	}

	cfg, err := config.Load(os.LookupEnv)
	if err != nil {
		logging.New(os.Stderr, slog.LevelInfo).Error("invalid configuration", slog.String("error", err.Error()))
		return 2
	}

	if len(args) > 0 {
		switch args[0] {
		case "healthcheck":
			return healthcheck(cfg.HTTPAddr)
		default:
			fmt.Fprintf(os.Stderr, "unknown command %q\n", args[0])
			return 2
		}
	}

	logger := logging.New(os.Stdout, cfg.LogLevel)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.HTTPAddr)
	if err != nil {
		logger.Error("listen failed", slog.String("addr", cfg.HTTPAddr), slog.String("error", err.Error()))
		return 1
	}

	rdb := ratelimit.NewRedisClient(cfg.Redis, logger)
	defer func() { _ = rdb.Close() }()
	limiter := ratelimit.New(rdb, cfg.Unlock)
	// Redis is not critical for redirects: unlock works without limiting
	// while it is down, so a failed ping is only a warning.
	pingCtx, cancelPing := context.WithTimeout(ctx, 2*time.Second)
	if err := limiter.Ping(pingCtx); err != nil {
		logger.Warn("redis unavailable at startup, unlock attempts are not limited until it recovers",
			slog.String("redis_addr", cfg.Redis.Addr), slog.String("error", err.Error()))
	}
	cancelPing()

	// RabbitMQ is not critical either: the publisher connects in the
	// background and redirects work while it is down (events are lost).
	// Close runs after Serve, which waits for in-flight handlers and so for
	// their publishes.
	m := metrics.New()
	m.SetBuildInfo(version, revision)
	publisher := events.NewPublisher(cfg.RabbitMQ, logger, events.WithUnroutableHook(m.VisitEventUnroutable))
	m.TrackUp(metrics.DependencyRabbitMQ, func() bool { return publisher.Ready() == nil })
	defer func() {
		if err := publisher.Close(); err != nil {
			logger.Warn("rabbitmq publisher close failed", slog.String("error", err.Error()))
		}
	}()

	handler := httpapi.NewHandler(logger, httpapi.Deps{
		Link:    linkclient.New(cfg.Link),
		Limiter: limiter,
		Events:  publisher,
		Metrics: m,
		Readiness: []httpapi.ReadinessCheck{
			{Name: "redis", Check: limiter.Ping},
			{Name: "rabbitmq", Check: func(context.Context) error { return publisher.Ready() }},
		},
		TrustedProxies: cfg.TrustedProxies,
	})
	srv := httpapi.NewServer(cfg.HTTPAddr, handler, logger)
	logger.Info("server started",
		slog.String("version", version),
		slog.String("revision", revision),
		slog.String("addr", ln.Addr().String()),
		slog.String("link_service_url", cfg.Link.BaseURL),
		slog.String("link_service_timeout", cfg.Link.Timeout.String()),
		slog.String("redis_addr", cfg.Redis.Addr),
		slog.String("rabbitmq_addr", cfg.RabbitMQ.Addr),
		slog.String("rabbitmq_publish_timeout", cfg.RabbitMQ.PublishTimeout.String()),
		slog.Int("unlock_max_attempts", cfg.Unlock.MaxAttempts),
		slog.String("unlock_window", cfg.Unlock.Window.String()),
		slog.String("unlock_block", cfg.Unlock.Block.String()),
		slog.Int("trusted_proxies", len(cfg.TrustedProxies)),
	)
	if err := httpapi.Serve(ctx, srv, ln, cfg.ShutdownTimeout); err != nil {
		logger.Error("server stopped with error", slog.String("error", err.Error()))
		return 1
	}
	logger.Info("server stopped")
	return 0
}

func healthcheck(addr string) int {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := httpapi.CheckHealth(ctx, addr); err != nil {
		fmt.Fprintln(os.Stderr, "unhealthy:", err)
		return 1
	}
	return 0
}

// Command shipping-service runs the fulfilment bounded context: the OrderConfirmed consumer,
// the carrier webhook, the fake carrier simulator, health and metrics, with graceful
// shutdown on SIGINT/SIGTERM.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/twmb/franz-go/pkg/sr"

	"github.com/commerceflow/commerceflow/services/shipping-service/internal/application"
	"github.com/commerceflow/commerceflow/services/shipping-service/internal/infrastructure/carrier"
	"github.com/commerceflow/commerceflow/services/shipping-service/internal/infrastructure/config"
	"github.com/commerceflow/commerceflow/services/shipping-service/internal/infrastructure/kafka"
	"github.com/commerceflow/commerceflow/services/shipping-service/internal/infrastructure/logging"
	"github.com/commerceflow/commerceflow/services/shipping-service/internal/infrastructure/postgres"
	"github.com/commerceflow/commerceflow/services/shipping-service/internal/infrastructure/telemetry"
	transporthttp "github.com/commerceflow/commerceflow/services/shipping-service/internal/transport/http"
)

const serviceName = "shipping-service"

func main() {
	if err := run(); err != nil {
		slog.Error("service stopped with error", "err", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load(os.Getenv, ":8087")
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	log := logging.New(os.Stdout, cfg.LogLevel, serviceName)
	slog.SetDefault(log)

	flushTraces, err := telemetry.Setup(ctx, serviceName)
	if err != nil {
		return fmt.Errorf("telemetry: %w", err)
	}

	pool, err := postgres.NewPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("create database pool: %w", err)
	}
	defer pool.Close()

	registry := prometheus.NewRegistry()
	registry.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	metrics := kafka.NewMetrics(registry)

	srClient, err := sr.NewClient(sr.URLs(cfg.SchemaRegistryURL))
	if err != nil {
		return fmt.Errorf("schema registry client: %w", err)
	}
	encoder, err := kafka.NewEncoder(cfg.ContractsDir, kafka.Published, kafka.RegistryIDs{Client: srClient})
	if err != nil {
		return fmt.Errorf("load contracts from %s: %w", cfg.ContractsDir, err)
	}
	warmCtx, warmCancel := context.WithTimeout(ctx, 5*time.Second)
	if err := encoder.Warm(warmCtx); err != nil {
		log.Warn("schema ids not resolved at startup; will retry on first use", "err", err)
	}
	warmCancel()

	store := postgres.NewStore(pool, encoder, time.Now)
	fake := carrier.Fake{} // config.Load accepted only CARRIER=fake, and only in a local or test environment
	shipping := application.New(store, fake, time.Now)

	consumer, err := kafka.NewConsumer(kafka.Config{Brokers: cfg.KafkaBrokers, ShutdownGrace: cfg.ShutdownTimeout / 2},
		kafka.OrderRoutes(kafka.NewDecoder(srClient), shipping), metrics, log)
	if err != nil {
		return err
	}

	srv := &http.Server{
		Addr: cfg.HTTPAddr,
		Handler: transporthttp.NewRouter(pool, transporthttp.Options{
			ConsumerHealthy: consumer.Healthy,
			Metrics:         promhttp.HandlerFor(registry, promhttp.HandlerOpts{}),
			Tracker:         shipping,
			WebhookSecret:   cfg.WebhookSecret,
			WebhookMetrics:  transporthttp.NewWebhookMetrics(registry),
		}),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}

	serveErr := make(chan error, 1)
	go func() {
		log.InfoContext(ctx, "http server listening", "addr", cfg.HTTPAddr, "carrier_webhook", cfg.WebhookSecret != "")
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
		close(serveErr)
	}()

	consumerDone := make(chan error, 1)
	go func() {
		log.InfoContext(ctx, "consumer started", "topic", kafka.OrderTopic, "group", kafka.Group)
		consumerDone <- consumer.Run(ctx)
	}()

	// The simulator is off unless a step is configured. It ends with ctx.
	simulatorDone := make(chan struct{})
	go func() {
		defer close(simulatorDone)
		if cfg.FakeCarrierStep > 0 {
			log.InfoContext(ctx, "fake carrier simulator started", "step", cfg.FakeCarrierStep)
			fake.Simulate(ctx, cfg.FakeCarrierStep, store, shipping)
		}
	}()

	var consumerErr error
	consumerExited := false
	select {
	case <-ctx.Done():
		log.Info("shutdown signal received")
	case err := <-serveErr:
		if err != nil {
			stop()
			<-consumerDone
			<-simulatorDone
			return fmt.Errorf("http server: %w", err)
		}
	case consumerErr = <-consumerDone:
		consumerExited = true
		stop()
		log.Warn("consumer stopped")
	}

	// Order: stop consuming (finishes the in-flight record, commits offsets), then HTTP,
	// then flush traces. The pool closes last, by the deferred Close.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if !consumerExited {
		select {
		case consumerErr = <-consumerDone:
		case <-shutdownCtx.Done():
			log.Warn("consumer did not stop in time")
		}
	}
	select {
	case <-simulatorDone:
	case <-shutdownCtx.Done():
		log.Warn("simulator did not stop in time")
	}
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	if err := flushTraces(shutdownCtx); err != nil {
		log.Warn("trace flush failed", "err", err)
	}
	if consumerErr != nil {
		return fmt.Errorf("consumer: %w", consumerErr)
	}
	log.Info("stopped")
	return nil
}

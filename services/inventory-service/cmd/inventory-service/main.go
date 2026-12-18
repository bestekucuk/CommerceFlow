// Command inventory-service runs the inventory bounded context: the Kafka consumer
// (ProductCreated, saga commands, OrderConfirmed), the stock HTTP API, health and metrics,
// with graceful shutdown on SIGINT/SIGTERM.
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

	"github.com/commerceflow/commerceflow/services/inventory-service/internal/application"
	"github.com/commerceflow/commerceflow/services/inventory-service/internal/infrastructure/auth"
	"github.com/commerceflow/commerceflow/services/inventory-service/internal/infrastructure/config"
	"github.com/commerceflow/commerceflow/services/inventory-service/internal/infrastructure/kafka"
	"github.com/commerceflow/commerceflow/services/inventory-service/internal/infrastructure/logging"
	"github.com/commerceflow/commerceflow/services/inventory-service/internal/infrastructure/postgres"
	"github.com/commerceflow/commerceflow/services/inventory-service/internal/infrastructure/telemetry"
	transporthttp "github.com/commerceflow/commerceflow/services/inventory-service/internal/transport/http"
)

const serviceName = "inventory-service"

func main() {
	if err := run(); err != nil {
		slog.Error("service stopped with error", "err", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load(os.Getenv, ":8083")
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
	store := postgres.NewStore(pool)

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
	store.WithOutbox(encoder, time.Now)
	reservations := application.NewReservations(store, time.Now, cfg.ReservationTTL)

	decoder := kafka.NewDecoder(srClient)
	routes := kafka.ReservationRoutes(decoder, reservations)
	routes["ProductCreated"] = kafka.ProductCreatedRoute(decoder, application.NewRegisterProduct(store))
	consumer, err := kafka.NewConsumer(kafka.Config{
		Brokers:       cfg.KafkaBrokers,
		Topics:        []string{kafka.Topic, kafka.CommandsTopic, kafka.OrderTopic},
		ShutdownGrace: cfg.ShutdownTimeout / 2,
	}, routes, metrics, log)
	if err != nil {
		return err
	}

	verifier, err := auth.NewVerifier(ctx, cfg.JWKSURL, cfg.OIDCIssuer)
	if err != nil {
		return fmt.Errorf("token verifier: %w", err)
	}

	srv := &http.Server{
		Addr: cfg.HTTPAddr,
		Handler: transporthttp.NewRouter(pool, transporthttp.Options{
			Stock:           store,
			List:            store,
			Admin:           reservations,
			Auth:            verifier,
			ConsumerHealthy: consumer.Healthy,
			Metrics:         promhttp.HandlerFor(registry, promhttp.HandlerOpts{}),
		}),
		ReadHeaderTimeout: 5 * time.Second,
	}

	serveErr := make(chan error, 1)
	go func() {
		log.InfoContext(ctx, "http server listening", "addr", cfg.HTTPAddr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
		close(serveErr)
	}()

	// Expiry: release reservations the saga never confirmed or released.
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				n, err := reservations.ExpireDue(ctx, 100)
				if err != nil {
					log.WarnContext(ctx, "reservation expiry failed", "err", err)
				} else if n > 0 {
					log.WarnContext(ctx, "reservations expired", "count", n)
				}
			}
		}
	}()

	consumerDone := make(chan error, 1)
	go func() {
		log.InfoContext(ctx, "consumer started", "topics", []string{kafka.Topic, kafka.CommandsTopic, kafka.OrderTopic}, "group", kafka.Group)
		consumerDone <- consumer.Run(ctx)
	}()

	select {
	case <-ctx.Done():
		log.Info("shutdown signal received")
	case err := <-serveErr:
		if err != nil {
			stop()
			<-consumerDone
			return fmt.Errorf("http server: %w", err)
		}
	case err := <-consumerDone:
		stop()
		if err != nil {
			return fmt.Errorf("consumer: %w", err)
		}
	}

	// Order: stop consuming (finishes the in-flight record, commits offsets), then HTTP,
	// then flush traces.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	select {
	case <-consumerDone:
	case <-shutdownCtx.Done():
		log.Warn("consumer did not stop in time")
	}
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	if err := flushTraces(shutdownCtx); err != nil {
		log.Warn("trace flush failed", "err", err)
	}
	log.Info("stopped")
	return nil
}

// Command notification-service consumes order lifecycle events and sends e-mail about them,
// with health and metrics endpoints and graceful shutdown on SIGINT/SIGTERM.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/twmb/franz-go/pkg/sr"

	"github.com/commerceflow/commerceflow/services/notification-service/internal/application"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/infrastructure/config"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/infrastructure/kafka"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/infrastructure/logging"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/infrastructure/metrics"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/infrastructure/postgres"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/infrastructure/smtp"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/infrastructure/telemetry"
	transporthttp "github.com/commerceflow/commerceflow/services/notification-service/internal/transport/http"
)

const serviceName = "notification-service"

func main() {
	if err := run(); err != nil {
		slog.Error("service stopped with error", "err", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load(os.Getenv, ":8088")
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

	srClient, err := sr.NewClient(sr.URLs(cfg.SchemaRegistryURL))
	if err != nil {
		return fmt.Errorf("schema registry client: %w", err)
	}
	store := postgres.NewStore(pool)
	mailer, err := smtp.NewMailer(smtp.Config{Addr: cfg.SMTPAddr, From: cfg.SMTPFrom, Plaintext: cfg.SMTPPlaintext})
	if err != nil {
		return err
	}
	if cfg.SMTPPlaintext {
		log.Warn("SMTP without TLS: mails and addresses cross the network in clear text (local or test only)")
	}
	// A shutdown cancels a claim; a mail already claimed needs at most the send and record
	// limits, together at most 95% of the shutdown deadline.
	sender := application.NewSender(store, mailer, metrics.NewDelivery(registry), log, application.SenderConfig{
		SendTimeout:   min(15*time.Second, cfg.ShutdownTimeout*3/4),
		RecordTimeout: min(5*time.Second, cfg.ShutdownTimeout/5),
	})
	topics := kafka.DefaultTopics()
	consumer, err := kafka.NewConsumer(kafka.Config{Brokers: cfg.KafkaBrokers, CustomerTopic: topics.Customer,
		ShutdownGrace: cfg.ShutdownTimeout / 2},
		kafka.NotificationRoutes(topics, kafka.NewDecoder(srClient), application.NewIngest(store, time.Now)),
		kafka.NewMetrics(registry), log)
	if err != nil {
		return err
	}

	srv := &http.Server{
		Addr: cfg.HTTPAddr,
		Handler: transporthttp.NewRouter(pool, transporthttp.Options{
			ConsumerHealthy: consumer.Healthy,
			Metrics:         promhttp.HandlerFor(registry, promhttp.HandlerOpts{}),
		}),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}

	serveErr := make(chan error, 1)
	go func() {
		log.InfoContext(ctx, "http server listening", "addr", cfg.HTTPAddr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
			stop()
		}
		close(serveErr)
	}()

	var workers sync.WaitGroup
	var consumerErr error
	workers.Go(func() {
		defer stop() // the consumer ending for any reason ends the process
		log.InfoContext(ctx, "consumer started", "topics", topics.List(), "group", kafka.Group)
		consumerErr = consumer.Run(ctx)
	})
	workers.Go(func() { sender.Run(ctx) })
	workers.Go(func() { sender.Housekeep(ctx) })

	<-ctx.Done()
	log.Info("shutting down")

	// Order: stop consuming and claiming (the record and the mail in flight are finished and
	// recorded), then HTTP, then flush traces. The pool closes last, by the deferred Close.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	done := make(chan struct{})
	go func() {
		workers.Wait()
		close(done)
	}()
	var errs []error
	select {
	case <-done:
		if consumerErr != nil {
			errs = append(errs, fmt.Errorf("consumer: %w", consumerErr))
		}
	case <-shutdownCtx.Done():
		log.Warn("consumer or sender did not stop in time")
	}
	if err := srv.Shutdown(shutdownCtx); err != nil {
		errs = append(errs, fmt.Errorf("graceful shutdown: %w", err))
	}
	if err := <-serveErr; err != nil {
		errs = append(errs, fmt.Errorf("http server: %w", err))
	}
	if err := flushTraces(shutdownCtx); err != nil {
		log.Warn("trace flush failed", "err", err)
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	log.Info("stopped")
	return nil
}

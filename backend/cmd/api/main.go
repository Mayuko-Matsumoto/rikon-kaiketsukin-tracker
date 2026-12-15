package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/config"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/db"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/line"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/repository"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/router"
	"github.com/Mayuko-Matsumoto/rikon-kaiketsukin-tracker/backend/internal/service"
)

const (
	readHeaderTimeout = 5 * time.Second
	readTimeout       = 10 * time.Second
	writeTimeout      = 30 * time.Second
	idleTimeout       = 60 * time.Second
	shutdownTimeout   = 10 * time.Second
)

func main() {
	if err := run(); err != nil {
		log.Fatalf("server exited with error: %v", err)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := db.NewPool(ctx, cfg.DatabaseURL, cfg.DBMaxConns)
	if err != nil {
		return err
	}
	defer pool.Close()

	contractRepo := repository.NewPostgresContractRepository(pool)
	paymentRepo := repository.NewPostgresPaymentRepository(pool)
	notifyRepo := repository.NewPostgresNotificationRepository(pool)
	summarySvc := service.NewSummaryService(contractRepo, nil)
	paymentSvc := service.NewPaymentService(paymentRepo, nil)

	var lineClient line.Client
	if cfg.LineChannelAccessToken != "" {
		lineClient = line.NewHTTPClient(cfg.LineAPIBaseURL, cfg.LineChannelAccessToken, nil)
	}
	notifySvc := service.NewNotifyService(notifyRepo, lineClient, nil)

	engine, err := router.New(router.Dependencies{
		Pinger:         pool,
		SummaryService: summarySvc,
		PaymentService: paymentSvc,
		NotifyService:  notifySvc,
		BatchSecret:    cfg.BatchSecret,
	})
	if err != nil {
		return err
	}

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           engine,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("API server listening on :%s (db_max_conns=%d)", cfg.Port, cfg.DBMaxConns)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		log.Println("shutdown signal received; starting graceful shutdown...")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			return err
		}
		log.Println("server stopped cleanly")
		return nil
	}
}

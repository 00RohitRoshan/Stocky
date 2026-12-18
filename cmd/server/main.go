package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/stocky/assignment/internal/config"
	"github.com/stocky/assignment/internal/db"
	"github.com/stocky/assignment/internal/handler"
	"github.com/stocky/assignment/internal/logger"
	"github.com/stocky/assignment/internal/repository"
	"github.com/stocky/assignment/internal/service"
	"github.com/stocky/assignment/internal/worker"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		panic(err)
	}

	log := logger.New(cfg.LogLevel)
	log.WithField("port", cfg.Port).Info("Starting Stocky backend server")

	conn, err := db.Connect(cfg.DSN(), log)
	if err != nil {
		log.WithError(err).Fatal("Database connection failed")
	}
	defer func() { _ = conn.Close() }()

	migCtx, migCancel := context.WithTimeout(context.Background(), 15*time.Second)
	if err := db.RunMigrations(migCtx, conn, log); err != nil {
		migCancel()
		log.WithError(err).Fatal("Database migration failed")
	}
	migCancel()

	// Repositories
	priceRepo := repository.NewPriceRepository(conn)
	rewardRepo := repository.NewRewardRepository(conn)
	corpRepo := repository.NewCorporateActionRepository(conn)

	// Services
	priceFeed := service.NewMockNSEPriceFeed(cfg.PriceAPIFailureRate)
	priceService := service.NewPriceService(priceRepo, priceFeed, log)
	rewardService := service.NewRewardService(rewardRepo, log)
	portfolioService := service.NewPortfolioService(
		rewardRepo,
		priceRepo,
		cfg.Timezone,
		cfg.TimezoneName,
		time.Duration(cfg.PriceStaleThresholdMinutes)*time.Minute,
	)
	corpService := service.NewCorporateActionService(corpRepo, log)

	// Start hourly price updater background worker
	workerCtx, workerCancel := context.WithCancel(context.Background())
	defer workerCancel()
	priceWorker := worker.NewPriceUpdater(priceService, time.Duration(cfg.PriceUpdateIntervalMinutes)*time.Minute, log)
	go priceWorker.Start(workerCtx)

	// HTTP Handlers & Router
	rewardHandler := handler.NewRewardHandler(rewardService, log)
	portfolioHandler := handler.NewPortfolioHandler(portfolioService, log)
	adminHandler := handler.NewAdminHandler(conn, priceService, corpService, rewardService, log)
	router := handler.NewRouter(cfg.GinMode, log, rewardHandler, portfolioHandler, adminHandler)

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.WithError(err).Fatal("HTTP server failed")
		}
	}()

	// Graceful shutdown on SIGINT / SIGTERM
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	log.Info("Shutdown signal received, draining server...")

	workerCancel()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.WithError(err).Error("Forced HTTP server shutdown")
	}
	log.Info("Stocky server exited cleanly")
}

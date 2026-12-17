package worker

import (
	"context"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/stocky/assignment/internal/service"
)

// PriceUpdater periodically triggers hourly stock price refreshes.
type PriceUpdater struct {
	priceService *service.PriceService
	interval     time.Duration
	log          *logrus.Logger
}

// NewPriceUpdater creates a PriceUpdater with the specified polling interval.
func NewPriceUpdater(priceService *service.PriceService, interval time.Duration, log *logrus.Logger) *PriceUpdater {
	return &PriceUpdater{
		priceService: priceService,
		interval:     interval,
		log:          log,
	}
}

// Start runs the periodic price refresh loop until ctx is canceled.
func (w *PriceUpdater) Start(ctx context.Context) {
	w.log.WithField("interval", w.interval.String()).Info("Starting hourly stock price updater worker")

	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			w.log.Info("Stopping stock price updater worker")
			return
		case <-ticker.C:
			runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			if _, _, err := w.priceService.RefreshAllPrices(runCtx); err != nil {
				w.log.WithError(err).Error("Scheduled price refresh failed")
			}
			cancel()
		}
	}
}

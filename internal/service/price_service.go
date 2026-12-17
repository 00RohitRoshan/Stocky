package service

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"time"

	"github.com/shopspring/decimal"
	"github.com/sirupsen/logrus"
	"github.com/stocky/assignment/internal/models"
	"github.com/stocky/assignment/internal/repository"
)

// PriceFeedProvider fetches the latest INR price for a stock symbol.
type PriceFeedProvider interface {
	FetchPrice(ctx context.Context, symbol string, lastKnownPrice decimal.Decimal) (decimal.Decimal, error)
}

// MockNSEPriceFeed simulates an external NSE/BSE price feed with bounded random-walk fluctuations
// and configurable failure simulation for testing stale-price fallback behavior.
type MockNSEPriceFeed struct {
	failureRate float64
}

// NewMockNSEPriceFeed creates a MockNSEPriceFeed.
func NewMockNSEPriceFeed(failureRate float64) *MockNSEPriceFeed {
	return &MockNSEPriceFeed{failureRate: failureRate}
}

// FetchPrice returns a simulated random price within ±3.0% of lastKnownPrice.
func (m *MockNSEPriceFeed) FetchPrice(ctx context.Context, symbol string, lastKnownPrice decimal.Decimal) (decimal.Decimal, error) {
	if err := ctx.Err(); err != nil {
		return decimal.Zero, err
	}

	if m.failureRate > 0 && cryptoRandFloat() < m.failureRate {
		return decimal.Zero, fmt.Errorf("upstream NSE/BSE feed timeout for %s", symbol)
	}

	base := lastKnownPrice
	if !base.IsPositive() {
		base = decimal.NewFromInt(1000)
	}

	// Random factor in [-0.03, +0.03]
	deltaRatio := (cryptoRandFloat()*2.0 - 1.0) * 0.03
	multiplier := decimal.NewFromFloat(1.0 + deltaRatio)
	newPrice := base.Mul(multiplier).Round(4)
	if !newPrice.IsPositive() {
		newPrice = decimal.RequireFromString("1.0000")
	}
	return newPrice, nil
}

func cryptoRandFloat() float64 {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0.5
	}
	v := binary.LittleEndian.Uint64(b[:])
	// Map uint64 to [0, 1)
	return float64(v>>11) / float64(uint64(1)<<53)
}

// PriceService orchestrates hourly stock price updates with retries and stale-data fallback.
type PriceService struct {
	priceRepo *repository.PriceRepository
	feed      PriceFeedProvider
	log       *logrus.Logger
}

// NewPriceService creates a PriceService.
func NewPriceService(priceRepo *repository.PriceRepository, feed PriceFeedProvider, log *logrus.Logger) *PriceService {
	return &PriceService{
		priceRepo: priceRepo,
		feed:      feed,
		log:       log,
	}
}

// RefreshAllPrices fetches latest prices for all active stocks with retries and stale fallback.
func (s *PriceService) RefreshAllPrices(ctx context.Context) (updated int, fallbacks int, err error) {
	stocks, err := s.priceRepo.ListActiveStocks(ctx)
	if err != nil {
		return 0, 0, err
	}

	now := time.Now().UTC()
	for _, stock := range stocks {
		price, fetchErr := s.fetchWithRetry(ctx, stock.Symbol, stock.LastPriceINR, 3)
		if fetchErr != nil {
			s.log.WithError(fetchErr).WithField("symbol", stock.Symbol).Warn("Price API failed after retries; recording stale fallback")
			if recErr := s.priceRepo.RecordStockPrice(ctx, stock.Symbol, stock.LastPriceINR, "STALE_FALLBACK", true, now); recErr != nil {
				s.log.WithError(recErr).WithField("symbol", stock.Symbol).Error("Failed to record stale fallback price")
			}
			fallbacks++
			continue
		}

		if recErr := s.priceRepo.RecordStockPrice(ctx, stock.Symbol, price, "MOCK_NSE_FEED", false, now); recErr != nil {
			s.log.WithError(recErr).WithField("symbol", stock.Symbol).Error("Failed to persist refreshed stock price")
			continue
		}
		updated++
	}

	s.log.WithFields(logrus.Fields{
		"updated_count":  updated,
		"fallback_count": fallbacks,
	}).Info("Hourly stock price refresh completed")

	return updated, fallbacks, nil
}

func (s *PriceService) fetchWithRetry(ctx context.Context, symbol string, lastPrice decimal.Decimal, maxAttempts int) (decimal.Decimal, error) {
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		price, err := s.feed.FetchPrice(ctx, symbol, lastPrice)
		if err == nil {
			return price, nil
		}
		lastErr = err
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return decimal.Zero, err
		}
		backoff := time.Duration(attempt*100) * time.Millisecond
		select {
		case <-ctx.Done():
			return decimal.Zero, ctx.Err()
		case <-time.After(backoff):
		}
	}
	return decimal.Zero, lastErr
}

// ListAllStocks returns all stocks with their latest prices and statuses.
func (s *PriceService) ListAllStocks(ctx context.Context) ([]models.Stock, error) {
	return s.priceRepo.ListAllStocks(ctx)
}

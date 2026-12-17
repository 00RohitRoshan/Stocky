package service

import (
	"context"
	"sort"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stocky/assignment/internal/models"
	"github.com/stocky/assignment/internal/repository"
)

// PortfolioService provides user-facing reward, historical INR, stats, and portfolio read models.
type PortfolioService struct {
	rewardRepo     *repository.RewardRepository
	priceRepo      *repository.PriceRepository
	timezone       *time.Location
	timezoneName   string
	staleThreshold time.Duration
}

// NewPortfolioService creates a PortfolioService.
func NewPortfolioService(
	rewardRepo *repository.RewardRepository,
	priceRepo *repository.PriceRepository,
	timezone *time.Location,
	timezoneName string,
	staleThreshold time.Duration,
) *PortfolioService {
	return &PortfolioService{
		rewardRepo:     rewardRepo,
		priceRepo:      priceRepo,
		timezone:       timezone,
		timezoneName:   timezoneName,
		staleThreshold: staleThreshold,
	}
}

// GetTodayStocks returns all stock rewards for userID granted today in the configured timezone.
func (s *PortfolioService) GetTodayStocks(ctx context.Context, userID string) (*models.TodayStocksResponse, error) {
	now := time.Now().In(s.timezone)
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, s.timezone)
	tomorrowStart := todayStart.AddDate(0, 0, 1)

	rewards, err := s.rewardRepo.GetTodayRewards(ctx, userID, todayStart, tomorrowStart)
	if err != nil {
		return nil, err
	}

	return &models.TodayStocksResponse{
		UserID:            userID,
		Date:              todayStart.Format("2006-01-02"),
		Timezone:          s.timezoneName,
		TotalRewardsCount: len(rewards),
		Rewards:           rewards,
	}, nil
}

// GetHistoricalINR returns the INR valuation of the user's stock rewards for all past days up to yesterday.
func (s *PortfolioService) GetHistoricalINR(ctx context.Context, userID string) (*models.HistoricalINRResponse, error) {
	now := time.Now().In(s.timezone)
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, s.timezone)

	events, err := s.rewardRepo.GetRewardsBefore(ctx, userID, todayStart)
	if err != nil {
		return nil, err
	}

	// Group net quantities by local date (YYYY-MM-DD) and symbol
	type dayKey = string
	dailyByDate := make(map[dayKey]map[string]decimal.Decimal)
	datesSet := make(map[dayKey]struct{})

	for _, ev := range events {
		netQty := ev.NetQuantity()
		if !netQty.IsPositive() {
			continue
		}
		dKey := ev.RewardedAt.In(s.timezone).Format("2006-01-02")
		if _, ok := dailyByDate[dKey]; !ok {
			dailyByDate[dKey] = make(map[string]decimal.Decimal)
		}
		dailyByDate[dKey][ev.StockSymbol] = dailyByDate[dKey][ev.StockSymbol].Add(netQty).Round(6)
		datesSet[dKey] = struct{}{}
	}

	sortedDates := make([]string, 0, len(datesSet))
	for d := range datesSet {
		sortedDates = append(sortedDates, d)
	}
	sort.Strings(sortedDates)

	// Cache (symbol|date) -> closing price to minimize DB round-trips
	priceCache := make(map[string]decimal.Decimal)
	getClosingPrice := func(symbol string, dayStr string, dayEnd time.Time) (decimal.Decimal, error) {
		cacheKey := symbol + "|" + dayStr
		if p, ok := priceCache[cacheKey]; ok {
			return p, nil
		}
		p, err := s.priceRepo.GetClosingPriceAsOf(ctx, symbol, dayEnd)
		if err != nil {
			return decimal.Zero, err
		}
		priceCache[cacheKey] = p
		return p, nil
	}

	cumulativeHoldings := make(map[string]decimal.Decimal)
	days := make([]models.HistoricalDayINR, 0, len(sortedDates))
	totalHistoricalINR := decimal.Zero

	for _, dayStr := range sortedDates {
		parsedDate, err := time.ParseInLocation("2006-01-02", dayStr, s.timezone)
		if err != nil {
			return nil, err
		}
		dayEnd := parsedDate.AddDate(0, 0, 1).Add(-time.Nanosecond)

		symbolMap := dailyByDate[dayStr]
		symbols := make([]string, 0, len(symbolMap))
		for sym := range symbolMap {
			symbols = append(symbols, sym)
		}
		sort.Strings(symbols)

		dailyINR := decimal.Zero
		dailyItems := make([]models.HistoricalRewardSymbolItem, 0, len(symbols))

		for _, sym := range symbols {
			qty := symbolMap[sym]
			cumulativeHoldings[sym] = cumulativeHoldings[sym].Add(qty).Round(6)

			closingPrice, err := getClosingPrice(sym, dayStr, dayEnd)
			if err != nil {
				return nil, err
			}
			val := qty.Mul(closingPrice).Round(4)
			dailyINR = dailyINR.Add(val).Round(4)

			dailyItems = append(dailyItems, models.HistoricalRewardSymbolItem{
				StockSymbol:       sym,
				NetQuantity:       qty,
				ValuationPriceINR: closingPrice,
				INRValue:          val,
			})
		}

		// Cumulative portfolio INR value as of end of this historical day
		cumINR := decimal.Zero
		for sym, cumQty := range cumulativeHoldings {
			if !cumQty.IsPositive() {
				continue
			}
			closingPrice, err := getClosingPrice(sym, dayStr, dayEnd)
			if err != nil {
				return nil, err
			}
			cumINR = cumINR.Add(cumQty.Mul(closingPrice)).Round(4)
		}

		totalHistoricalINR = totalHistoricalINR.Add(dailyINR).Round(4)
		days = append(days, models.HistoricalDayINR{
			Date:                        dayStr,
			DailyRewardINRValue:         dailyINR,
			CumulativePortfolioINRValue: cumINR,
			DailyRewards:                dailyItems,
		})
	}

	return &models.HistoricalINRResponse{
		UserID:                   userID,
		Timezone:                 s.timezoneName,
		TotalHistoricalRewardINR: totalHistoricalINR,
		Days:                     days,
	}, nil
}

// GetStats returns today's rewarded shares grouped by symbol and current portfolio INR valuation.
func (s *PortfolioService) GetStats(ctx context.Context, userID string) (*models.StatsResponse, error) {
	now := time.Now().In(s.timezone)
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, s.timezone)
	tomorrowStart := todayStart.AddDate(0, 0, 1)

	todayRewards, err := s.rewardRepo.GetTodayRewards(ctx, userID, todayStart, tomorrowStart)
	if err != nil {
		return nil, err
	}

	grouped := make(map[string]decimal.Decimal)
	for _, r := range todayRewards {
		if r.NetQuantity.IsPositive() {
			grouped[r.StockSymbol] = grouped[r.StockSymbol].Add(r.NetQuantity).Round(6)
		}
	}

	symbols := make([]string, 0, len(grouped))
	for sym := range grouped {
		symbols = append(symbols, sym)
	}
	sort.Strings(symbols)

	todayShares := make([]models.TodaySymbolShares, 0, len(symbols))
	for _, sym := range symbols {
		todayShares = append(todayShares, models.TodaySymbolShares{
			StockSymbol: sym,
			TotalShares: grouped[sym],
		})
	}

	holdings, err := s.priceRepo.GetUserHoldings(ctx, userID, s.staleThreshold)
	if err != nil {
		return nil, err
	}

	totalINR := decimal.Zero
	hasStale := false
	var latestPriceAt *time.Time
	for _, h := range holdings {
		totalINR = totalINR.Add(h.CurrentINRValue).Round(4)
		if h.IsStale {
			hasStale = true
		}
		if latestPriceAt == nil || h.PriceUpdatedAt.After(*latestPriceAt) {
			t := h.PriceUpdatedAt
			latestPriceAt = &t
		}
	}

	return &models.StatsResponse{
		UserID:                   userID,
		Date:                     todayStart.Format("2006-01-02"),
		Timezone:                 s.timezoneName,
		TodaySharesBySymbol:      todayShares,
		CurrentPortfolioINRValue: totalINR,
		HasStalePrices:           hasStale,
		LastPriceUpdatedAt:       latestPriceAt,
	}, nil
}

// GetPortfolio returns the user's current holdings per stock symbol with INR valuations.
func (s *PortfolioService) GetPortfolio(ctx context.Context, userID string) (*models.PortfolioResponse, error) {
	holdings, err := s.priceRepo.GetUserHoldings(ctx, userID, s.staleThreshold)
	if err != nil {
		return nil, err
	}

	totalINR := decimal.Zero
	hasStale := false
	for _, h := range holdings {
		totalINR = totalINR.Add(h.CurrentINRValue).Round(4)
		if h.IsStale {
			hasStale = true
		}
	}

	return &models.PortfolioResponse{
		UserID:         userID,
		TotalINRValue:  totalINR,
		HasStalePrices: hasStale,
		Holdings:       holdings,
	}, nil
}

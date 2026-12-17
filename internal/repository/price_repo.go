package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stocky/assignment/internal/models"
)

// PriceRepository handles persistence of stocks, hourly prices, and user holdings.
type PriceRepository struct {
	db *sql.DB
}

// NewPriceRepository creates a PriceRepository.
func NewPriceRepository(db *sql.DB) *PriceRepository {
	return &PriceRepository{db: db}
}

// GetStock returns a stock by symbol.
func (r *PriceRepository) GetStock(ctx context.Context, symbol string) (*models.Stock, error) {
	var s models.Stock
	var priceStr string
	var mergedInto sql.NullString

	err := r.db.QueryRowContext(ctx, `
		SELECT symbol, name, exchange, status, merged_into_symbol, last_price_inr::text, last_price_at, updated_at
		FROM stocks
		WHERE symbol = $1
	`, symbol).Scan(&s.Symbol, &s.Name, &s.Exchange, &s.Status, &mergedInto, &priceStr, &s.LastPriceAt, &s.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, models.ErrStockNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get stock %s: %w", symbol, err)
	}

	if mergedInto.Valid {
		s.MergedIntoSymbol = &mergedInto.String
	}
	price, err := decimal.NewFromString(priceStr)
	if err != nil {
		return nil, fmt.Errorf("invalid stock price decimal for %s: %w", symbol, err)
	}
	s.LastPriceINR = price
	return &s, nil
}

// ListActiveStocks returns all stocks with status ACTIVE.
func (r *PriceRepository) ListActiveStocks(ctx context.Context) ([]models.Stock, error) {
	return r.listStocksByQuery(ctx, `
		SELECT symbol, name, exchange, status, merged_into_symbol, last_price_inr::text, last_price_at, updated_at
		FROM stocks
		WHERE status = 'ACTIVE'
		ORDER BY symbol ASC
	`)
}

// ListAllStocks returns all stocks regardless of status.
func (r *PriceRepository) ListAllStocks(ctx context.Context) ([]models.Stock, error) {
	return r.listStocksByQuery(ctx, `
		SELECT symbol, name, exchange, status, merged_into_symbol, last_price_inr::text, last_price_at, updated_at
		FROM stocks
		ORDER BY symbol ASC
	`)
}

func (r *PriceRepository) listStocksByQuery(ctx context.Context, query string) ([]models.Stock, error) {
	rows, err := r.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("failed to query stocks: %w", err)
	}
	defer rows.Close()

	var stocks []models.Stock
	for rows.Next() {
		var s models.Stock
		var priceStr string
		var mergedInto sql.NullString
		if err := rows.Scan(&s.Symbol, &s.Name, &s.Exchange, &s.Status, &mergedInto, &priceStr, &s.LastPriceAt, &s.UpdatedAt); err != nil {
			return nil, fmt.Errorf("failed to scan stock row: %w", err)
		}
		if mergedInto.Valid {
			s.MergedIntoSymbol = &mergedInto.String
		}
		price, err := decimal.NewFromString(priceStr)
		if err != nil {
			return nil, fmt.Errorf("invalid price decimal: %w", err)
		}
		s.LastPriceINR = price
		stocks = append(stocks, s)
	}
	return stocks, rows.Err()
}

// RecordStockPrice inserts a new hourly tick into stock_prices and updates stocks.last_price_inr if non-fallback.
func (r *PriceRepository) RecordStockPrice(
	ctx context.Context,
	symbol string,
	price decimal.Decimal,
	source string,
	isStaleFallback bool,
	recordedAt time.Time,
) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to begin price tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	priceStr := price.StringFixed(4)
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO stock_prices (stock_symbol, price_inr, source, is_stale_fallback, recorded_at)
		VALUES ($1, $2, $3, $4, $5)
	`, symbol, priceStr, source, isStaleFallback, recordedAt); err != nil {
		return fmt.Errorf("failed to insert stock_price for %s: %w", symbol, err)
	}

	if !isStaleFallback {
		if _, err := tx.ExecContext(ctx, `
			UPDATE stocks
			SET last_price_inr = $1, last_price_at = $2, updated_at = NOW()
			WHERE symbol = $3
		`, priceStr, recordedAt, symbol); err != nil {
			return fmt.Errorf("failed to update stock last price for %s: %w", symbol, err)
		}
	}

	return tx.Commit()
}

// GetUserHoldings returns all non-zero holdings for a user joined with latest stock prices.
func (r *PriceRepository) GetUserHoldings(ctx context.Context, userID string, staleThreshold time.Duration) ([]models.UserHolding, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT
			uh.user_id,
			uh.stock_symbol,
			s.name,
			s.status,
			uh.quantity::text,
			s.last_price_inr::text,
			s.last_price_at
		FROM user_holdings uh
		JOIN stocks s ON s.symbol = uh.stock_symbol
		WHERE uh.user_id = $1 AND uh.quantity > 0
		ORDER BY uh.stock_symbol ASC
	`, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to query user holdings: %w", err)
	}
	defer rows.Close()

	now := time.Now()
	holdings := make([]models.UserHolding, 0)
	for rows.Next() {
		var h models.UserHolding
		var qtyStr, priceStr string
		if err := rows.Scan(
			&h.UserID,
			&h.StockSymbol,
			&h.StockName,
			&h.StockStatus,
			&qtyStr,
			&priceStr,
			&h.PriceUpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("failed to scan holding row: %w", err)
		}

		qty, err := decimal.NewFromString(qtyStr)
		if err != nil {
			return nil, fmt.Errorf("invalid holding quantity: %w", err)
		}
		price, err := decimal.NewFromString(priceStr)
		if err != nil {
			return nil, fmt.Errorf("invalid stock price: %w", err)
		}

		h.Quantity = qty.Round(6)
		h.CurrentPriceINR = price.Round(4)
		h.CurrentINRValue = h.Quantity.Mul(h.CurrentPriceINR).Round(4)
		h.IsStale = h.StockStatus == models.StockStatusDelisted || now.Sub(h.PriceUpdatedAt) > staleThreshold
		holdings = append(holdings, h)
	}
	return holdings, rows.Err()
}

// GetClosingPriceAsOf returns the latest recorded price for a stock on or before cutoff,
// falling back to the earliest available price or current stock price if none exists before cutoff.
func (r *PriceRepository) GetClosingPriceAsOf(ctx context.Context, symbol string, cutoff time.Time) (decimal.Decimal, error) {
	var priceStr string
	err := r.db.QueryRowContext(ctx, `
		SELECT price_inr::text
		FROM stock_prices
		WHERE stock_symbol = $1 AND recorded_at <= $2
		ORDER BY recorded_at DESC
		LIMIT 1
	`, symbol, cutoff).Scan(&priceStr)

	if errors.Is(err, sql.ErrNoRows) {
		// Fallback to earliest known price or stocks.last_price_inr
		err2 := r.db.QueryRowContext(ctx, `
			SELECT last_price_inr::text FROM stocks WHERE symbol = $1
		`, symbol).Scan(&priceStr)
		if err2 != nil {
			return decimal.Zero, fmt.Errorf("failed fallback price lookup for %s: %w", symbol, err2)
		}
	} else if err != nil {
		return decimal.Zero, fmt.Errorf("failed closing price lookup for %s: %w", symbol, err)
	}

	price, err := decimal.NewFromString(priceStr)
	if err != nil {
		return decimal.Zero, fmt.Errorf("invalid closing price decimal: %w", err)
	}
	return price.Round(4), nil
}

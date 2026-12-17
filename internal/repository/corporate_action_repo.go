package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/stocky/assignment/internal/models"
)

// CorporateActionRepository handles stock splits, mergers, and delistings atomically.
type CorporateActionRepository struct {
	db *sql.DB
}

// NewCorporateActionRepository creates a CorporateActionRepository.
func NewCorporateActionRepository(db *sql.DB) *CorporateActionRepository {
	return &CorporateActionRepository{db: db}
}

// ApplySplit scales all user holdings for symbol by ratio (> 0) and scales stock price by 1/ratio.
func (r *CorporateActionRepository) ApplySplit(
	ctx context.Context,
	symbol string,
	ratio decimal.Decimal,
	notes string,
) (*models.CorporateActionResponse, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var status, priceStr string
	err = tx.QueryRowContext(ctx, `
		SELECT status, last_price_inr::text FROM stocks WHERE symbol = $1 FOR UPDATE
	`, symbol).Scan(&status, &priceStr)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, models.ErrStockNotFound
	}
	if err != nil {
		return nil, err
	}
	if models.StockStatus(status) != models.StockStatusActive {
		return nil, models.ErrStockNotActive
	}

	var actionID uuid.UUID
	var executedAt time.Time
	err = tx.QueryRowContext(ctx, `
		INSERT INTO corporate_actions (action_type, source_symbol, ratio, notes)
		VALUES ('SPLIT', $1, $2, $3)
		RETURNING id, executed_at
	`, symbol, ratio.StringFixed(6), notes).Scan(&actionID, &executedAt)
	if err != nil {
		return nil, fmt.Errorf("failed to record split corporate action: %w", err)
	}

	// Adjust stock price by 1 / ratio
	oldPrice, _ := decimal.NewFromString(priceStr)
	newPrice := oldPrice.Div(ratio).Round(4)
	if !newPrice.IsPositive() {
		newPrice = decimal.NewFromFloat(0.0001)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE stocks SET last_price_inr = $1, last_price_at = NOW(), updated_at = NOW() WHERE symbol = $2
	`, newPrice.StringFixed(4), symbol); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO stock_prices (stock_symbol, price_inr, source, is_stale_fallback, recorded_at)
		VALUES ($1, $2, 'CORPORATE_ACTION_SPLIT', FALSE, NOW())
	`, symbol, newPrice.StringFixed(4)); err != nil {
		return nil, err
	}

	// Lock & adjust user holdings
	rows, err := tx.QueryContext(ctx, `
		SELECT user_id, quantity::text
		FROM user_holdings
		WHERE stock_symbol = $1 AND quantity > 0
		FOR UPDATE
	`, symbol)
	if err != nil {
		return nil, err
	}
	type holdingRow struct {
		userID string
		qty    decimal.Decimal
	}
	var holdings []holdingRow
	for rows.Next() {
		var u, qStr string
		if err := rows.Scan(&u, &qStr); err != nil {
			_ = rows.Close()
			return nil, err
		}
		q, _ := decimal.NewFromString(qStr)
		holdings = append(holdings, holdingRow{userID: u, qty: q})
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	var entries []models.LedgerEntryInput
	for _, h := range holdings {
		newQty := h.qty.Mul(ratio).Round(6)
		delta := newQty.Sub(h.qty)
		if delta.IsZero() {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE user_holdings SET quantity = $1, updated_at = NOW()
			WHERE user_id = $2 AND stock_symbol = $3
		`, newQty.StringFixed(6), h.userID, symbol); err != nil {
			return nil, err
		}

		userCopy := h.userID
		absDelta := delta.Abs()
		if delta.IsPositive() {
			entries = append(entries,
				models.LedgerEntryInput{
					AccountCode:   fmt.Sprintf("USER:HOLDING:%s:%s", h.userID, symbol),
					AccountName:   fmt.Sprintf("User %s Holding (%s)", h.userID, symbol),
					AccountType:   "ASSET",
					AssetCode:     symbol,
					OwnerType:     "USER",
					OwnerID:       &userCopy,
					EntryType:     "DEBIT",
					StockQuantity: &absDelta,
				},
				models.LedgerEntryInput{
					AccountCode:   fmt.Sprintf("EXCHANGE:CORPORATE_ACTION:%s", symbol),
					AccountName:   fmt.Sprintf("Corporate Action Pool (%s)", symbol),
					AccountType:   "EQUITY",
					AssetCode:     symbol,
					OwnerType:     "EXCHANGE",
					EntryType:     "CREDIT",
					StockQuantity: &absDelta,
				},
			)
		} else {
			entries = append(entries,
				models.LedgerEntryInput{
					AccountCode:   fmt.Sprintf("EXCHANGE:CORPORATE_ACTION:%s", symbol),
					AccountName:   fmt.Sprintf("Corporate Action Pool (%s)", symbol),
					AccountType:   "EQUITY",
					AssetCode:     symbol,
					OwnerType:     "EXCHANGE",
					EntryType:     "DEBIT",
					StockQuantity: &absDelta,
				},
				models.LedgerEntryInput{
					AccountCode:   fmt.Sprintf("USER:HOLDING:%s:%s", h.userID, symbol),
					AccountName:   fmt.Sprintf("User %s Holding (%s)", h.userID, symbol),
					AccountType:   "ASSET",
					AssetCode:     symbol,
					OwnerType:     "USER",
					OwnerID:       &userCopy,
					EntryType:     "CREDIT",
					StockQuantity: &absDelta,
				},
			)
		}
	}

	if len(entries) >= 2 {
		desc := fmt.Sprintf("Stock split %s at ratio %s", symbol, ratio.String())
		if _, err := postBalancedLedgerTransaction(ctx, tx, "STOCK_SPLIT", actionID, desc, entries); err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	return &models.CorporateActionResponse{
		ActionID:      actionID,
		ActionType:    "SPLIT",
		SourceSymbol:  symbol,
		Ratio:         &ratio,
		AffectedUsers: len(holdings),
		ExecutedAt:    executedAt,
	}, nil
}

// ApplyMerger converts all holdings of sourceSymbol into targetSymbol at ratio and marks sourceSymbol MERGED.
func (r *CorporateActionRepository) ApplyMerger(
	ctx context.Context,
	sourceSymbol, targetSymbol string,
	ratio decimal.Decimal,
	notes string,
) (*models.CorporateActionResponse, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var srcStatus, tgtStatus string
	err = tx.QueryRowContext(ctx, `SELECT status FROM stocks WHERE symbol = $1 FOR UPDATE`, sourceSymbol).Scan(&srcStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, models.ErrStockNotFound
	}
	if err != nil {
		return nil, err
	}
	if models.StockStatus(srcStatus) != models.StockStatusActive {
		return nil, models.ErrStockNotActive
	}

	err = tx.QueryRowContext(ctx, `SELECT status FROM stocks WHERE symbol = $1 FOR UPDATE`, targetSymbol).Scan(&tgtStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, models.ErrStockNotFound
	}
	if err != nil {
		return nil, err
	}
	if models.StockStatus(tgtStatus) != models.StockStatusActive {
		return nil, models.ErrStockNotActive
	}

	var actionID uuid.UUID
	var executedAt time.Time
	err = tx.QueryRowContext(ctx, `
		INSERT INTO corporate_actions (action_type, source_symbol, target_symbol, ratio, notes)
		VALUES ('MERGER', $1, $2, $3, $4)
		RETURNING id, executed_at
	`, sourceSymbol, targetSymbol, ratio.StringFixed(6), notes).Scan(&actionID, &executedAt)
	if err != nil {
		return nil, err
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE stocks
		SET status = 'MERGED', merged_into_symbol = $1, updated_at = NOW()
		WHERE symbol = $2
	`, targetSymbol, sourceSymbol); err != nil {
		return nil, err
	}

	rows, err := tx.QueryContext(ctx, `
		SELECT user_id, quantity::text
		FROM user_holdings
		WHERE stock_symbol = $1 AND quantity > 0
		FOR UPDATE
	`, sourceSymbol)
	if err != nil {
		return nil, err
	}
	type holdingRow struct {
		userID string
		qty    decimal.Decimal
	}
	var holdings []holdingRow
	for rows.Next() {
		var u, qStr string
		if err := rows.Scan(&u, &qStr); err != nil {
			_ = rows.Close()
			return nil, err
		}
		q, _ := decimal.NewFromString(qStr)
		holdings = append(holdings, holdingRow{userID: u, qty: q})
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	var entries []models.LedgerEntryInput
	for _, h := range holdings {
		convertedQty := h.qty.Mul(ratio).Round(6)
		if _, err := tx.ExecContext(ctx, `
			UPDATE user_holdings SET quantity = 0, updated_at = NOW()
			WHERE user_id = $1 AND stock_symbol = $2
		`, h.userID, sourceSymbol); err != nil {
			return nil, err
		}
		if convertedQty.IsPositive() {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO user_holdings (user_id, stock_symbol, quantity, updated_at)
				VALUES ($1, $2, $3, NOW())
				ON CONFLICT (user_id, stock_symbol)
				DO UPDATE SET quantity = user_holdings.quantity + EXCLUDED.quantity, updated_at = NOW()
			`, h.userID, targetSymbol, convertedQty.StringFixed(6)); err != nil {
				return nil, err
			}
		}

		userCopy := h.userID
		oldQty := h.qty
		entries = append(entries,
			// Close out sourceSymbol holding
			models.LedgerEntryInput{
				AccountCode:   fmt.Sprintf("EXCHANGE:MERGER_POOL:%s", sourceSymbol),
				AccountName:   fmt.Sprintf("Merger Retirement Pool (%s)", sourceSymbol),
				AccountType:   "EQUITY",
				AssetCode:     sourceSymbol,
				OwnerType:     "EXCHANGE",
				EntryType:     "DEBIT",
				StockQuantity: &oldQty,
			},
			models.LedgerEntryInput{
				AccountCode:   fmt.Sprintf("USER:HOLDING:%s:%s", h.userID, sourceSymbol),
				AccountName:   fmt.Sprintf("User %s Holding (%s)", h.userID, sourceSymbol),
				AccountType:   "ASSET",
				AssetCode:     sourceSymbol,
				OwnerType:     "USER",
				OwnerID:       &userCopy,
				EntryType:     "CREDIT",
				StockQuantity: &oldQty,
			},
		)
		if convertedQty.IsPositive() {
			entries = append(entries,
				models.LedgerEntryInput{
					AccountCode:   fmt.Sprintf("USER:HOLDING:%s:%s", h.userID, targetSymbol),
					AccountName:   fmt.Sprintf("User %s Holding (%s)", h.userID, targetSymbol),
					AccountType:   "ASSET",
					AssetCode:     targetSymbol,
					OwnerType:     "USER",
					OwnerID:       &userCopy,
					EntryType:     "DEBIT",
					StockQuantity: &convertedQty,
				},
				models.LedgerEntryInput{
					AccountCode:   fmt.Sprintf("EXCHANGE:MERGER_POOL:%s", targetSymbol),
					AccountName:   fmt.Sprintf("Merger Issuance Pool (%s)", targetSymbol),
					AccountType:   "EQUITY",
					AssetCode:     targetSymbol,
					OwnerType:     "EXCHANGE",
					EntryType:     "CREDIT",
					StockQuantity: &convertedQty,
				},
			)
		}
	}

	if len(entries) >= 2 {
		desc := fmt.Sprintf("Merger %s -> %s at ratio %s", sourceSymbol, targetSymbol, ratio.String())
		if _, err := postBalancedLedgerTransaction(ctx, tx, "STOCK_MERGER", actionID, desc, entries); err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	return &models.CorporateActionResponse{
		ActionID:      actionID,
		ActionType:    "MERGER",
		SourceSymbol:  sourceSymbol,
		TargetSymbol:  &targetSymbol,
		Ratio:         &ratio,
		AffectedUsers: len(holdings),
		ExecutedAt:    executedAt,
	}, nil
}

// ApplyDelisting marks a stock DELISTED, blocking new rewards while preserving existing holdings at last known price.
func (r *CorporateActionRepository) ApplyDelisting(ctx context.Context, symbol, notes string) (*models.CorporateActionResponse, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var status string
	err = tx.QueryRowContext(ctx, `SELECT status FROM stocks WHERE symbol = $1 FOR UPDATE`, symbol).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, models.ErrStockNotFound
	}
	if err != nil {
		return nil, err
	}

	var actionID uuid.UUID
	var executedAt time.Time
	err = tx.QueryRowContext(ctx, `
		INSERT INTO corporate_actions (action_type, source_symbol, notes)
		VALUES ('DELISTING', $1, $2)
		RETURNING id, executed_at
	`, symbol, notes).Scan(&actionID, &executedAt)
	if err != nil {
		return nil, err
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE stocks SET status = 'DELISTED', updated_at = NOW() WHERE symbol = $1
	`, symbol); err != nil {
		return nil, err
	}

	var affectedUsers int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM user_holdings WHERE stock_symbol = $1 AND quantity > 0
	`, symbol).Scan(&affectedUsers); err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	return &models.CorporateActionResponse{
		ActionID:      actionID,
		ActionType:    "DELISTING",
		SourceSymbol:  symbol,
		AffectedUsers: affectedUsers,
		ExecutedAt:    executedAt,
	}, nil
}

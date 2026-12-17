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

// RewardRepository handles atomic reward persistence, queries, adjustments, and ledger reporting.
type RewardRepository struct {
	db *sql.DB
}

// NewRewardRepository creates a RewardRepository.
func NewRewardRepository(db *sql.DB) *RewardRepository {
	return &RewardRepository{db: db}
}

// CreateRewardInput contains pre-validated values needed to persist a reward event and ledger entries.
type CreateRewardInput struct {
	UserID         string
	StockSymbol    string
	Quantity       decimal.Decimal
	RewardReason   string
	RewardedAt     time.Time
	IdempotencyKey *string
	PayloadHash    *string
	FeeCalculator  func(grossINR decimal.Decimal) models.FeeBreakdown
}

// CreateReward atomically checks idempotency, locks the stock, records the reward event,
// updates user_holdings, and posts balanced double-entry ledger entries.
func (r *RewardRepository) CreateReward(ctx context.Context, input CreateRewardInput) (*models.RewardEvent, bool, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, false, fmt.Errorf("failed to begin reward transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// 1. Idempotency check if idempotency_key is provided
	if input.IdempotencyKey != nil && *input.IdempotencyKey != "" {
		existing, err := findRewardByIdempotencyKey(ctx, tx, *input.IdempotencyKey)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, false, err
		}
		if existing != nil {
			if existing.PayloadHash != nil && input.PayloadHash != nil && *existing.PayloadHash != *input.PayloadHash {
				return nil, false, models.ErrIdempotencyConflict
			}
			if err := tx.Commit(); err != nil {
				return nil, false, err
			}
			return existing, true, nil
		}
	}

	// 2. Lock stock row and verify it is ACTIVE
	var status string
	var lastPriceStr string
	err = tx.QueryRowContext(ctx, `
		SELECT status, last_price_inr::text
		FROM stocks
		WHERE symbol = $1
		FOR UPDATE
	`, input.StockSymbol).Scan(&status, &lastPriceStr)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, models.ErrStockNotFound
	}
	if err != nil {
		return nil, false, fmt.Errorf("failed to lock stock %s: %w", input.StockSymbol, err)
	}
	if models.StockStatus(status) != models.StockStatusActive {
		return nil, false, models.ErrStockNotActive
	}

	execPrice, err := decimal.NewFromString(lastPriceStr)
	if err != nil {
		return nil, false, fmt.Errorf("invalid stock price for %s: %w", input.StockSymbol, err)
	}
	execPrice = execPrice.Round(4)

	qty := input.Quantity.Round(6)
	grossINR := qty.Mul(execPrice).Round(4)
	fees := input.FeeCalculator(grossINR)
	totalOutflow := grossINR.Add(fees.TotalFeesINR).Round(4)

	// 3. Insert reward_events row
	reward := &models.RewardEvent{
		UserID:                 input.UserID,
		StockSymbol:            input.StockSymbol,
		Quantity:               qty,
		AdjustedQuantity:       decimal.Zero,
		RewardReason:           input.RewardReason,
		ExecutionPriceINR:      execPrice,
		GrossINRValue:          grossINR,
		TotalFeesINR:           fees.TotalFeesINR,
		TotalCompanyOutflowINR: totalOutflow,
		IdempotencyKey:         input.IdempotencyKey,
		PayloadHash:            input.PayloadHash,
		Status:                 "COMPLETED",
		RewardedAt:             input.RewardedAt,
	}

	err = tx.QueryRowContext(ctx, `
		INSERT INTO reward_events (
			user_id, stock_symbol, quantity, adjusted_quantity, reward_reason,
			execution_price_inr, gross_inr_value, total_fees_inr, total_company_outflow_inr,
			idempotency_key, payload_hash, status, rewarded_at
		) VALUES ($1, $2, $3, 0, $4, $5, $6, $7, $8, $9, $10, 'COMPLETED', $11)
		RETURNING id, created_at
	`,
		reward.UserID,
		reward.StockSymbol,
		reward.Quantity.StringFixed(6),
		reward.RewardReason,
		reward.ExecutionPriceINR.StringFixed(4),
		reward.GrossINRValue.StringFixed(4),
		reward.TotalFeesINR.StringFixed(4),
		reward.TotalCompanyOutflowINR.StringFixed(4),
		reward.IdempotencyKey,
		reward.PayloadHash,
		reward.RewardedAt,
	).Scan(&reward.ID, &reward.CreatedAt)
	if err != nil {
		return nil, false, fmt.Errorf("failed to insert reward_event: %w", err)
	}

	// 4. Atomically upsert user_holdings
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO user_holdings (user_id, stock_symbol, quantity, updated_at)
		VALUES ($1, $2, $3, NOW())
		ON CONFLICT (user_id, stock_symbol)
		DO UPDATE SET quantity = user_holdings.quantity + EXCLUDED.quantity, updated_at = NOW()
	`, reward.UserID, reward.StockSymbol, reward.Quantity.StringFixed(6)); err != nil {
		return nil, false, fmt.Errorf("failed to upsert user_holdings: %w", err)
	}

	// 5. Post balanced double-entry ledger entries (both stock units and INR cash/fees)
	userIDCopy := reward.UserID
	stockCostCat := "STOCK_COST"
	brokerageCat := "BROKERAGE"
	sttCat := "STT"
	gstCat := "GST"
	regCat := "REGULATORY"

	entries := []models.LedgerEntryInput{
		// Stock Units: User Holding (DEBIT) vs Exchange Settlement (CREDIT)
		{
			AccountCode:   fmt.Sprintf("USER:HOLDING:%s:%s", reward.UserID, reward.StockSymbol),
			AccountName:   fmt.Sprintf("User %s Holding (%s)", reward.UserID, reward.StockSymbol),
			AccountType:   "ASSET",
			AssetCode:     reward.StockSymbol,
			OwnerType:     "USER",
			OwnerID:       &userIDCopy,
			EntryType:     "DEBIT",
			StockQuantity: &qty,
		},
		{
			AccountCode:   fmt.Sprintf("EXCHANGE:SETTLEMENT:%s", reward.StockSymbol),
			AccountName:   fmt.Sprintf("NSE/BSE Stock Settlement (%s)", reward.StockSymbol),
			AccountType:   "LIABILITY",
			AssetCode:     reward.StockSymbol,
			OwnerType:     "EXCHANGE",
			EntryType:     "CREDIT",
			StockQuantity: &qty,
		},
		// INR Cash & Company Expenses
		{
			AccountCode: "COMPANY:EXPENSE:REWARD_COST:INR",
			AccountName: "Stocky Reward Share Cost (INR)",
			AccountType: "EXPENSE",
			AssetCode:   "INR",
			OwnerType:   "COMPANY",
			EntryType:   "DEBIT",
			INRAmount:   &grossINR,
			FeeCategory: &stockCostCat,
		},
		{
			AccountCode: "COMPANY:CASH:INR",
			AccountName: "Stocky Operating Cash (INR)",
			AccountType: "ASSET",
			AssetCode:   "INR",
			OwnerType:   "COMPANY",
			EntryType:   "CREDIT",
			INRAmount:   &totalOutflow,
		},
	}

	if fees.BrokerageINR.IsPositive() {
		v := fees.BrokerageINR
		entries = append(entries, models.LedgerEntryInput{
			AccountCode: "COMPANY:EXPENSE:BROKERAGE:INR",
			AccountName: "Brokerage Fees Paid (INR)",
			AccountType: "EXPENSE",
			AssetCode:   "INR",
			OwnerType:   "COMPANY",
			EntryType:   "DEBIT",
			INRAmount:   &v,
			FeeCategory: &brokerageCat,
		})
	}
	if fees.STTINRExchange.IsPositive() {
		v := fees.STTINRExchange
		entries = append(entries, models.LedgerEntryInput{
			AccountCode: "COMPANY:EXPENSE:STT:INR",
			AccountName: "Securities Transaction Tax Paid (INR)",
			AccountType: "EXPENSE",
			AssetCode:   "INR",
			OwnerType:   "COMPANY",
			EntryType:   "DEBIT",
			INRAmount:   &v,
			FeeCategory: &sttCat,
		})
	}
	if fees.GSTINR.IsPositive() {
		v := fees.GSTINR
		entries = append(entries, models.LedgerEntryInput{
			AccountCode: "COMPANY:EXPENSE:GST:INR",
			AccountName: "GST on Brokerage & Exchange Fees (INR)",
			AccountType: "EXPENSE",
			AssetCode:   "INR",
			OwnerType:   "COMPANY",
			EntryType:   "DEBIT",
			INRAmount:   &v,
			FeeCategory: &gstCat,
		})
	}
	if fees.RegulatoryFeesINR.IsPositive() {
		v := fees.RegulatoryFeesINR
		entries = append(entries, models.LedgerEntryInput{
			AccountCode: "COMPANY:EXPENSE:REGULATORY:INR",
			AccountName: "SEBI, Stamp Duty & Exchange Fees (INR)",
			AccountType: "EXPENSE",
			AssetCode:   "INR",
			OwnerType:   "COMPANY",
			EntryType:   "DEBIT",
			INRAmount:   &v,
			FeeCategory: &regCat,
		})
	}

	desc := fmt.Sprintf("Reward %s shares of %s to user %s (%s)", qty.StringFixed(6), reward.StockSymbol, reward.UserID, reward.RewardReason)
	if _, err := postBalancedLedgerTransaction(ctx, tx, "REWARD", reward.ID, desc, entries); err != nil {
		return nil, false, err
	}

	if err := tx.Commit(); err != nil {
		return nil, false, fmt.Errorf("failed to commit reward tx: %w", err)
	}
	return reward, false, nil
}

func findRewardByIdempotencyKey(ctx context.Context, tx *sql.Tx, key string) (*models.RewardEvent, error) {
	var r models.RewardEvent
	var qtyStr, adjStr, execStr, grossStr, feesStr, outflowStr string
	var idemKey, payloadHash sql.NullString

	err := tx.QueryRowContext(ctx, `
		SELECT
			id, user_id, stock_symbol, quantity::text, adjusted_quantity::text,
			reward_reason, execution_price_inr::text, gross_inr_value::text,
			total_fees_inr::text, total_company_outflow_inr::text,
			idempotency_key, payload_hash, status, rewarded_at, created_at
		FROM reward_events
		WHERE idempotency_key = $1
	`, key).Scan(
		&r.ID, &r.UserID, &r.StockSymbol, &qtyStr, &adjStr,
		&r.RewardReason, &execStr, &grossStr,
		&feesStr, &outflowStr,
		&idemKey, &payloadHash, &r.Status, &r.RewardedAt, &r.CreatedAt,
	)
	if err != nil {
		return nil, err
	}

	if idemKey.Valid {
		r.IdempotencyKey = &idemKey.String
	}
	if payloadHash.Valid {
		r.PayloadHash = &payloadHash.String
	}
	r.Quantity, _ = decimal.NewFromString(qtyStr)
	r.AdjustedQuantity, _ = decimal.NewFromString(adjStr)
	r.ExecutionPriceINR, _ = decimal.NewFromString(execStr)
	r.GrossINRValue, _ = decimal.NewFromString(grossStr)
	r.TotalFeesINR, _ = decimal.NewFromString(feesStr)
	r.TotalCompanyOutflowINR, _ = decimal.NewFromString(outflowStr)
	return &r, nil
}

// GetTodayRewards returns all reward events for a user in [start, end), joined with current stock price.
func (r *RewardRepository) GetTodayRewards(ctx context.Context, userID string, start, end time.Time) ([]models.TodayStockItem, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT
			re.id,
			re.stock_symbol,
			re.quantity::text,
			re.adjusted_quantity::text,
			re.reward_reason,
			re.execution_price_inr::text,
			s.last_price_inr::text,
			re.status,
			re.rewarded_at
		FROM reward_events re
		JOIN stocks s ON s.symbol = re.stock_symbol
		WHERE re.user_id = $1
		  AND re.rewarded_at >= $2
		  AND re.rewarded_at < $3
		ORDER BY re.rewarded_at DESC
	`, userID, start, end)
	if err != nil {
		return nil, fmt.Errorf("failed to query today rewards: %w", err)
	}
	defer rows.Close()

	items := make([]models.TodayStockItem, 0)
	for rows.Next() {
		var item models.TodayStockItem
		var qtyStr, adjStr, execStr, currStr string
		if err := rows.Scan(
			&item.RewardID,
			&item.StockSymbol,
			&qtyStr,
			&adjStr,
			&item.RewardReason,
			&execStr,
			&currStr,
			&item.Status,
			&item.RewardedAt,
		); err != nil {
			return nil, fmt.Errorf("failed to scan today reward row: %w", err)
		}
		origQty, _ := decimal.NewFromString(qtyStr)
		adjQty, _ := decimal.NewFromString(adjStr)
		execPrice, _ := decimal.NewFromString(execStr)
		currPrice, _ := decimal.NewFromString(currStr)

		netQty := origQty.Sub(adjQty).Round(6)
		item.OriginalQuantity = origQty.Round(6)
		item.AdjustedQuantity = adjQty.Round(6)
		item.NetQuantity = netQty
		item.ExecutionPriceINR = execPrice.Round(4)
		item.CurrentPriceINR = currPrice.Round(4)
		item.CurrentINRValue = netQty.Mul(currPrice).Round(4)
		items = append(items, item)
	}
	return items, rows.Err()
}

// GetRewardsBefore returns all reward events strictly before cutoff, ordered chronologically.
func (r *RewardRepository) GetRewardsBefore(ctx context.Context, userID string, cutoff time.Time) ([]models.RewardEvent, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT
			id, user_id, stock_symbol, quantity::text, adjusted_quantity::text,
			reward_reason, execution_price_inr::text, gross_inr_value::text,
			status, rewarded_at, created_at
		FROM reward_events
		WHERE user_id = $1 AND rewarded_at < $2
		ORDER BY rewarded_at ASC
	`, userID, cutoff)
	if err != nil {
		return nil, fmt.Errorf("failed to query historical rewards: %w", err)
	}
	defer rows.Close()

	var events []models.RewardEvent
	for rows.Next() {
		var ev models.RewardEvent
		var qtyStr, adjStr, execStr, grossStr string
		if err := rows.Scan(
			&ev.ID, &ev.UserID, &ev.StockSymbol, &qtyStr, &adjStr,
			&ev.RewardReason, &execStr, &grossStr,
			&ev.Status, &ev.RewardedAt, &ev.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("failed to scan historical reward: %w", err)
		}
		ev.Quantity, _ = decimal.NewFromString(qtyStr)
		ev.AdjustedQuantity, _ = decimal.NewFromString(adjStr)
		ev.ExecutionPriceINR, _ = decimal.NewFromString(execStr)
		ev.GrossINRValue, _ = decimal.NewFromString(grossStr)
		events = append(events, ev)
	}
	return events, rows.Err()
}

// AdjustReward performs a partial or full clawback/refund of an earlier reward event.
func (r *RewardRepository) AdjustReward(
	ctx context.Context,
	rewardID uuid.UUID,
	qtyToReverse decimal.Decimal,
	reason string,
	idempotencyKey *string,
) (*models.AdjustRewardResponse, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, fmt.Errorf("failed to begin adjustment tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if idempotencyKey != nil && *idempotencyKey != "" {
		var existing models.AdjustRewardResponse
		var revStr string
		err := tx.QueryRowContext(ctx, `
			SELECT ra.id, ra.reward_event_id, ra.user_id, ra.stock_symbol,
			       ra.quantity_reversed::text, re.status, ra.reason, ra.created_at,
			       (re.quantity - re.adjusted_quantity)::text
			FROM reward_adjustments ra
			JOIN reward_events re ON re.id = ra.reward_event_id
			WHERE ra.idempotency_key = $1
		`, *idempotencyKey).Scan(
			&existing.AdjustmentID, &existing.RewardID, &existing.UserID,
			&existing.StockSymbol, &revStr, &existing.RewardStatus,
			&existing.Reason, &existing.CreatedAt, new(string),
		)
		if err == nil {
			existing.QuantityReversed, _ = decimal.NewFromString(revStr)
			_ = tx.Commit()
			return &existing, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("failed to check adjustment idempotency: %w", err)
		}
	}

	var userID, symbol, execPriceStr, qtyStr, adjStr string
	err = tx.QueryRowContext(ctx, `
		SELECT user_id, stock_symbol, execution_price_inr::text, quantity::text, adjusted_quantity::text
		FROM reward_events
		WHERE id = $1
		FOR UPDATE
	`, rewardID).Scan(&userID, &symbol, &execPriceStr, &qtyStr, &adjStr)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, models.ErrRewardNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("failed to lock reward event %s: %w", rewardID, err)
	}

	origQty, _ := decimal.NewFromString(qtyStr)
	alreadyAdj, _ := decimal.NewFromString(adjStr)
	qtyToReverse = qtyToReverse.Round(6)
	remaining := origQty.Sub(alreadyAdj).Round(6)

	if qtyToReverse.GreaterThan(remaining) {
		return nil, models.ErrExcessAdjustment
	}

	// Lock user_holdings
	var holdingQtyStr string
	err = tx.QueryRowContext(ctx, `
		SELECT quantity::text
		FROM user_holdings
		WHERE user_id = $1 AND stock_symbol = $2
		FOR UPDATE
	`, userID, symbol).Scan(&holdingQtyStr)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, models.ErrInsufficientBalance
	}
	if err != nil {
		return nil, fmt.Errorf("failed to lock user holding: %w", err)
	}
	holdingQty, _ := decimal.NewFromString(holdingQtyStr)
	if holdingQty.LessThan(qtyToReverse) {
		return nil, models.ErrInsufficientBalance
	}

	newAdj := alreadyAdj.Add(qtyToReverse).Round(6)
	newRemaining := origQty.Sub(newAdj).Round(6)
	newStatus := "PARTIALLY_ADJUSTED"
	if newRemaining.IsZero() {
		newStatus = "REVERSED"
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE reward_events
		SET adjusted_quantity = $1, status = $2
		WHERE id = $3
	`, newAdj.StringFixed(6), newStatus, rewardID); err != nil {
		return nil, fmt.Errorf("failed to update reward_events: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE user_holdings
		SET quantity = quantity - $1, updated_at = NOW()
		WHERE user_id = $2 AND stock_symbol = $3
	`, qtyToReverse.StringFixed(6), userID, symbol); err != nil {
		return nil, fmt.Errorf("failed to decrement user_holdings: %w", err)
	}

	var adjID uuid.UUID
	var createdAt time.Time
	err = tx.QueryRowContext(ctx, `
		INSERT INTO reward_adjustments (reward_event_id, user_id, stock_symbol, quantity_reversed, reason, idempotency_key)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, created_at
	`, rewardID, userID, symbol, qtyToReverse.StringFixed(6), reason, idempotencyKey).Scan(&adjID, &createdAt)
	if err != nil {
		return nil, fmt.Errorf("failed to insert reward_adjustment: %w", err)
	}

	// Post reversing double-entry ledger entries
	// Note: Brokerage/STT/GST are sunk exchange fees and are NOT reversed; only share units & share principal recovery are booked.
	execPrice, _ := decimal.NewFromString(execPriceStr)
	recoveryINR := qtyToReverse.Mul(execPrice).Round(4)
	userIDCopy := userID

	entries := []models.LedgerEntryInput{
		{
			AccountCode:   fmt.Sprintf("EXCHANGE:SETTLEMENT:%s", symbol),
			AccountName:   fmt.Sprintf("NSE/BSE Stock Settlement (%s)", symbol),
			AccountType:   "LIABILITY",
			AssetCode:     symbol,
			OwnerType:     "EXCHANGE",
			EntryType:     "DEBIT",
			StockQuantity: &qtyToReverse,
		},
		{
			AccountCode:   fmt.Sprintf("USER:HOLDING:%s:%s", userID, symbol),
			AccountName:   fmt.Sprintf("User %s Holding (%s)", userID, symbol),
			AccountType:   "ASSET",
			AssetCode:     symbol,
			OwnerType:     "USER",
			OwnerID:       &userIDCopy,
			EntryType:     "CREDIT",
			StockQuantity: &qtyToReverse,
		},
		{
			AccountCode: "COMPANY:CASH:INR",
			AccountName: "Stocky Operating Cash (INR)",
			AccountType: "ASSET",
			AssetCode:   "INR",
			OwnerType:   "COMPANY",
			EntryType:   "DEBIT",
			INRAmount:   &recoveryINR,
		},
		{
			AccountCode: "COMPANY:RECOVERY:REWARD_ADJUSTMENT:INR",
			AccountName: "Clawed-Back Reward Cost Recovery (INR)",
			AccountType: "REVENUE",
			AssetCode:   "INR",
			OwnerType:   "COMPANY",
			EntryType:   "CREDIT",
			INRAmount:   &recoveryINR,
		},
	}

	desc := fmt.Sprintf("Adjust reward %s: reversed %s %s (%s)", rewardID.String(), qtyToReverse.StringFixed(6), symbol, reason)
	if _, err := postBalancedLedgerTransaction(ctx, tx, "REWARD_ADJUSTMENT", adjID, desc, entries); err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("failed to commit adjustment tx: %w", err)
	}

	return &models.AdjustRewardResponse{
		AdjustmentID:     adjID,
		RewardID:         rewardID,
		UserID:           userID,
		StockSymbol:      symbol,
		QuantityReversed: qtyToReverse,
		RemainingReward:  newRemaining,
		RewardStatus:     newStatus,
		Reason:           reason,
		CreatedAt:        createdAt,
	}, nil
}

// GetLedgerSummary returns aggregated debits, credits, and net balances for every ledger account.
func (r *RewardRepository) GetLedgerSummary(ctx context.Context) ([]models.LedgerSummaryItem, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT
			la.account_code,
			la.name,
			la.account_type,
			la.asset_code,
			COALESCE(SUM(CASE
				WHEN le.entry_type = 'DEBIT' THEN COALESCE(le.inr_amount, le.stock_quantity, 0)
				ELSE 0
			END), 0)::text AS total_debits,
			COALESCE(SUM(CASE
				WHEN le.entry_type = 'CREDIT' THEN COALESCE(le.inr_amount, le.stock_quantity, 0)
				ELSE 0
			END), 0)::text AS total_credits
		FROM ledger_accounts la
		LEFT JOIN ledger_entries le ON le.account_id = la.id
		GROUP BY la.id, la.account_code, la.name, la.account_type, la.asset_code
		ORDER BY la.asset_code ASC, la.account_code ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("failed to query ledger summary: %w", err)
	}
	defer rows.Close()

	items := make([]models.LedgerSummaryItem, 0)
	for rows.Next() {
		var item models.LedgerSummaryItem
		var debStr, credStr string
		if err := rows.Scan(
			&item.AccountCode,
			&item.AccountName,
			&item.AccountType,
			&item.AssetCode,
			&debStr,
			&credStr,
		); err != nil {
			return nil, fmt.Errorf("failed to scan ledger summary: %w", err)
		}
		item.TotalDebits, _ = decimal.NewFromString(debStr)
		item.TotalCredits, _ = decimal.NewFromString(credStr)
		item.NetBalance = item.TotalDebits.Sub(item.TotalCredits)
		items = append(items, item)
	}
	return items, rows.Err()
}

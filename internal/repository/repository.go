package repository

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/stocky/assignment/internal/models"
)

// ensureLedgerAccount fetches or creates a ledger account by its unique account_code inside a transaction.
func ensureLedgerAccount(ctx context.Context, tx *sql.Tx, entry models.LedgerEntryInput) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRowContext(ctx, `
		INSERT INTO ledger_accounts (account_code, name, account_type, asset_code, owner_type, owner_id)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (account_code) DO UPDATE SET account_code = EXCLUDED.account_code
		RETURNING id
	`, entry.AccountCode, entry.AccountName, entry.AccountType, entry.AssetCode, entry.OwnerType, entry.OwnerID).Scan(&id)
	if err != nil {
		return uuid.Nil, fmt.Errorf("failed to ensure ledger account %s: %w", entry.AccountCode, err)
	}
	return id, nil
}

// postBalancedLedgerTransaction validates double-entry invariants (SUM(DEBIT) == SUM(CREDIT) per asset_code)
// and inserts the ledger_transaction header and all ledger_entries lines atomically.
func postBalancedLedgerTransaction(
	ctx context.Context,
	tx *sql.Tx,
	refType string,
	refID uuid.UUID,
	description string,
	entries []models.LedgerEntryInput,
) (uuid.UUID, error) {
	if len(entries) < 2 {
		return uuid.Nil, fmt.Errorf("double-entry ledger transaction requires at least 2 entries, got %d", len(entries))
	}

	// Verify net balance == 0 per asset_code before touching the database.
	balances := make(map[string]decimal.Decimal)
	for _, e := range entries {
		var amt decimal.Decimal
		if e.AssetCode == "INR" {
			if e.INRAmount == nil || !e.INRAmount.IsPositive() {
				return uuid.Nil, fmt.Errorf("invalid INR amount on ledger entry for %s", e.AccountCode)
			}
			amt = *e.INRAmount
		} else {
			if e.StockQuantity == nil || !e.StockQuantity.IsPositive() {
				return uuid.Nil, fmt.Errorf("invalid stock quantity on ledger entry for %s", e.AccountCode)
			}
			amt = *e.StockQuantity
		}

		switch e.EntryType {
		case "DEBIT":
			balances[e.AssetCode] = balances[e.AssetCode].Add(amt)
		case "CREDIT":
			balances[e.AssetCode] = balances[e.AssetCode].Sub(amt)
		default:
			return uuid.Nil, fmt.Errorf("invalid ledger entry type %q", e.EntryType)
		}
	}

	for asset, net := range balances {
		if !net.IsZero() {
			return uuid.Nil, fmt.Errorf("unbalanced double-entry transaction for asset %s: net diff = %s", asset, net.String())
		}
	}

	var txID uuid.UUID
	err := tx.QueryRowContext(ctx, `
		INSERT INTO ledger_transactions (reference_type, reference_id, description)
		VALUES ($1, $2, $3)
		RETURNING id
	`, refType, refID, description).Scan(&txID)
	if err != nil {
		return uuid.Nil, fmt.Errorf("failed to insert ledger transaction: %w", err)
	}

	for _, e := range entries {
		accountID, err := ensureLedgerAccount(ctx, tx, e)
		if err != nil {
			return uuid.Nil, err
		}

		var stockQtyStr, inrAmtStr *string
		if e.StockQuantity != nil {
			s := e.StockQuantity.StringFixed(6)
			stockQtyStr = &s
		}
		if e.INRAmount != nil {
			s := e.INRAmount.StringFixed(4)
			inrAmtStr = &s
		}

		_, err = tx.ExecContext(ctx, `
			INSERT INTO ledger_entries (
				transaction_id, account_id, asset_code, entry_type, stock_quantity, inr_amount, fee_category
			) VALUES ($1, $2, $3, $4, $5, $6, $7)
		`, txID, accountID, e.AssetCode, e.EntryType, stockQtyStr, inrAmtStr, e.FeeCategory)
		if err != nil {
			return uuid.Nil, fmt.Errorf("failed to insert ledger entry for %s: %w", e.AccountCode, err)
		}
	}

	return txID, nil
}

package models

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Domain sentinel errors mapped cleanly to HTTP status codes by handlers.
var (
	ErrStockNotFound        = errors.New("stock symbol not found")
	ErrStockNotActive       = errors.New("stock is not active for new rewards")
	ErrIdempotencyConflict  = errors.New("idempotency key reused with a different request payload")
	ErrRewardNotFound       = errors.New("reward event not found")
	ErrInsufficientBalance  = errors.New("insufficient user stock balance for adjustment")
	ErrExcessAdjustment     = errors.New("adjustment quantity exceeds remaining reward quantity")
	ErrInvalidCorporateAct  = errors.New("invalid corporate action parameters")
	ErrValidation           = errors.New("validation error")
)

// StockStatus represents lifecycle state of an equity symbol.
type StockStatus string

const (
	StockStatusActive   StockStatus = "ACTIVE"
	StockStatusDelisted StockStatus = "DELISTED"
	StockStatusMerged   StockStatus = "MERGED"
)

// Stock represents an Indian equity listed on NSE/BSE.
type Stock struct {
	Symbol           string          `json:"symbol"`
	Name             string          `json:"name"`
	Exchange         string          `json:"exchange"`
	Status           StockStatus     `json:"status"`
	MergedIntoSymbol *string         `json:"merged_into_symbol,omitempty"`
	LastPriceINR     decimal.Decimal `json:"last_price_inr"`
	LastPriceAt      time.Time       `json:"last_price_at"`
	UpdatedAt        time.Time       `json:"updated_at"`
}

// StockPrice represents a time-series price point for a stock.
type StockPrice struct {
	ID              int64           `json:"id"`
	StockSymbol     string          `json:"stock_symbol"`
	PriceINR        decimal.Decimal `json:"price_inr"`
	Source          string          `json:"source"`
	IsStaleFallback bool            `json:"is_stale_fallback"`
	RecordedAt      time.Time       `json:"recorded_at"`
}

// FeeBreakdown captures internal brokerage, taxes, and regulatory fees paid by Stocky.
type FeeBreakdown struct {
	BrokerageINR       decimal.Decimal `json:"brokerage_inr"`
	STTINRExchange     decimal.Decimal `json:"stt_inr"`
	GSTINR             decimal.Decimal `json:"gst_inr"`
	RegulatoryFeesINR  decimal.Decimal `json:"regulatory_fees_inr"`
	TotalFeesINR       decimal.Decimal `json:"total_fees_inr"`
}

// RewardEvent represents a recorded stock reward grant.
type RewardEvent struct {
	ID                     uuid.UUID       `json:"reward_id"`
	UserID                 string          `json:"user_id"`
	StockSymbol            string          `json:"stock_symbol"`
	Quantity               decimal.Decimal `json:"quantity"`
	AdjustedQuantity       decimal.Decimal `json:"adjusted_quantity"`
	RewardReason           string          `json:"reward_reason"`
	ExecutionPriceINR      decimal.Decimal `json:"execution_price_inr"`
	GrossINRValue          decimal.Decimal `json:"gross_inr_value"`
	TotalFeesINR           decimal.Decimal `json:"-"` // Internal only; never exposed in user-facing responses
	TotalCompanyOutflowINR decimal.Decimal `json:"-"` // Internal only
	IdempotencyKey         *string         `json:"idempotency_key,omitempty"`
	PayloadHash            *string         `json:"-"`
	Status                 string          `json:"status"`
	RewardedAt             time.Time       `json:"rewarded_at"`
	CreatedAt              time.Time       `json:"created_at"`
}

// NetQuantity returns the remaining non-adjusted stock quantity for this reward event.
func (r *RewardEvent) NetQuantity() decimal.Decimal {
	return r.Quantity.Sub(r.AdjustedQuantity).Round(6)
}

// LedgerEntryInput represents a single debit or credit journal line to be persisted atomically.
type LedgerEntryInput struct {
	AccountCode   string
	AccountName   string
	AccountType   string
	AssetCode     string
	OwnerType     string
	OwnerID       *string
	EntryType     string // DEBIT or CREDIT
	StockQuantity *decimal.Decimal
	INRAmount     *decimal.Decimal
	FeeCategory   *string
}

// UserHolding represents a user's current net share balance for a stock.
type UserHolding struct {
	UserID           string          `json:"user_id"`
	StockSymbol      string          `json:"stock_symbol"`
	StockName        string          `json:"stock_name"`
	StockStatus      StockStatus     `json:"stock_status"`
	Quantity         decimal.Decimal `json:"quantity"`
	CurrentPriceINR  decimal.Decimal `json:"current_price_inr"`
	CurrentINRValue  decimal.Decimal `json:"current_inr_value"`
	PriceUpdatedAt   time.Time       `json:"price_updated_at"`
	IsStale          bool            `json:"is_stale"`
}

// RewardRequest is the payload for POST /reward.
// Quantity accepts both JSON numbers (e.g. 1.5) and JSON strings (e.g. "1.500000") to preserve precision.
type RewardRequest struct {
	UserID         string          `json:"user_id" binding:"required"`
	StockSymbol    string          `json:"stock_symbol" binding:"required"`
	Quantity       json.RawMessage `json:"quantity" binding:"required"`
	RewardReason   string          `json:"reward_reason"`
	RewardedAt     *time.Time      `json:"rewarded_at"`
	IdempotencyKey string          `json:"idempotency_key"`
}

// RewardResponse is the user-safe response for POST /reward (hides company brokerage/fees).
type RewardResponse struct {
	RewardID          uuid.UUID       `json:"reward_id"`
	UserID            string          `json:"user_id"`
	StockSymbol       string          `json:"stock_symbol"`
	Quantity          decimal.Decimal `json:"quantity"`
	RewardReason      string          `json:"reward_reason"`
	ExecutionPriceINR decimal.Decimal `json:"execution_price_inr"`
	INRValueAtGrant   decimal.Decimal `json:"inr_value_at_grant"`
	Status            string          `json:"status"`
	RewardedAt        time.Time       `json:"rewarded_at"`
	IdempotentReplay  bool            `json:"idempotent_replay"`
}

// TodayStockItem represents one reward item returned by GET /today-stocks/{userId}.
type TodayStockItem struct {
	RewardID          uuid.UUID       `json:"reward_id"`
	StockSymbol       string          `json:"stock_symbol"`
	NetQuantity       decimal.Decimal `json:"quantity"`
	OriginalQuantity  decimal.Decimal `json:"original_quantity"`
	AdjustedQuantity  decimal.Decimal `json:"adjusted_quantity"`
	RewardReason      string          `json:"reward_reason"`
	ExecutionPriceINR decimal.Decimal `json:"execution_price_inr"`
	CurrentPriceINR   decimal.Decimal `json:"current_price_inr"`
	CurrentINRValue   decimal.Decimal `json:"current_inr_value"`
	Status            string          `json:"status"`
	RewardedAt        time.Time       `json:"rewarded_at"`
}

// TodayStocksResponse is returned by GET /today-stocks/{userId}.
type TodayStocksResponse struct {
	UserID            string           `json:"user_id"`
	Date              string           `json:"date"`
	Timezone          string           `json:"timezone"`
	TotalRewardsCount int              `json:"total_rewards_count"`
	Rewards           []TodayStockItem `json:"rewards"`
}

// HistoricalRewardSymbolItem describes one stock's rewards on a historical day.
type HistoricalRewardSymbolItem struct {
	StockSymbol       string          `json:"stock_symbol"`
	NetQuantity       decimal.Decimal `json:"net_quantity"`
	ValuationPriceINR decimal.Decimal `json:"valuation_price_inr"`
	INRValue          decimal.Decimal `json:"inr_value"`
}

// HistoricalDayINR represents a single past day's reward valuation and cumulative valuation.
type HistoricalDayINR struct {
	Date                        string                       `json:"date"`
	DailyRewardINRValue         decimal.Decimal              `json:"daily_reward_inr_value"`
	CumulativePortfolioINRValue decimal.Decimal              `json:"cumulative_portfolio_inr_value"`
	DailyRewards                []HistoricalRewardSymbolItem `json:"daily_rewards"`
}

// HistoricalINRResponse is returned by GET /historical-inr/{userId}.
type HistoricalINRResponse struct {
	UserID                       string             `json:"user_id"`
	Timezone                     string             `json:"timezone"`
	TotalHistoricalRewardINR     decimal.Decimal    `json:"total_historical_reward_inr_value"`
	Days                         []HistoricalDayINR `json:"days"`
}

// TodaySymbolShares summarizes shares rewarded today for a symbol.
type TodaySymbolShares struct {
	StockSymbol string          `json:"stock_symbol"`
	TotalShares decimal.Decimal `json:"total_shares"`
}

// StatsResponse is returned by GET /stats/{userId}.
type StatsResponse struct {
	UserID                   string              `json:"user_id"`
	Date                     string              `json:"date"`
	Timezone                 string              `json:"timezone"`
	TodaySharesBySymbol      []TodaySymbolShares `json:"today_shares_by_symbol"`
	CurrentPortfolioINRValue decimal.Decimal     `json:"current_portfolio_inr_value"`
	HasStalePrices           bool                `json:"has_stale_prices"`
	LastPriceUpdatedAt       *time.Time          `json:"last_price_updated_at,omitempty"`
}

// PortfolioResponse is returned by GET /portfolio/{userId}.
type PortfolioResponse struct {
	UserID         string          `json:"user_id"`
	TotalINRValue  decimal.Decimal `json:"total_inr_value"`
	HasStalePrices bool            `json:"has_stale_prices"`
	Holdings       []UserHolding   `json:"holdings"`
}

// AdjustRewardRequest is the payload for POST /rewards/{rewardId}/adjust.
type AdjustRewardRequest struct {
	QuantityToReverse json.RawMessage `json:"quantity_to_reverse" binding:"required"`
	Reason            string          `json:"reason" binding:"required"`
	IdempotencyKey    string          `json:"idempotency_key"`
}

// AdjustRewardResponse is returned after reversing/adjusting a reward.
type AdjustRewardResponse struct {
	AdjustmentID     uuid.UUID       `json:"adjustment_id"`
	RewardID         uuid.UUID       `json:"reward_id"`
	UserID           string          `json:"user_id"`
	StockSymbol      string          `json:"stock_symbol"`
	QuantityReversed decimal.Decimal `json:"quantity_reversed"`
	RemainingReward  decimal.Decimal `json:"remaining_reward_quantity"`
	RewardStatus     string          `json:"reward_status"`
	Reason           string          `json:"reason"`
	CreatedAt        time.Time       `json:"created_at"`
}

// CorporateActionRequest is the payload for POST /corporate-actions.
type CorporateActionRequest struct {
	ActionType   string          `json:"action_type" binding:"required"` // SPLIT, MERGER, DELISTING
	SourceSymbol string          `json:"source_symbol" binding:"required"`
	TargetSymbol string          `json:"target_symbol"`
	Ratio        json.RawMessage `json:"ratio"`
	Notes        string          `json:"notes"`
}

// CorporateActionResponse summarizes the applied corporate action.
type CorporateActionResponse struct {
	ActionID      uuid.UUID        `json:"action_id"`
	ActionType    string           `json:"action_type"`
	SourceSymbol  string           `json:"source_symbol"`
	TargetSymbol  *string          `json:"target_symbol,omitempty"`
	Ratio         *decimal.Decimal `json:"ratio,omitempty"`
	AffectedUsers int              `json:"affected_users"`
	ExecutedAt    time.Time        `json:"executed_at"`
}

// LedgerSummaryItem represents company internal ledger totals by account.
type LedgerSummaryItem struct {
	AccountCode  string          `json:"account_code"`
	AccountName  string          `json:"account_name"`
	AccountType  string          `json:"account_type"`
	AssetCode    string          `json:"asset_code"`
	TotalDebits  decimal.Decimal `json:"total_debits"`
	TotalCredits decimal.Decimal `json:"total_credits"`
	NetBalance   decimal.Decimal `json:"net_balance"`
}

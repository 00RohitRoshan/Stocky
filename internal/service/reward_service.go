package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/sirupsen/logrus"
	"github.com/stocky/assignment/internal/models"
	"github.com/stocky/assignment/internal/repository"
)

// RewardService encapsulates reward grant and adjustment business rules.
type RewardService struct {
	rewardRepo *repository.RewardRepository
	log        *logrus.Logger
}

// NewRewardService creates a RewardService.
func NewRewardService(rewardRepo *repository.RewardRepository, log *logrus.Logger) *RewardService {
	return &RewardService{
		rewardRepo: rewardRepo,
		log:        log,
	}
}

// GrantReward validates and records a stock reward, updating holdings and the internal double-entry ledger.
func (s *RewardService) GrantReward(
	ctx context.Context,
	req models.RewardRequest,
	headerIdempotencyKey string,
) (*models.RewardResponse, error) {
	userID := strings.TrimSpace(req.UserID)
	if userID == "" {
		return nil, fmt.Errorf("%w: user_id cannot be empty", models.ErrValidation)
	}

	symbol := strings.ToUpper(strings.TrimSpace(req.StockSymbol))
	if symbol == "" {
		return nil, fmt.Errorf("%w: stock_symbol cannot be empty", models.ErrValidation)
	}

	qty, err := ParsePositiveDecimal(req.Quantity, 6)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid quantity: %s", models.ErrValidation, err.Error())
	}

	reason := strings.ToUpper(strings.TrimSpace(req.RewardReason))
	if reason == "" {
		reason = "MILESTONE"
	}

	rewardedAt := time.Now().UTC()
	if req.RewardedAt != nil {
		rewardedAt = req.RewardedAt.UTC()
	}

	idemKeyStr := strings.TrimSpace(headerIdempotencyKey)
	if idemKeyStr == "" {
		idemKeyStr = strings.TrimSpace(req.IdempotencyKey)
	}

	var idemKeyPtr, payloadHashPtr *string
	if idemKeyStr != "" {
		idemKeyPtr = &idemKeyStr
		h := hashRewardPayload(userID, symbol, qty, reason, rewardedAt)
		payloadHashPtr = &h
	}

	reward, isReplay, err := s.rewardRepo.CreateReward(ctx, repository.CreateRewardInput{
		UserID:         userID,
		StockSymbol:    symbol,
		Quantity:       qty,
		RewardReason:   reason,
		RewardedAt:     rewardedAt,
		IdempotencyKey: idemKeyPtr,
		PayloadHash:    payloadHashPtr,
		FeeCalculator:  CalculateIndiaEquityFees,
	})
	if err != nil {
		return nil, err
	}

	s.log.WithFields(logrus.Fields{
		"reward_id":          reward.ID.String(),
		"user_id":            reward.UserID,
		"stock_symbol":       reward.StockSymbol,
		"quantity":           reward.Quantity.StringFixed(6),
		"execution_price":    reward.ExecutionPriceINR.StringFixed(4),
		"internal_fees_inr":  reward.TotalFeesINR.StringFixed(4),
		"company_outflow":    reward.TotalCompanyOutflowINR.StringFixed(4),
		"idempotent_replay":  isReplay,
	}).Info("Processed stock reward")

	return &models.RewardResponse{
		RewardID:          reward.ID,
		UserID:            reward.UserID,
		StockSymbol:       reward.StockSymbol,
		Quantity:          reward.Quantity,
		RewardReason:      reward.RewardReason,
		ExecutionPriceINR: reward.ExecutionPriceINR,
		INRValueAtGrant:   reward.GrossINRValue,
		Status:            reward.Status,
		RewardedAt:        reward.RewardedAt,
		IdempotentReplay:  isReplay,
	}, nil
}

// AdjustReward reverses all or part of a previously granted reward.
func (s *RewardService) AdjustReward(
	ctx context.Context,
	rewardID uuid.UUID,
	req models.AdjustRewardRequest,
	headerIdempotencyKey string,
) (*models.AdjustRewardResponse, error) {
	qty, err := ParsePositiveDecimal(req.QuantityToReverse, 6)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid quantity_to_reverse: %s", models.ErrValidation, err.Error())
	}

	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		return nil, fmt.Errorf("%w: reason is required", models.ErrValidation)
	}

	idemKey := strings.TrimSpace(headerIdempotencyKey)
	if idemKey == "" {
		idemKey = strings.TrimSpace(req.IdempotencyKey)
	}
	var idemPtr *string
	if idemKey != "" {
		idemPtr = &idemKey
	}

	resp, err := s.rewardRepo.AdjustReward(ctx, rewardID, qty, reason, idemPtr)
	if err != nil {
		return nil, err
	}

	s.log.WithFields(logrus.Fields{
		"adjustment_id":     resp.AdjustmentID.String(),
		"reward_id":         resp.RewardID.String(),
		"user_id":           resp.UserID,
		"stock_symbol":      resp.StockSymbol,
		"quantity_reversed": resp.QuantityReversed.StringFixed(6),
		"reward_status":     resp.RewardStatus,
	}).Info("Processed reward adjustment")

	return resp, nil
}

// GetLedgerSummary returns company ledger totals across all accounts.
func (s *RewardService) GetLedgerSummary(ctx context.Context) ([]models.LedgerSummaryItem, error) {
	return s.rewardRepo.GetLedgerSummary(ctx)
}

// ParsePositiveDecimal parses a JSON raw number or quoted string into a rounded positive decimal.
func ParsePositiveDecimal(raw json.RawMessage, scale int32) (decimal.Decimal, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return decimal.Zero, fmt.Errorf("value is required")
	}
	trimmed = strings.Trim(trimmed, "\"")
	d, err := decimal.NewFromString(trimmed)
	if err != nil {
		return decimal.Zero, fmt.Errorf("must be a valid decimal number")
	}
	if !d.IsPositive() {
		return decimal.Zero, fmt.Errorf("must be greater than zero")
	}
	if -d.Exponent() > scale {
		return decimal.Zero, fmt.Errorf("precision cannot exceed %d decimal places", scale)
	}
	return d.Round(scale), nil
}

func hashRewardPayload(userID, symbol string, qty decimal.Decimal, reason string, rewardedAt time.Time) string {
	canonical := fmt.Sprintf("%s|%s|%s|%s|%d", userID, symbol, qty.StringFixed(6), reason, rewardedAt.Unix())
	sum := sha256.Sum256([]byte(canonical))
	return hex.EncodeToString(sum[:])
}

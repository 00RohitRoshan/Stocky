package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/sirupsen/logrus"
	"github.com/stocky/assignment/internal/models"
	"github.com/stocky/assignment/internal/repository"
)

// CorporateActionService executes stock splits, mergers, and delistings.
type CorporateActionService struct {
	repo *repository.CorporateActionRepository
	log  *logrus.Logger
}

// NewCorporateActionService creates a CorporateActionService.
func NewCorporateActionService(repo *repository.CorporateActionRepository, log *logrus.Logger) *CorporateActionService {
	return &CorporateActionService{
		repo: repo,
		log:  log,
	}
}

// Execute validates and applies a corporate action.
func (s *CorporateActionService) Execute(ctx context.Context, req models.CorporateActionRequest) (*models.CorporateActionResponse, error) {
	actionType := strings.ToUpper(strings.TrimSpace(req.ActionType))
	source := strings.ToUpper(strings.TrimSpace(req.SourceSymbol))
	target := strings.ToUpper(strings.TrimSpace(req.TargetSymbol))
	notes := strings.TrimSpace(req.Notes)

	if source == "" {
		return nil, fmt.Errorf("%w: source_symbol is required", models.ErrValidation)
	}

	var resp *models.CorporateActionResponse
	var err error

	switch actionType {
	case "SPLIT":
		ratio, parseErr := ParsePositiveDecimal(req.Ratio, 6)
		if parseErr != nil {
			return nil, fmt.Errorf("%w: invalid split ratio: %s", models.ErrValidation, parseErr.Error())
		}
		resp, err = s.repo.ApplySplit(ctx, source, ratio, notes)
	case "MERGER":
		if target == "" || target == source {
			return nil, fmt.Errorf("%w: valid target_symbol distinct from source_symbol is required for MERGER", models.ErrValidation)
		}
		ratio, parseErr := ParsePositiveDecimal(req.Ratio, 6)
		if parseErr != nil {
			return nil, fmt.Errorf("%w: invalid merger ratio: %s", models.ErrValidation, parseErr.Error())
		}
		resp, err = s.repo.ApplyMerger(ctx, source, target, ratio, notes)
	case "DELISTING":
		resp, err = s.repo.ApplyDelisting(ctx, source, notes)
	default:
		return nil, fmt.Errorf("%w: action_type must be SPLIT, MERGER, or DELISTING", models.ErrValidation)
	}

	if err != nil {
		return nil, err
	}

	s.log.WithFields(logrus.Fields{
		"action_id":      resp.ActionID.String(),
		"action_type":    resp.ActionType,
		"source_symbol":  resp.SourceSymbol,
		"affected_users": resp.AffectedUsers,
	}).Info("Executed corporate action")

	return resp, nil
}

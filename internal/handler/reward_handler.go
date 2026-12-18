package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
	"github.com/stocky/assignment/internal/models"
	"github.com/stocky/assignment/internal/service"
)

// RewardHandler handles POST /reward and reward adjustment endpoints.
type RewardHandler struct {
	rewardService *service.RewardService
	log           *logrus.Logger
}

// NewRewardHandler creates a RewardHandler.
func NewRewardHandler(rewardService *service.RewardService, log *logrus.Logger) *RewardHandler {
	return &RewardHandler{
		rewardService: rewardService,
		log:           log,
	}
}

// GrantReward handles POST /reward.
func (h *RewardHandler) GrantReward(c *gin.Context) {
	var req models.RewardRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid_request", Message: err.Error()})
		return
	}

	headerIdemKey := c.GetHeader("Idempotency-Key")
	resp, err := h.rewardService.GrantReward(c.Request.Context(), req, headerIdemKey)
	if err != nil {
		respondError(c, h.log, err)
		return
	}

	status := http.StatusCreated
	if resp.IdempotentReplay {
		status = http.StatusOK
	}
	c.JSON(status, resp)
}

// AdjustReward handles POST /rewards/:rewardId/adjust.
func (h *RewardHandler) AdjustReward(c *gin.Context) {
	rewardID, err := uuid.Parse(c.Param("rewardId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid_reward_id", Message: "rewardId must be a valid UUID"})
		return
	}

	var req models.AdjustRewardRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid_request", Message: err.Error()})
		return
	}

	headerIdemKey := c.GetHeader("Idempotency-Key")
	resp, err := h.rewardService.AdjustReward(c.Request.Context(), rewardID, req, headerIdemKey)
	if err != nil {
		respondError(c, h.log, err)
		return
	}

	c.JSON(http.StatusOK, resp)
}

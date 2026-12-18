package handler

import (
	"database/sql"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/sirupsen/logrus"
	"github.com/stocky/assignment/internal/models"
	"github.com/stocky/assignment/internal/service"
)

// AdminHandler handles health checks, price refreshes, corporate actions, and internal ledger reporting.
type AdminHandler struct {
	db            *sql.DB
	priceService  *service.PriceService
	corpService   *service.CorporateActionService
	rewardService *service.RewardService
	log           *logrus.Logger
}

// NewAdminHandler creates an AdminHandler.
func NewAdminHandler(
	db *sql.DB,
	priceService *service.PriceService,
	corpService *service.CorporateActionService,
	rewardService *service.RewardService,
	log *logrus.Logger,
) *AdminHandler {
	return &AdminHandler{
		db:            db,
		priceService:  priceService,
		corpService:   corpService,
		rewardService: rewardService,
		log:           log,
	}
}

// Health handles GET /health.
func (h *AdminHandler) Health(c *gin.Context) {
	if err := h.db.PingContext(c.Request.Context()); err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"status": "unhealthy", "database": "down"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"status":    "ok",
		"database":  "connected",
		"timestamp": time.Now().UTC(),
	})
}

// ListStocks handles GET /stocks.
func (h *AdminHandler) ListStocks(c *gin.Context) {
	stocks, err := h.priceService.ListAllStocks(c.Request.Context())
	if err != nil {
		respondError(c, h.log, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"stocks": stocks})
}

// RefreshPrices handles POST /prices/refresh (manual trigger for the hourly price job).
func (h *AdminHandler) RefreshPrices(c *gin.Context) {
	updated, fallbacks, err := h.priceService.RefreshAllPrices(c.Request.Context())
	if err != nil {
		respondError(c, h.log, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"status":         "refreshed",
		"updated_count":  updated,
		"fallback_count": fallbacks,
		"refreshed_at":   time.Now().UTC(),
	})
}

// ExecuteCorporateAction handles POST /corporate-actions.
func (h *AdminHandler) ExecuteCorporateAction(c *gin.Context) {
	var req models.CorporateActionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid_request", Message: err.Error()})
		return
	}

	resp, err := h.corpService.Execute(c.Request.Context(), req)
	if err != nil {
		respondError(c, h.log, err)
		return
	}
	c.JSON(http.StatusOK, resp)
}

// LedgerSummary handles GET /internal/ledger/summary.
func (h *AdminHandler) LedgerSummary(c *gin.Context) {
	items, err := h.rewardService.GetLedgerSummary(c.Request.Context())
	if err != nil {
		respondError(c, h.log, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"accounts": items})
}

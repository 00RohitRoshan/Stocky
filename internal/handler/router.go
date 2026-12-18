package handler

import (
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/sirupsen/logrus"
	"github.com/stocky/assignment/internal/models"
)

// ErrorResponse is the standard JSON error payload.
type ErrorResponse struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

func respondError(c *gin.Context, log *logrus.Logger, err error) {
	switch {
	case errors.Is(err, models.ErrValidation):
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: "validation_error", Message: err.Error()})
	case errors.Is(err, models.ErrStockNotFound), errors.Is(err, models.ErrRewardNotFound):
		c.JSON(http.StatusNotFound, ErrorResponse{Error: "not_found", Message: err.Error()})
	case errors.Is(err, models.ErrIdempotencyConflict):
		c.JSON(http.StatusConflict, ErrorResponse{Error: "idempotency_conflict", Message: err.Error()})
	case errors.Is(err, models.ErrStockNotActive),
		errors.Is(err, models.ErrInsufficientBalance),
		errors.Is(err, models.ErrExcessAdjustment),
		errors.Is(err, models.ErrInvalidCorporateAct):
		c.JSON(http.StatusUnprocessableEntity, ErrorResponse{Error: "business_rule_violation", Message: err.Error()})
	default:
		log.WithError(err).Error("Unhandled internal server error")
		c.JSON(http.StatusInternalServerError, ErrorResponse{Error: "internal_error", Message: "an unexpected internal error occurred"})
	}
}

// LogrusMiddleware logs every HTTP request in structured JSON format using logrus.
func LogrusMiddleware(log *logrus.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		path := c.Request.URL.Path
		rawQuery := c.Request.URL.RawQuery

		c.Next()

		latency := time.Since(start)
		statusCode := c.Writer.Status()
		if rawQuery != "" {
			path = path + "?" + rawQuery
		}

		entry := log.WithFields(logrus.Fields{
			"status":     statusCode,
			"method":     c.Request.Method,
			"path":       path,
			"ip":         c.ClientIP(),
			"latency_ms": latency.Milliseconds(),
		})

		if len(c.Errors) > 0 {
			entry.WithField("errors", c.Errors.String()).Error("HTTP request failed")
			return
		}
		if statusCode >= 500 {
			entry.Error("HTTP request completed with server error")
		} else if statusCode >= 400 {
			entry.Warn("HTTP request completed with client error")
		} else {
			entry.Info("HTTP request completed")
		}
	}
}

// NewRouter wires all Gin routes and middleware.
func NewRouter(
	ginMode string,
	log *logrus.Logger,
	rewardHandler *RewardHandler,
	portfolioHandler *PortfolioHandler,
	adminHandler *AdminHandler,
) *gin.Engine {
	gin.SetMode(ginMode)

	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(LogrusMiddleware(log))

	// Health check
	r.GET("/health", adminHandler.Health)

	// Core Assignment Endpoints
	r.POST("/reward", rewardHandler.GrantReward)
	r.GET("/today-stocks/:userId", portfolioHandler.GetTodayStocks)
	r.GET("/historical-inr/:userId", portfolioHandler.GetHistoricalINR)
	r.GET("/stats/:userId", portfolioHandler.GetStats)
	r.GET("/portfolio/:userId", portfolioHandler.GetPortfolio)

	// Operational & Bonus Edge-Case Endpoints
	r.POST("/rewards/:rewardId/adjust", rewardHandler.AdjustReward)
	r.GET("/stocks", adminHandler.ListStocks)
	r.POST("/prices/refresh", adminHandler.RefreshPrices)
	r.POST("/corporate-actions", adminHandler.ExecuteCorporateAction)
	r.GET("/internal/ledger/summary", adminHandler.LedgerSummary)

	return r
}

package handler

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/sirupsen/logrus"
	"github.com/stocky/assignment/internal/service"
)

// PortfolioHandler handles user stock reward & portfolio valuation read endpoints.
type PortfolioHandler struct {
	portfolioService *service.PortfolioService
	log              *logrus.Logger
}

// NewPortfolioHandler creates a PortfolioHandler.
func NewPortfolioHandler(portfolioService *service.PortfolioService, log *logrus.Logger) *PortfolioHandler {
	return &PortfolioHandler{
		portfolioService: portfolioService,
		log:              log,
	}
}

// GetTodayStocks handles GET /today-stocks/:userId.
func (h *PortfolioHandler) GetTodayStocks(c *gin.Context) {
	userID := strings.TrimSpace(c.Param("userId"))
	if userID == "" {
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid_user_id", Message: "userId is required"})
		return
	}

	resp, err := h.portfolioService.GetTodayStocks(c.Request.Context(), userID)
	if err != nil {
		respondError(c, h.log, err)
		return
	}
	c.JSON(http.StatusOK, resp)
}

// GetHistoricalINR handles GET /historical-inr/:userId.
func (h *PortfolioHandler) GetHistoricalINR(c *gin.Context) {
	userID := strings.TrimSpace(c.Param("userId"))
	if userID == "" {
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid_user_id", Message: "userId is required"})
		return
	}

	resp, err := h.portfolioService.GetHistoricalINR(c.Request.Context(), userID)
	if err != nil {
		respondError(c, h.log, err)
		return
	}
	c.JSON(http.StatusOK, resp)
}

// GetStats handles GET /stats/:userId.
func (h *PortfolioHandler) GetStats(c *gin.Context) {
	userID := strings.TrimSpace(c.Param("userId"))
	if userID == "" {
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid_user_id", Message: "userId is required"})
		return
	}

	resp, err := h.portfolioService.GetStats(c.Request.Context(), userID)
	if err != nil {
		respondError(c, h.log, err)
		return
	}
	c.JSON(http.StatusOK, resp)
}

// GetPortfolio handles GET /portfolio/:userId.
func (h *PortfolioHandler) GetPortfolio(c *gin.Context) {
	userID := strings.TrimSpace(c.Param("userId"))
	if userID == "" {
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid_user_id", Message: "userId is required"})
		return
	}

	resp, err := h.portfolioService.GetPortfolio(c.Request.Context(), userID)
	if err != nil {
		respondError(c, h.log, err)
		return
	}
	c.JSON(http.StatusOK, resp)
}

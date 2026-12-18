package service

import (
	"context"
	"testing"

	"github.com/shopspring/decimal"
	"github.com/sirupsen/logrus"
)

func TestMockNSEPriceFeed_BoundedMovement(t *testing.T) {
	feed := NewMockNSEPriceFeed(0.0)
	base := decimal.RequireFromString("2500.0000")

	for i := 0; i < 20; i++ {
		p, err := feed.FetchPrice(context.Background(), "RELIANCE", base)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		minP := base.Mul(decimal.RequireFromString("0.9699"))
		maxP := base.Mul(decimal.RequireFromString("1.0301"))
		if p.LessThan(minP) || p.GreaterThan(maxP) {
			t.Fatalf("price %s out of expected +-3%% bounds [%s, %s]", p.String(), minP.String(), maxP.String())
		}
	}
}

func TestMockNSEPriceFeed_SimulatedFailureAndRetry(t *testing.T) {
	feed := NewMockNSEPriceFeed(1.0) // 100% failure
	svc := NewPriceService(nil, feed, logrus.New())

	_, err := svc.fetchWithRetry(context.Background(), "RELIANCE", decimal.NewFromInt(2500), 2)
	if err == nil {
		t.Fatalf("expected error when failure rate is 1.0")
	}
}

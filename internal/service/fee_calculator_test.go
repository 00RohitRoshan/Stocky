package service

import (
	"testing"

	"github.com/shopspring/decimal"
)

func TestCalculateIndiaEquityFees_StandardOrder(t *testing.T) {
	gross := decimal.RequireFromString("10000.0000")
	fees := CalculateIndiaEquityFees(gross)

	// Brokerage: 0.03% of 10000 = 3.0000
	if !fees.BrokerageINR.Equal(decimal.RequireFromString("3.0000")) {
		t.Fatalf("expected brokerage 3.0000, got %s", fees.BrokerageINR.String())
	}
	// STT: 0.10% of 10000 = 10.0000
	if !fees.STTINRExchange.Equal(decimal.RequireFromString("10.0000")) {
		t.Fatalf("expected STT 10.0000, got %s", fees.STTINRExchange.String())
	}

	expectedTotal := fees.BrokerageINR.Add(fees.STTINRExchange).Add(fees.GSTINR).Add(fees.RegulatoryFeesINR).Round(4)
	if !fees.TotalFeesINR.Equal(expectedTotal) {
		t.Fatalf("expected total fees %s, got %s", expectedTotal.String(), fees.TotalFeesINR.String())
	}
}

func TestCalculateIndiaEquityFees_BrokerageCap(t *testing.T) {
	gross := decimal.RequireFromString("1000000.0000")
	fees := CalculateIndiaEquityFees(gross)

	// 0.03% of 1,000,000 = 300, must be capped at 20.0000
	if !fees.BrokerageINR.Equal(decimal.RequireFromString("20.0000")) {
		t.Fatalf("expected brokerage capped at 20.0000, got %s", fees.BrokerageINR.String())
	}
}

func TestCalculateIndiaEquityFees_NonPositive(t *testing.T) {
	fees := CalculateIndiaEquityFees(decimal.Zero)
	if !fees.TotalFeesINR.IsZero() {
		t.Fatalf("expected zero fees for zero gross, got %s", fees.TotalFeesINR.String())
	}
}

package service

import (
	"github.com/shopspring/decimal"
	"github.com/stocky/assignment/internal/models"
)

var (
	brokerageRate   = decimal.RequireFromString("0.0003")   // 0.03%
	maxBrokerage    = decimal.RequireFromString("20.0000")  // ₹20 cap per execution
	sttRate         = decimal.RequireFromString("0.0010")   // 0.10% delivery STT
	exchangeTxnRate = decimal.RequireFromString("0.0000325") // 0.00325% NSE txn fee
	sebiRate        = decimal.RequireFromString("0.000001") // 0.0001% SEBI turnover fee
	stampDutyRate   = decimal.RequireFromString("0.00015")  // 0.015% stamp duty on buy
	gstRate         = decimal.RequireFromString("0.18")     // 18% GST on brokerage + exchange txn
)

// CalculateIndiaEquityFees computes brokerage, STT, GST, and regulatory fees in INR (4-decimal precision).
// These fees are borne internally by Stocky and recorded in the company's double-entry ledger.
func CalculateIndiaEquityFees(grossINR decimal.Decimal) models.FeeBreakdown {
	if !grossINR.IsPositive() {
		return models.FeeBreakdown{}
	}

	brokerage := grossINR.Mul(brokerageRate).Round(4)
	if brokerage.GreaterThan(maxBrokerage) {
		brokerage = maxBrokerage
	}

	stt := grossINR.Mul(sttRate).Round(4)
	exchangeTxn := grossINR.Mul(exchangeTxnRate).Round(4)
	sebiFee := grossINR.Mul(sebiRate).Round(4)
	stampDuty := grossINR.Mul(stampDutyRate).Round(4)

	regulatory := exchangeTxn.Add(sebiFee).Add(stampDuty).Round(4)
	gst := brokerage.Add(exchangeTxn).Mul(gstRate).Round(4)
	total := brokerage.Add(stt).Add(gst).Add(regulatory).Round(4)

	return models.FeeBreakdown{
		BrokerageINR:      brokerage,
		STTINRExchange:    stt,
		GSTINR:            gst,
		RegulatoryFeesINR: regulatory,
		TotalFeesINR:      total,
	}
}

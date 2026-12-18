package service

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func TestParsePositiveDecimal(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		scale   int32
		want    string
		wantErr bool
	}{
		{name: "quoted fractional", raw: `"1.250000"`, scale: 6, want: "1.25"},
		{name: "unquoted JSON number", raw: `0.123456`, scale: 6, want: "0.123456"},
		{name: "whole integer", raw: `5`, scale: 6, want: "5"},
		{name: "exceeds scale", raw: `"0.1234567"`, scale: 6, wantErr: true},
		{name: "zero rejected", raw: `"0"`, scale: 6, wantErr: true},
		{name: "negative rejected", raw: `"-1.5"`, scale: 6, wantErr: true},
		{name: "invalid string", raw: `"abc"`, scale: 6, wantErr: true},
		{name: "null rejected", raw: `null`, scale: 6, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParsePositiveDecimal(json.RawMessage(tc.raw), tc.scale)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for input %s, got %s", tc.raw, got.String())
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %s: %v", tc.raw, err)
			}
			wantDec := decimal.RequireFromString(tc.want)
			if !got.Equal(wantDec) {
				t.Fatalf("expected %s, got %s", wantDec.String(), got.String())
			}
		})
	}
}

func TestHashRewardPayloadDeterministic(t *testing.T) {
	ts := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	qty := decimal.RequireFromString("1.500000")

	h1 := hashRewardPayload("user_1", "RELIANCE", qty, "ONBOARDING", ts)
	h2 := hashRewardPayload("user_1", "RELIANCE", decimal.RequireFromString("1.5"), "ONBOARDING", ts)
	if h1 != h2 {
		t.Fatalf("expected identical hashes for equivalent quantities, got %s vs %s", h1, h2)
	}

	h3 := hashRewardPayload("user_1", "TCS", qty, "ONBOARDING", ts)
	if h1 == h3 {
		t.Fatalf("expected different hashes for different symbols")
	}
}

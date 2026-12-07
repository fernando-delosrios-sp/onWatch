package api

import "testing"

func floatPtr(v float64) *float64 { return &v }

func TestComputeOpenRouterBudget(t *testing.T) {
	cases := []struct {
		name                                string
		usage                               float64
		limit, rem                          *float64
		account                             *OpenRouterAccountCredits
		routingCap                          float64
		wantSource                          string
		wantUsage, wantLimit, wantRemaining float64
	}{
		{
			name: "account only",
			usage: 10, account: &OpenRouterAccountCredits{TotalCredits: 100, TotalUsage: 25},
			wantSource: "account", wantUsage: 25, wantLimit: 100, wantRemaining: 75,
		},
		{
			name: "key limit preferred over looser account",
			usage: 10, limit: floatPtr(50), rem: floatPtr(40),
			account: &OpenRouterAccountCredits{TotalCredits: 100, TotalUsage: 25},
			wantUsage: 10, wantLimit: 50, wantRemaining: 40,
		},
		{
			name: "monthly reset key preferred over lifetime account usage",
			usage: 12.34, limit: floatPtr(50), rem: floatPtr(50),
			account: &OpenRouterAccountCredits{TotalCredits: 100, TotalUsage: 25},
			wantUsage: 0, wantLimit: 50, wantRemaining: 50,
		},
		{
			name: "key limit preferred even when account looks tighter",
			usage: 0, limit: floatPtr(50), rem: floatPtr(50),
			account: &OpenRouterAccountCredits{TotalCredits: 30, TotalUsage: 29.484610795},
			wantUsage: 0, wantLimit: 50, wantRemaining: 50,
		},
		{
			name: "routing cap keeps key/cap meter",
			usage: 0, limit: floatPtr(15), rem: floatPtr(15),
			account: &OpenRouterAccountCredits{TotalCredits: 30, TotalUsage: 18.32},
			routingCap: 5,
			wantUsage: 0, wantLimit: 5, wantRemaining: 15,
		},
		{
			name: "routing cap with account and no key limit keeps account meter",
			usage: 10, account: &OpenRouterAccountCredits{TotalCredits: 30, TotalUsage: 26},
			routingCap: 5,
			wantSource: "account", wantUsage: 26, wantLimit: 30, wantRemaining: 4,
		},
		{
			name: "key limit without account",
			usage: 10, limit: floatPtr(50), rem: floatPtr(40),
			wantUsage: 10, wantLimit: 50, wantRemaining: 40,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ComputeOpenRouterBudget(tc.usage, tc.limit, tc.rem, tc.account, tc.routingCap)
			if got.Source != tc.wantSource {
				t.Fatalf("source=%q want %q", got.Source, tc.wantSource)
			}
			if got.Usage != tc.wantUsage || got.Limit != tc.wantLimit {
				t.Fatalf("usage/limit=%.6f/%.6f want %.6f/%.6f", got.Usage, got.Limit, tc.wantUsage, tc.wantLimit)
			}
			if diff := got.Remaining - tc.wantRemaining; diff > 1e-6 || diff < -1e-6 {
				t.Fatalf("remaining=%.9f want %.9f", got.Remaining, tc.wantRemaining)
			}
		})
	}
}

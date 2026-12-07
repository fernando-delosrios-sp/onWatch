package routing

import (
	"context"
	"testing"
	"time"
)

type mapProbeReader struct {
	readings map[string]ProbeReading
}

func (m mapProbeReader) ReadProbe(_ context.Context, p Pool, _ time.Time) ProbeReading {
	if r, ok := m.readings[p.ID]; ok {
		return r
	}
	return ProbeReading{ProbeStatus: "ok"}
}

func TestWaterfallSixBucketsAndSoonestExpiry(t *testing.T) {
	_, rs := openTestRoutingDB(t)
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	// Set explicit expiry dates on two pools in bucket 3 (allowance on pace) to verify soonest-expiring wins.
	expSoon := now.Add(5 * 24 * time.Hour)
	expLater := now.Add(15 * 24 * time.Hour)

	// Add two allowance pools to verify soonest-expiring wins inside bucket 3, plus a free pool for bucket 1.
	_ = rs.UpsertPool(Pool{
		ID: "free-test", DisplayName: "Free Test", Category: CategoryFree, Enabled: true,
		PaceSlack: 0.10, Weight: 100, ProbeSource: "feedback_health", UpdatedAt: now,
	})
	_ = rs.UpsertPool(Pool{
		ID: "allowance-soon", DisplayName: "Allowance Soon", Category: CategoryAllowance, Enabled: true,
		CapUSD: 15, ResetDay: 1, ResetCycle: "monthly", PaceSlack: 0.10, Weight: 50, ProbeSource: "manual",
		ExpiresAt: &expSoon, UpdatedAt: now,
	})
	_ = rs.UpsertPool(Pool{
		ID: "allowance-later", DisplayName: "Allowance Later", Category: CategoryAllowance, Enabled: true,
		CapUSD: 100, ResetDay: 1, ResetCycle: "monthly", PaceSlack: 0.10, Weight: 95, ProbeSource: "manual",
		ExpiresAt: &expLater, UpdatedAt: now,
	})

	probes := mapProbeReader{
		readings: map[string]ProbeReading{
			"free-test": {ProbeStatus: "ok"},
			// antigravity-3p on pace (bucket 2)
			"antigravity-3p": {
				ProbeStatus:   "ok",
				HasQuotaUsage: true,
				UsedShare:     0.20,
				ElapsedShare:  0.50,
				Windows:       []QuotaWindow{{Name: "3p-weekly", UsedShare: 0.20, ElapsedShare: 0.50}},
			},
			// antigravity-gemini ahead of pace (bucket 4)
			"antigravity-gemini": {
				ProbeStatus:   "ok",
				HasQuotaUsage: true,
				UsedShare:     0.85,
				ElapsedShare:  0.40,
				Windows:       []QuotaWindow{{Name: "gemini-weekly", UsedShare: 0.85, ElapsedShare: 0.40}},
			},
			// xai ahead of pace (bucket 4)
			"xai": {
				ProbeStatus:   "ok",
				HasQuotaUsage: true,
				UsedShare:     0.90,
				ElapsedShare:  0.50,
				Windows:       []QuotaWindow{{Name: "credits", UsedShare: 0.90, ElapsedShare: 0.50}},
			},
			// allowance-later on pace (bucket 3, later expiry)
			"allowance-later": {ProbeStatus: "ok", HasQuotaUsage: true, HasSpendData: true, SpentUSD: 20, LimitUSD: 100, UsedShare: 0.20, ElapsedShare: 0.55},
			// allowance-soon on pace (bucket 3, soonest expiry)
			"allowance-soon": {ProbeStatus: "ok", HasQuotaUsage: true, HasSpendData: true, SpentUSD: 2, LimitUSD: 15, UsedShare: 0.13, ElapsedShare: 0.55},
			// openrouter (bucket 3 allowance on pace)
			"openrouter": {ProbeStatus: "ok", HasQuotaUsage: true, HasSpendData: true, SpentUSD: 1, LimitUSD: 5, UsedShare: 0.20, ElapsedShare: 0.55},
		},
	}

	eng := NewEngine(rs, probes)
	ranked, err := eng.RankPools(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}

	// Verify monotonic bucket ordering 1 -> 2 -> 3 -> 4
	prevBucket := 0
	pos := map[string]int{}
	bucket := map[string]int{}
	for i, st := range ranked {
		if !st.Eligible {
			t.Fatalf("expected all pools eligible, got %s ineligible: %s", st.Pool.ID, st.IneligibleReason)
		}
		if st.WaterfallBucket < prevBucket {
			t.Fatalf("bucket order violated at %s: %d < %d", st.Pool.ID, st.WaterfallBucket, prevBucket)
		}
		prevBucket = st.WaterfallBucket
		pos[st.Pool.ID] = i
		bucket[st.Pool.ID] = st.WaterfallBucket
	}

	if pos["free-test"] != 0 {
		t.Fatalf("expected free-test rank #1, got %d", pos["free-test"]+1)
	}
	if bucket["openrouter"] != 3 {
		t.Fatalf("expected openrouter in allowance bucket 3, got %d", bucket["openrouter"])
	}
	if pos["allowance-soon"] >= pos["allowance-later"] {
		t.Fatalf("expected allowance-soon (soonest expiry) before allowance-later, got %d vs %d", pos["allowance-soon"], pos["allowance-later"])
	}
	if pos["allowance-later"] >= pos["antigravity-gemini"] {
		t.Fatalf("expected bucket 3 (allowance-later) before bucket 4 (antigravity-gemini)")
	}
	if pos["openrouter"] >= pos["antigravity-gemini"] {
		t.Fatalf("expected bucket 3 (openrouter allowance) before bucket 4 (antigravity-gemini)")
	}
}

func TestSelectRoutePerTierPiPreferenceAndOverride(t *testing.T) {
	_, rs := openTestRoutingDB(t)
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	probes := mapProbeReader{
		readings: map[string]ProbeReading{
			"antigravity-3p":     {ProbeStatus: "ok", HasQuotaUsage: true, UsedShare: 0.10, ElapsedShare: 0.50},
			"antigravity-gemini": {ProbeStatus: "ok", HasQuotaUsage: true, UsedShare: 0.15, ElapsedShare: 0.50},
			"xai":                {ProbeStatus: "ok", HasQuotaUsage: true, UsedShare: 0.15, ElapsedShare: 0.50},
			"openrouter":         {ProbeStatus: "ok", HasQuotaUsage: true, HasSpendData: true, SpentUSD: 0, LimitUSD: 5, UsedShare: 0, ElapsedShare: 0.55},
		},
	}

	eng := NewEngine(rs, probes)

	// 1. Combined harnesses (pi, antigravity, grok):
	//    - lightweight picks antigravity-gemini (bucket 2 subscription_on_pace, antigravity)
	//    - workhorse picks antigravity-3p (bucket 2 subscription_on_pace, weight 100, claude-sonnet-5-5)
	//    - frontier picks antigravity-3p (bucket 2, weight 100, native antigravity)
	resp, err := eng.SelectRoute(context.Background(), []string{"pi", "antigravity", "grok"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if resp.TierSelections[TierLightweight].Pool != "antigravity-gemini" {
		t.Fatalf("unexpected lightweight route: %+v", resp.TierSelections[TierLightweight])
	}
	if resp.TierSelections[TierWorkhorse].Pool != "antigravity-3p" || resp.TierSelections[TierWorkhorse].Harness != "antigravity" {
		t.Fatalf("unexpected workhorse route: %+v", resp.TierSelections[TierWorkhorse])
	}
	if resp.TierSelections[TierFrontier].Pool != "antigravity-3p" || resp.TierSelections[TierFrontier].Harness != "antigravity" {
		t.Fatalf("expected frontier antigravity-3p with native antigravity harness, got %+v", resp.TierSelections[TierFrontier])
	}
	if len(resp.Tiers[TierFrontier]) != 1 || resp.Tiers[TierFrontier][0].Status != "ready" {
		t.Fatalf("expected 1 ready frontier candidate, got %+v", resp.Tiers[TierFrontier])
	}

	// 1b. Pi-only harness: picks openrouter presets
	piResp, err := eng.SelectRoute(context.Background(), []string{"pi"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if piResp.TierSelections[TierFrontier].Pool != "openrouter" || piResp.TierSelections[TierFrontier].Harness != "pi" {
		t.Fatalf("expected pi-only frontier route on openrouter, got %+v", piResp.TierSelections[TierFrontier])
	}
	if piResp.Tiers[TierFrontier][0].Model != "@preset/google-frontier" {
		t.Fatalf("expected @preset/google-frontier first, got %+v", piResp.Tiers[TierFrontier][0])
	}

	// 2. Grok-only harness filters out pi-only and antigravity routes -> frontier picks xai
	grokResp, err := eng.SelectRoute(context.Background(), []string{"grok"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if grokResp.TierSelections[TierFrontier].Pool != "xai" || grokResp.TierSelections[TierFrontier].Harness != "grok" {
		t.Fatalf("expected grok-only frontier route, got %+v", grokResp.TierSelections[TierFrontier])
	}
}

func TestSelectRouteStickyPoolExcludeAndTier(t *testing.T) {
	_, rs := openTestRoutingDB(t)
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	probes := mapProbeReader{
		readings: map[string]ProbeReading{
			"openrouter": {ProbeStatus: "ok", HasQuotaUsage: true, HasSpendData: true, SpentUSD: 1, LimitUSD: 5, UsedShare: 0.20, ElapsedShare: 0.50},
			"xai":        {ProbeStatus: "ok", HasQuotaUsage: true, UsedShare: 0.90, ElapsedShare: 0.40},
		},
	}
	eng := NewEngine(rs, probes)

	// StickyPool=openrouter with tier=workhorse returns only workhorse and marks stickyPool=openrouter.
	resp, err := eng.SelectRouteWithOptions(context.Background(), RouteOptions{
		Harnesses:  []string{"pi"},
		Tier:       TierWorkhorse,
		StickyPool: "openrouter",
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StickyPool != "openrouter" {
		t.Fatalf("expected stickyPool openrouter, got %q", resp.StickyPool)
	}
	if len(resp.Tiers) != 1 || len(resp.Tiers[TierWorkhorse]) < 2 {
		t.Fatalf("expected workhorse candidates for openrouter, got %+v", resp.Tiers)
	}
	if resp.Tiers[TierWorkhorse][0].ID != "openrouter/@preset/google-workhorse" {
		t.Fatalf("expected openrouter/@preset/google-workhorse first candidate, got %+v", resp.Tiers[TierWorkhorse][0])
	}

	// Excluding openrouter/@preset/google-workhorse drops it from workhorse candidates.
	exclResp, err := eng.SelectRouteWithOptions(context.Background(), RouteOptions{
		Harnesses: []string{"pi"},
		Tier:      TierWorkhorse,
		Exclude:   []string{"openrouter/@preset/google-workhorse"},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(exclResp.Tiers[TierWorkhorse]) == 0 || exclResp.Tiers[TierWorkhorse][0].ID == "openrouter/@preset/google-workhorse" {
		t.Fatalf("expected openrouter/@preset/google-workhorse excluded, got %+v", exclResp.Tiers[TierWorkhorse])
	}

	// Ahead-of-pace sticky pool is still eligible and gets status="ahead".
	aheadResp, err := eng.SelectRouteWithOptions(context.Background(), RouteOptions{
		Harnesses:  []string{"pi", "grok"},
		Tier:       TierFrontier,
		StickyPool: "xai",
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if aheadResp.Tiers[TierFrontier][0].Status != "ahead" {
		t.Fatalf("expected status ahead for xai bucket 4, got %q", aheadResp.Tiers[TierFrontier][0].Status)
	}
}

func TestReserveEnforcement(t *testing.T) {
	_, rs := openTestRoutingDB(t)
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	pOR, _ := rs.GetPool("openrouter")
	pOR.CapUSD = 500
	pOR.ReserveUSD = 120
	_ = rs.UpsertPool(*pOR)

	eng := NewEngine(rs, mapProbeReader{
		readings: map[string]ProbeReading{
			// 390 spent + 120 reserve > 500 cap => reserve reached!
			"openrouter": {ProbeStatus: "ok", HasQuotaUsage: true, HasSpendData: true, SpentUSD: 390, LimitUSD: 500, UsedShare: 0.78, ElapsedShare: 0.55},
		},
	})
	ranked, err := eng.RankPools(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range ranked {
		if st.Pool.ID == "openrouter" {
			if st.Eligible {
				t.Fatalf("expected openrouter ineligible when reserve reached")
			}
			return
		}
	}
	t.Fatal("openrouter pool not found")
}

func TestExcludeFreeModelsAndPools(t *testing.T) {
	_, rs := openTestRoutingDB(t)
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	// Add a free pool and a free model inside openrouter to verify ExcludeFree strips both.
	_ = rs.UpsertPool(Pool{
		ID: "free-pool", DisplayName: "Free Pool", Category: CategoryFree, Enabled: true,
		PaceSlack: 0.10, Weight: 100, ProbeSource: "feedback_health", UpdatedAt: now,
	})
	_, _ = rs.UpsertModel(RouteModel{
		Tier: TierLightweight, PoolID: "free-pool", Harness: "pi", Provider: "nvidia",
		ModelID: "nvidia/nemotron-3.5-lightning:free", Billing: "free", Priority: 100, Enabled: true,
	})
	_, err := rs.UpsertModel(RouteModel{
		Tier:     TierLightweight,
		PoolID:   "openrouter",
		Harness:  "pi",
		Provider: "openrouter",
		ModelID:  "google/gemma-4-31b-it:free",
		Billing:  "free",
		Priority: 200,
		Enabled:  true,
	})
	if err != nil {
		t.Fatal(err)
	}

	probes := mapProbeReader{
		readings: map[string]ProbeReading{
			"free-pool":  {ProbeStatus: "ok"},
			"xai":        {ProbeStatus: "ok", HasQuotaUsage: true, UsedShare: 0.10, ElapsedShare: 0.50},
			"openrouter": {ProbeStatus: "ok", HasQuotaUsage: true, HasSpendData: true, SpentUSD: 1, LimitUSD: 5, UsedShare: 0.20, ElapsedShare: 0.50},
		},
	}
	eng := NewEngine(rs, probes)

	// Without ExcludeFree, free-pool wins lightweight.
	defaultResp, err := eng.SelectRouteWithOptions(context.Background(), RouteOptions{
		Harnesses: []string{"pi"},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if defaultResp.TierSelections[TierLightweight].Pool != "free-pool" {
		t.Fatalf("expected free-pool without ExcludeFree, got %s", defaultResp.TierSelections[TierLightweight].Pool)
	}

	// With ExcludeFree, free-pool and free models are omitted across all tiers (even if stickyPool="free-pool").
	paidResp, err := eng.SelectRouteWithOptions(context.Background(), RouteOptions{
		Harnesses:   []string{"pi"},
		StickyPool:  "free-pool",
		ExcludeFree: true,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if paidResp.StickyPool == "free-pool" {
		t.Fatalf("expected free-pool sticky pool not honored when ExcludeFree is true")
	}
	for _, tier := range AllTiers {
		sel := paidResp.TierSelections[tier]
		if sel.Pool == "nvidia-free" || sel.Category == CategoryFree {
			t.Fatalf("tier %s picked free pool %s when ExcludeFree is true", tier, sel.Pool)
		}
		for _, c := range paidResp.Tiers[tier] {
			if c.Billing == "free" || c.Overlay == "@preset/code-nvidia" {
				t.Fatalf("tier %s returned free candidate %+v", tier, c)
			}
			for _, u := range c.UnderlyingModels {
				if u == "google/gemma-4-31b-it:free" {
					t.Fatalf("tier %s retained free underlying model %s", tier, u)
				}
			}
		}
		for _, fb := range sel.Fallbacks {
			if fb.Pool == "nvidia-free" || fb.Category == CategoryFree {
				t.Fatalf("tier %s fallback included free pool %s", tier, fb.Pool)
			}
			for _, c := range fb.Candidates {
				if c.Billing == "free" {
					t.Fatalf("tier %s fallback included free candidate %+v", tier, c)
				}
			}
		}
	}
}

func TestInnerWindowPacing(t *testing.T) {
	_, rs := openTestRoutingDB(t)
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	// Test: Antigravity has weekly window on pace (20% used, 50% elapsed) but 5h inner window ahead of pace (90% used, 20% elapsed).
	// Engine must detect inner window pacing and mark OnPace = false, moving pool from bucket 2 to bucket 4.
	pAgy, _ := rs.GetPool("antigravity-gemini")
	status := EvaluatePoolStatus(*pAgy, PoolHealth{HealthScore: 100}, ProbeReading{
		ProbeStatus:   "ok",
		HasQuotaUsage: true,
		UsedShare:     0.20,
		ElapsedShare:  0.50,
		Windows: []QuotaWindow{
			{Name: "gemini-5h", UsedShare: 0.90, ElapsedShare: 0.20, WindowHours: 5},
			{Name: "gemini-weekly", UsedShare: 0.20, ElapsedShare: 0.50, WindowHours: 168},
		},
	}, now)

	if status.OnPace {
		t.Fatalf("expected pool to be ahead of pace due to 5h inner window, but got OnPace=true")
	}
	if status.WaterfallBucket != 4 {
		t.Fatalf("expected bucket 4 (subscription_ahead), got %d (%s)", status.WaterfallBucket, status.BucketLabel)
	}
}


package routing

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func TestT3ProviderDiscoveryAndDirectRouting(t *testing.T) {
	dir := t.TempDir()
	t3Path := filepath.Join(dir, "settings.json")
	settingsJSON := `{
  "providerInstances": {
    "antigravity": {
      "driver": "antigravity",
      "displayName": "Antigravity",
      "enabled": true
    },
    "cursor": {
      "driver": "cursor",
      "displayName": "Grok Build SailPoint",
      "enabled": true
    },
    "grok": {
      "driver": "cursor",
      "displayName": "Grok Build",
      "enabled": true
    },
    "pi": {
      "driver": "pi",
      "displayName": "Pi",
      "enabled": true
    },
    "claudeAgent": {
      "driver": "claudeAgent",
      "enabled": false
    }
  }
}`
	if err := os.WriteFile(t3Path, []byte(settingsJSON), 0o600); err != nil {
		t.Fatalf("write t3 settings: %v", err)
	}

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	rs, err := NewStore(db)
	if err != nil {
		t.Fatal(err)
	}
	rs.SetT3SettingsPath(t3Path)

	all, err := rs.ListT3Providers(false)
	if err != nil {
		t.Fatalf("ListT3Providers: %v", err)
	}
	if len(all) != 5 {
		t.Fatalf("expected 5 providers, got %d: %+v", len(all), all)
	}

	enabled, err := rs.ListT3Providers(true)
	if err != nil {
		t.Fatalf("ListT3Providers enabled: %v", err)
	}
	if len(enabled) != 4 {
		t.Fatalf("expected 4 enabled providers, got %d: %+v", len(enabled), enabled)
	}
	for _, p := range enabled {
		if !p.Enabled {
			t.Fatalf("enabled-only list returned disabled provider: %+v", p)
		}
	}

	byID := make(map[string]T3ProviderInstance, len(all))
	for _, p := range all {
		byID[p.ID] = p
	}
	if byID["cursor"].DisplayName != "Grok Build SailPoint" || byID["cursor"].Driver != "cursor" || !byID["cursor"].Enabled {
		t.Fatalf("unexpected cursor provider: %+v", byID["cursor"])
	}
	if byID["claudeAgent"].Enabled {
		t.Fatalf("expected claudeAgent disabled from T3")
	}

	if id, ok := rs.ResolveT3Provider("cursor"); !ok || id != "cursor" {
		t.Fatalf("ResolveT3Provider(cursor)=%q,%v", id, ok)
	}
	if _, ok := rs.ResolveT3Provider("claudeAgent"); ok {
		t.Fatalf("expected disabled T3 provider claudeAgent to resolve as disabled")
	}

	if _, err := rs.UpsertModel(RouteModel{
		Tier:     TierWorkhorse,
		PoolID:   "xai",
		Harness:  "cursor",
		Provider: "xai",
		ModelID:  "grok-4.7-build-fast",
		Enabled:  true,
	}); err != nil {
		t.Fatalf("UpsertModel: %v", err)
	}

	eng := NewEngine(rs, mapProbeReader{
		readings: map[string]ProbeReading{
			"xai": {ProbeStatus: "ok", HasQuotaUsage: true, UsedShare: 0.1, ElapsedShare: 0.5},
		},
	})
	resp, err := eng.SelectRoute(context.Background(), []string{"cursor"}, time.Now().UTC())
	if err != nil {
		t.Fatalf("SelectRoute: %v", err)
	}
	if sel := resp.TierSelections[TierWorkhorse]; !sel.Available || sel.Harness != "cursor" {
		t.Fatalf("expected direct T3 provider cursor, got %+v", sel)
	}

	disabledResp, err := eng.SelectRoute(context.Background(), []string{"claudeAgent"}, time.Now().UTC())
	if err != nil {
		t.Fatalf("SelectRoute disabled: %v", err)
	}
	if sel := disabledResp.TierSelections[TierWorkhorse]; sel.Available {
		t.Fatalf("expected no route for disabled T3 provider, got %+v", sel)
	}
}

func TestMigrateRemovesDeprecatedPoolsAndRenamesOpenRouter(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Seed legacy schema/rows before NewStore runs migrate()
	_, err = db.Exec(`
		CREATE TABLE routing_pools (
			id TEXT PRIMARY KEY,
			display_name TEXT NOT NULL,
			category TEXT NOT NULL,
			enabled INTEGER NOT NULL DEFAULT 1,
			cap_usd REAL NOT NULL DEFAULT 0,
			reserve_usd REAL NOT NULL DEFAULT 0,
			spent_usd REAL NOT NULL DEFAULT 0,
			reset_day INTEGER NOT NULL DEFAULT 0,
			reset_cycle TEXT NOT NULL DEFAULT 'monthly',
			inner_window_hours INTEGER NOT NULL DEFAULT 0,
			expires_at TEXT,
			window_hours INTEGER NOT NULL DEFAULT 0,
			pace_slack REAL NOT NULL DEFAULT 0.10,
			weight INTEGER NOT NULL DEFAULT 100,
			probe_source TEXT NOT NULL DEFAULT 'manual',
			cycle_start TEXT,
			routing_provider TEXT NOT NULL DEFAULT '',
			input_cost_per_1m REAL NOT NULL DEFAULT 0,
			output_cost_per_1m REAL NOT NULL DEFAULT 0,
			notes TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL
		);
		CREATE TABLE routing_pool_health (
			pool_id TEXT PRIMARY KEY,
			cooldown_until TEXT,
			consecutive_errors INTEGER NOT NULL DEFAULT 0,
			last_429_at TEXT,
			last_bad_at TEXT,
			last_ok_at TEXT,
			avg_ttft_ms REAL NOT NULL DEFAULT 0,
			error_rate REAL NOT NULL DEFAULT 0,
			health_score REAL NOT NULL DEFAULT 100,
			last_reason TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL,
			FOREIGN KEY (pool_id) REFERENCES routing_pools(id) ON DELETE CASCADE
		);
		INSERT INTO routing_pools (id, display_name, category, enabled, probe_source, updated_at) VALUES
			('openrouter-payg', 'OpenRouter PAYG', 'payg', 1, 'openrouter', '2026-01-01T00:00:00Z'),
			('antigravity-argon', 'Antigravity Argon', 'subscription', 1, 'antigravity_argon', '2026-01-01T00:00:00Z'),
			('claude', 'Claude Subscription', 'subscription', 1, 'anthropic', '2026-01-01T00:00:00Z'),
			('codex', 'Codex / ChatGPT', 'subscription', 1, 'codex', '2026-01-01T00:00:00Z'),
			('cursor', 'Cursor', 'allowance', 1, 'cursor', '2026-01-01T00:00:00Z');
		INSERT INTO routing_pool_health (pool_id, health_score, updated_at) VALUES
			('openrouter-payg', 100, '2026-01-01T00:00:00Z');
	`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA foreign_keys=ON`); err != nil {
		t.Fatal(err)
	}

	rs, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	pools, err := rs.ListPools()
	if err != nil {
		t.Fatal(err)
	}
	if len(pools) != 1 || pools[0].ID != "openrouter" {
		t.Fatalf("expected only renamed 'openrouter' pool, got %+v", pools)
	}
	if pools[0].Category != CategoryAllowance {
		t.Fatalf("expected openrouter category allowance, got %q", pools[0].Category)
	}
	var healthPool string
	if err := db.QueryRow(`SELECT pool_id FROM routing_pool_health`).Scan(&healthPool); err != nil {
		t.Fatalf("health row: %v", err)
	}
	if healthPool != "openrouter" {
		t.Fatalf("expected health pool_id openrouter, got %q", healthPool)
	}
}

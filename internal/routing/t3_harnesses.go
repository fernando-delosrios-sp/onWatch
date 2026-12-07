package routing

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// T3ProviderInstance represents a provider instance entry in local T3 settings.json.
type T3ProviderInstance struct {
	ID          string `json:"id"`
	Driver      string `json:"driver"`
	DisplayName string `json:"display_name"`
	Enabled     bool   `json:"enabled"`
}

type t3SettingsFile struct {
	ProviderInstances map[string]struct {
		Driver      string `json:"driver"`
		DisplayName string `json:"displayName"`
		Enabled     *bool  `json:"enabled"`
	} `json:"providerInstances"`
}

// DefaultT3SettingsPath returns the default local T3 Code settings.json path.
func DefaultT3SettingsPath() string {
	if p := strings.TrimSpace(os.Getenv("T3_SETTINGS_PATH")); p != "" {
		return p
	}
	if dir := strings.TrimSpace(os.Getenv("T3_USERDATA_DIR")); dir != "" {
		return filepath.Join(dir, "settings.json")
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".t3", "userdata", "settings.json")
}

// DiscoverT3ProviderInstances reads providerInstances from a local T3 settings.json file.
// Returns nil, nil if the file does not exist.
func DiscoverT3ProviderInstances(settingsPath string) ([]T3ProviderInstance, error) {
	if strings.TrimSpace(settingsPath) == "" {
		return nil, nil
	}
	data, err := os.ReadFile(settingsPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read t3 settings: %w", err)
	}
	var parsed t3SettingsFile
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, fmt.Errorf("parse t3 settings: %w", err)
	}
	if len(parsed.ProviderInstances) == 0 {
		return nil, nil
	}
	out := make([]T3ProviderInstance, 0, len(parsed.ProviderInstances))
	for id, inst := range parsed.ProviderInstances {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		enabled := true
		if inst.Enabled != nil {
			enabled = *inst.Enabled
		}
		displayName := strings.TrimSpace(inst.DisplayName)
		if displayName == "" {
			displayName = id
		}
		out = append(out, T3ProviderInstance{
			ID:          id,
			Driver:      strings.TrimSpace(inst.Driver),
			DisplayName: displayName,
			Enabled:     enabled,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Enabled != out[j].Enabled {
			return out[i].Enabled
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// ListT3Providers returns local T3 providerInstances. When enabledOnly is true, disabled
// instances are omitted. T3 is the source of truth; nothing is persisted or linked.
func (s *Store) ListT3Providers(enabledOnly bool) ([]T3ProviderInstance, error) {
	if s == nil {
		return nil, nil
	}
	instances, err := DiscoverT3ProviderInstances(s.t3SettingsPath)
	if err != nil {
		return nil, err
	}
	if !enabledOnly || len(instances) == 0 {
		return instances, nil
	}
	out := make([]T3ProviderInstance, 0, len(instances))
	for _, inst := range instances {
		if inst.Enabled {
			out = append(out, inst)
		}
	}
	return out, nil
}

// ResolveT3Provider checks a route-model / caller provider ID against local T3.
// If T3 settings are missing or empty (tests, headless), the input is accepted as enabled.
// Otherwise the ID must match a T3 providerInstance; enabled reflects T3 state.
func (s *Store) ResolveT3Provider(name string) (string, bool) {
	norm := strings.TrimSpace(name)
	if norm == "" {
		return "", false
	}
	if s == nil {
		return norm, true
	}
	instances, err := DiscoverT3ProviderInstances(s.t3SettingsPath)
	if err != nil || len(instances) == 0 {
		return norm, true
	}
	for _, inst := range instances {
		if strings.EqualFold(inst.ID, norm) {
			return inst.ID, inst.Enabled
		}
	}
	// Unknown to T3: still pass through so catalog entries remain usable.
	return norm, true
}

package providers

import (
	"encoding/json"
	"fmt"
)

// CapabilityConfig is one row of the config-driven routing table: primary plus the degrade chain fallbacks[]
// (architecture: docs/architecture.md, "Provider governance").
//
//   - Primary   preferred Provider name; empty = not configured.
//   - Fallbacks degrade chain, tried in order (runtime hot reload and the breaker have existed since batch 7).
//   - Disabled  explicitly closed; answers COMMON_CAPABILITY_DISABLED just like an unconfigured domain.
type CapabilityConfig struct {
	Primary   string   `json:"primary,omitempty"`
	Fallbacks []string `json:"fallbacks,omitempty"`
	Disabled  bool     `json:"disabled,omitempty"`
}

// Config is the routing table: capability domain -> Provider chain config. nil = nothing configured (every capability degrades).
type Config map[Capability]CapabilityConfig

// LoadConfig parses the JSON routing table, for example:
//
//	{"announcements":{"primary":"herald","fallbacks":["custom"]},"payments":{"disabled":true}}
//
// An unknown capability domain or an empty Provider name is an error (guards against a mistyped config key failing silently).
func LoadConfig(data []byte) (Config, error) {
	var raw map[string]CapabilityConfig
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("providers: 解析路由表: %w", err)
	}
	known := make(map[Capability]bool, len(AllCapabilities()))
	for _, c := range AllCapabilities() {
		known[c] = true
	}
	cfg := make(Config, len(raw))
	for name, cc := range raw {
		cap := Capability(name)
		if !known[cap] {
			return nil, fmt.Errorf("providers: 未知能力域 %q", name)
		}
		if cc.Disabled {
			// Explicitly disabled needs no primary (the disabled state needs no provider).
			cfg[cap] = cc
			continue
		}
		if cc.Primary == "" && len(cc.Fallbacks) == 0 {
			// An empty config is meaningless and counts as not configured (equivalent to the key being absent).
			continue
		}
		if cc.Primary == "" {
			return nil, fmt.Errorf("providers: 能力域 %q 有 fallbacks 但缺 primary", name)
		}
		for i, fb := range cc.Fallbacks {
			if fb == "" {
				return nil, fmt.Errorf("providers: 能力域 %q 的 fallbacks[%d] 为空", name, i)
			}
		}
		cfg[cap] = cc
	}
	return cfg, nil
}

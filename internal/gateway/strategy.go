// Package gateway provides a small model-aware OpenAI-compatible HTTP proxy
// for edge tool calling: native tools for models with native tool templates,
// constrained JSON for non-native models, with schema validation and repair.
package gateway

import "strings"

// Strategy controls how tool definitions are presented to the upstream model.
type Strategy string

const (
	StrategyNative          Strategy = "native"
	StrategyConstrainedJSON Strategy = "constrained_json"
	StrategyAdaptedText     Strategy = "adapted_text"
)

// SelectStrategy returns the default output strategy for a model name.
// Models with native tool templates (Qwen, LFM3, Gemma 4, Granite 4.x) use the
// native tools API. SmolLM and other tiny models without native tool templates
// use constrained JSON. Unknown models default to native.
func SelectStrategy(model string) Strategy {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" {
		return StrategyNative
	}
	if strings.Contains(m, "smol") {
		return StrategyConstrainedJSON
	}
	for _, key := range []string{
		"qwen3.5", "qwen3-", "qwen2.5", "qwen35", "qwen",
		"lfm3", "lfm2.5", "lfm2",
		"gemma-4", "gemma4", "gemma-3", "gemma3",
		"granite-4", "granite4", "granite",
		"llama-3", "llama3",
	} {
		if strings.Contains(m, key) {
			return StrategyNative
		}
	}
	return StrategyNative
}

// ParseStrategy validates a configured strategy or "auto".
func ParseStrategy(s string) (Strategy, bool, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "auto":
		return "", true, nil
	case string(StrategyNative):
		return StrategyNative, false, nil
	case string(StrategyConstrainedJSON):
		return StrategyConstrainedJSON, false, nil
	case string(StrategyAdaptedText):
		return StrategyAdaptedText, false, nil
	default:
		return "", false, &StrategyError{s: s}
	}
}

// StrategyError reports an unknown strategy name.
type StrategyError struct{ s string }

func (e *StrategyError) Error() string { return "unknown strategy: " + e.s }

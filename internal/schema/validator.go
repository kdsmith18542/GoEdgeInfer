package schema

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strings"
)

// ValidateArguments validates a decoded JSON argument object against a JSON
// Schema subset used by MCP/OpenAI tool definitions.
func ValidateArguments(args map[string]any, schema Schema) error {
	return validateValue(args, map[string]any(schema), "$")
}

func validateValue(v any, sch map[string]any, path string) error {
	if len(sch) == 0 {
		return nil
	}
	if anyOf, ok := sch["anyOf"].([]any); ok && len(anyOf) > 0 {
		if !matchesAny(v, anyOf) {
			return fmt.Errorf("%s: does not match anyOf", path)
		}
	}
	if oneOf, ok := sch["oneOf"].([]any); ok && len(oneOf) > 0 {
		if !matchesAny(v, oneOf) {
			return fmt.Errorf("%s: does not match oneOf", path)
		}
	}
	if enum, ok := sch["enum"].([]any); ok && len(enum) > 0 {
		matched := false
		for _, e := range enum {
			if jsonEqual(v, e) {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("%s: %v not in enum %v", path, v, enum)
		}
	}
	if typ, ok := sch["type"]; ok {
		if !matchesType(v, typ) {
			return fmt.Errorf("%s: expected type %v, got %T", path, typ, v)
		}
	}
	if obj, ok := v.(map[string]any); ok {
		if props, ok := sch["properties"].(map[string]any); ok {
			if req, ok := schemaStrings(sch["required"]); ok {
				for _, r := range req {
					if _, exists := obj[r]; !exists {
						return fmt.Errorf("%s: missing required argument %q", path, r)
					}
				}
			}
			if ap, exists := sch["additionalProperties"]; exists {
				if allowed, ok := ap.(bool); ok && !allowed {
					for k := range obj {
						if _, known := props[k]; !known {
							return fmt.Errorf("%s: unexpected argument %q", path, k)
						}
					}
				}
			}
			keys := make([]string, 0, len(props))
			for k := range props {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				val, exists := obj[k]
				if !exists {
					continue
				}
				ps, _ := props[k].(map[string]any)
				if ps == nil {
					continue
				}
				if err := validateValue(val, ps, path+"."+k); err != nil {
					return err
				}
			}
		}
	}
	if arr, ok := v.([]any); ok {
		if items, ok := sch["items"].(map[string]any); ok {
			for i, item := range arr {
				if err := validateValue(item, items, fmt.Sprintf("%s[%d]", path, i)); err != nil {
					return err
				}
			}
		}
		if minLen, ok := intValue(sch["minItems"]); ok && len(arr) < minLen {
			return fmt.Errorf("%s: expected at least %d items", path, minLen)
		}
		if maxLen, ok := intValue(sch["maxItems"]); ok && len(arr) > maxLen {
			return fmt.Errorf("%s: expected at most %d items", path, maxLen)
		}
	}
	if s, ok := v.(string); ok {
		if minLen, ok := intValue(sch["minLength"]); ok && len([]rune(s)) < minLen {
			return fmt.Errorf("%s: string shorter than %d", path, minLen)
		}
	}
	return nil
}

func matchesAny(v any, opts []any) bool {
	for _, opt := range opts {
		m, ok := opt.(map[string]any)
		if ok && validateValue(v, m, "$") == nil {
			return true
		}
	}
	return false
}

func matchesType(v any, typ any) bool {
	switch t := typ.(type) {
	case string:
		return matchesSingleType(v, t)
	case []any:
		for _, x := range t {
			if s, ok := x.(string); ok && matchesSingleType(v, s) {
				return true
			}
		}
	}
	return true
}

func matchesSingleType(v any, t string) bool {
	switch t {
	case "object":
		_, ok := v.(map[string]any)
		return ok
	case "array":
		_, ok := v.([]any)
		if ok {
			return true
		}
		// allow typed slices from Go callers/tests
		rv := reflect.ValueOf(v)
		return rv.IsValid() && (rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array)
	case "string":
		_, ok := v.(string)
		return ok
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "null":
		return v == nil
	case "number":
		return isNumber(v)
	case "integer":
		switch n := v.(type) {
		case json.Number:
			if _, err := n.Int64(); err == nil {
				return true
			}
			f, err := n.Float64()
			return err == nil && math.Trunc(f) == f
		case float64:
			return math.Trunc(n) == n
		case float32:
			return math.Trunc(float64(n)) == float64(n)
		case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
			return true
		}
		return false
	}
	return true
}

func isNumber(v any) bool {
	switch v.(type) {
	case json.Number, float64, float32, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return true
	}
	return false
}

func schemaStrings(v any) ([]string, bool) {
	switch x := v.(type) {
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out, true
	case []string:
		return x, true
	}
	return nil, false
}

func intValue(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case json.Number:
		i, err := n.Int64()
		if err == nil {
			return int(i), true
		}
	}
	return 0, false
}

func jsonEqual(a, b any) bool {
	if isNumber(a) && isNumber(b) {
		af, aok := toFloat(a)
		bf, bok := toFloat(b)
		return aok && bok && af == bf
	}
	return reflect.DeepEqual(a, b)
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}

// SummaryError formats validation errors compactly.
func SummaryError(err error) string {
	if err == nil {
		return ""
	}
	return strings.TrimSpace(err.Error())
}

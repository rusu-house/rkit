package core

import (
	"encoding/json"
	"strings"
)

// Records hold untyped JSON. These readers return a zero value for a missing
// field or an unexpected type, so callers can follow nested fields directly.

func Obj(v any) map[string]any { m, _ := v.(map[string]any); return m }
func Array(v any) []any        { a, _ := v.([]any); return a }
func Str(v any) string         { s, _ := v.(string); return s }

func At(v any, path ...string) any {
	for _, key := range path {
		v = Obj(v)[key]
	}
	return v
}

func Int(v any, missing int64) int64 {
	switch n := v.(type) {
	case int:
		return int64(n)
	case int64:
		return n
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return i
		}
	}
	return missing
}

// Truth treats empty strings, lists and objects, and zero, as unset.
func Truth(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	case json.Number:
		n, _ := x.Float64()
		return n != 0
	case int, int64:
		return Int(v, 0) != 0
	}
	return true
}

func Compact(v any) string {
	data, _ := EncodeJSON(v, false)
	return strings.TrimSpace(string(data))
}

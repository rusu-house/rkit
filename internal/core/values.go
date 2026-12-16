package core

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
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
	case string:
		if i, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64); err == nil {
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

func SortedKeys[T any](m map[string]T) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func Digest(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

func Clip(text string, n int) string {
	for i := range text {
		if n == 0 {
			return text[:i]
		}
		n--
	}
	return text
}

// ToolOutput joins the text fields that hosts use for a finished tool call.
func ToolOutput(event map[string]any) string {
	result := event["tool_response"]
	fields := []any{result}
	for _, key := range []string{"stdout", "stderr", "output", "error"} {
		fields = append(fields, Obj(result)[key])
	}
	var parts []string
	for _, field := range append(fields, event["error"]) {
		if text, ok := field.(string); ok {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n")
}

package pr

import (
	"ai-harness/internal/core"
	"encoding/json"
	"os"
	"strings"
)

type object = map[string]any

func obj(v any) object  { x, _ := v.(object); return x }
func str(v any) string  { x, _ := v.(string); return x }
func array(v any) []any { x, _ := v.([]any); return x }
func at(v any, path ...string) any {
	for _, k := range path {
		v = obj(v)[k]
	}
	return v
}
func number(v any, def int64) int64 {
	switch n := v.(type) {
	case int:
		return int64(n)
	case int64:
		return n
	case json.Number:
		if val, err := n.Int64(); err == nil {
			return val
		}
	}
	return def
}
func compact(v any) string {
	data, _ := core.EncodeJSON(v, false)
	return strings.TrimSpace(string(data))
}
func clip(text string, n int) string {
	for i := range text {
		if n == 0 {
			return text[:i]
		}
		n--
	}
	return text
}
func fallback(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
func emit(v any, pretty bool) {
	data, err := core.EncodeJSON(v, pretty)
	if err == nil {
		_, _ = os.Stdout.Write(data)
	}
}

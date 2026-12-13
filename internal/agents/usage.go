package agents

import (
	"bytes"
	"encoding/json"
	"rkit/internal/core"
)

// Count completed turns. Cached Codex input is a subset of input, whereas
// Claude reports cache reads and writes separately. Do not infer a price.
func nativeUsage(kind string, data []byte, incomplete bool) object {
	unknown := object{"tokens": nil, "cost_usd": nil}
	if incomplete {
		return unknown
	}
	var total int64
	var price any
	turns := 0
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte{'\n'}) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		raw, e := core.DecodeJSON(line)
		if e != nil {
			return unknown
		}
		row, _ := raw.(object)
		if kind == "codex" && row["type"] != "turn.completed" {
			continue
		}
		if kind == "claude" && row["type"] != "result" {
			continue
		}
		if kind != "claude" && kind != "codex" {
			return unknown
		}
		turns++
		u, _ := row["usage"].(object)
		keys := []string{"input_tokens", "output_tokens"}
		if kind == "claude" {
			if turns > 1 {
				return unknown
			}
			for _, k := range []string{"cache_creation_input_tokens", "cache_read_input_tokens"} {
				if _, ok := u[k]; ok {
					keys = append(keys, k)
				}
			}
			if v, ok := row["total_cost_usd"].(json.Number); ok {
				if n, e := v.Float64(); e == nil && n >= 0 && n <= 1e9 {
					price = n
				}
			}
		}
		for _, key := range keys {
			v, _ := u[key].(json.Number)
			n, e := v.Int64()
			if e != nil || n < 0 || n > 1e12 {
				return unknown
			}
			total += n
		}
	}
	if turns == 0 {
		return unknown
	}
	return object{"tokens": total, "cost_usd": price}
}

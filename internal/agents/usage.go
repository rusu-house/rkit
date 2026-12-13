package agents

import (
	"bytes"
	"encoding/json"
	"rkit/internal/core"
)

// Per-turn events include cache reads in the input count. Single result
// events report cache reads and writes separately. Never infer a price.
func nativeUsage(kind string, data []byte, incomplete bool) object {
	unknown := object{"tokens": nil, "cost_usd": nil}
	host, err := workers.Require(kind)
	if incomplete || err != nil || host.usageEvent == "" {
		return unknown
	}
	var total int64
	var price any
	turns := 0
	lines := [][]byte{data}
	if host.usageEvent != "result" {
		lines = bytes.Split(bytes.TrimSpace(data), []byte{'\n'})
	}
	for _, line := range lines {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		raw, e := core.DecodeJSON(line)
		if e != nil {
			return unknown
		}
		row, _ := raw.(object)
		if row["type"] != host.usageEvent {
			continue
		}
		turns++
		u, _ := row["usage"].(object)
		keys := []string{"input_tokens", "output_tokens"}
		if host.usageEvent == "result" {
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
				return object{"tokens": nil, "cost_usd": price}
			}
			total += n
		}
	}
	if turns == 0 {
		return unknown
	}
	return object{"tokens": total, "cost_usd": price}
}

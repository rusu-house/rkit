package worker

import "testing"

func TestUsage(t *testing.T) {
	c := nativeUsage("codex", []byte(`{"type":"turn.completed","usage":{"input_tokens":10,"cached_input_tokens":8,"output_tokens":5}}
{"type":"turn.completed","usage":{"input_tokens":12,"output_tokens":3}}`), false)
	if c["tokens"] != int64(30) || c["cost_usd"] != nil {
		t.Fatal(c)
	}
	a := nativeUsage("claude", []byte(`{"type":"result","total_cost_usd":0.75,"usage":{"input_tokens":2,"cache_read_input_tokens":3,"output_tokens":1}}`), false)
	if a["tokens"] != int64(6) || a["cost_usd"] != 0.75 {
		t.Fatal(a)
	}
	for _, v := range []string{"bad", "{}", `{"type":"turn.completed","usage":{"input_tokens":2}}`} {
		if nativeUsage("codex", []byte(v), false)["tokens"] != nil {
			t.Fatal(v)
		}
	}
}

func TestUsagePartial(t *testing.T) {
	for _, data := range []string{`{
 "type":"result","total_cost_usd":0.75,
 "usage":{"input_tokens":2}
 }`, `{"type":"result","total_cost_usd":0.75}`} {
		if got := nativeUsage("claude", []byte(data), false); got["tokens"] != nil || got["cost_usd"] != 0.75 {
			t.Fatal(got)
		}
	}
}

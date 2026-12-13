package agents

import "testing"

func TestProviderFailure(t *testing.T) {
	for _, sample := range []struct {
		out, diagnostic string
		want            error
	}{
		{`{"type":"error","status":503}`, "", ErrTemporary},
		{`{"type":"turn.failed","error":{"status_code":502}}`, "", ErrTemporary},
		{`{"type":"turn.failed","error":{"code":"rate_limit_exceeded"}}`, "", errRateLimit},
		{`{"type":"error","status":503}
{"type":"error","status":429}`, "", errRateLimit},
		{`{"type":"result","is_error":true,"result":"Usage limit reached"}`, "", errRateLimit},
		{`{"type":"error","status":503}`, "HTTP 429", errRateLimit},
		{`{"type":"item.completed","message":"Service unavailable","status":503}`, "", nil},
		{`{"type":"error","message":"403 Forbidden"}`, "", nil},
	} {
		if got := providerFailure([]byte(sample.out), []byte(sample.diagnostic)); got != sample.want {
			t.Fatalf("%s: %v", sample.out, got)
		}
	}
}

package worker

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

var errRateLimit = errors.New("Agent usage limit reached. Wait for quota before retrying")

// Diagnostics may contain private data. Only fixed categories leave this
// function. A quota signal takes precedence over any temporary error.
func providerFailure(data, stderr []byte) error {
	if quotaMessage(string(stderr)) {
		return errRateLimit
	}
	var transient, denied bool
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		var row struct {
			Type                                 string
			IsError                              bool `json:"is_error"`
			Status, Code, Error, Message, Result any
			StatusCode                           any `json:"status_code"`
		}
		if json.Unmarshal(line, &row) != nil || !(row.Type == "error" || row.Type == "turn.failed" || row.Type == "result" && row.IsError) {
			continue
		}
		nested, _ := row.Error.(map[string]any)
		for _, field := range []any{row.Message, row.Error, row.Result, nested["type"], nested["message"]} {
			if msg, ok := field.(string); ok && quotaMessage(msg) {
				return errRateLimit
			}
		}
		for _, field := range []any{row.Status, row.StatusCode, row.Code, nested["status"], nested["status_code"], nested["code"]} {
			switch field {
			case float64(429), "429":
				return errRateLimit
			case float64(401), float64(403), "401", "403":
				denied = true
			case float64(502), float64(503), float64(504), "502", "503", "504":
				transient = true
			default:
				if msg, ok := field.(string); ok && quotaMessage(msg) {
					return errRateLimit
				}
			}
		}
	}
	if denied {
		return errors.New("Agent request denied. Check authentication and permissions")
	}
	if transient {
		return ErrTemporary
	}
	return nil
}
func quotaMessage(msg string) bool {
	text := strings.ToLower(msg)
	for _, marker := range []string{"rate limit", "rate_limit", "usage limit", "usage_limit", "quota exceeded", "insufficient_quota", "too many requests", "http 429", "status 429", "status: 429"} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

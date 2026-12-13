//go:build harness_test

package dispatch

import "ai-harness/internal/adapter"

func init() { hosts.Register(adapter.Fake, host{workingReceipt: true}) }

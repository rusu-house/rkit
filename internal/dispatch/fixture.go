//go:build rkit_test

package dispatch

import "rkit/internal/adapter"

func init() { hosts.Register(adapter.Fake, host{workingReceipt: true}) }

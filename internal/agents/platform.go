//go:build !rkit_test || !test_macos_policy

package agents

import "runtime"

const macPolicy = runtime.GOOS == "darwin"

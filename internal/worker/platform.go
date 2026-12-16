//go:build !rkit_test || !test_macos_policy

package worker

import "runtime"

const macPolicy = runtime.GOOS == "darwin"

//go:build harness_test && test_macos_policy

package agents

// Generate Darwin worker settings for the two platform-specific fixtures.
// This does not emulate the OS or change the host used to run programs.
const macPolicy = true

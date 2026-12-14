//go:build windows

package cli

// Windows has no executable permission bit.
func executable(string) bool { return true }

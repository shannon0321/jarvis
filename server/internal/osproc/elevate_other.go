//go:build !windows

package osproc

// IsElevated is false on non-Windows platforms.
func IsElevated() bool { return false }

// ElevationDisabled is false on non-Windows platforms.
func ElevationDisabled() bool { return false }

// EnsureElevated is a no-op on non-Windows platforms.
func EnsureElevated([]string) (bool, int, error) { return false, 0, nil }

// RequireElevated is a no-op on non-Windows platforms.
func RequireElevated() error { return nil }

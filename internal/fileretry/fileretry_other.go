//go:build !windows

package fileretry

// IsTransient reports false: another open handle does not block a rename or
// removal here, and the errors that remain do not clear by waiting.
func IsTransient(error) bool { return false }

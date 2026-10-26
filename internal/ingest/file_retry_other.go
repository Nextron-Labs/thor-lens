//go:build !windows

package ingest

// isTransientFileError reports false: another open handle does not block a
// rename or removal here, and the errors that remain do not clear by waiting.
func isTransientFileError(error) bool { return false }

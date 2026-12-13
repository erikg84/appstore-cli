//go:build windows

package journal

// lockFile is a no-op on Windows: appends rely on O_APPEND atomicity for
// single-line writes.
func lockFile(string) (func(), error) { return func() {}, nil }

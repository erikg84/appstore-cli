//go:build !windows

package cmd

import "errors"

// readKeyFileACL is Windows only; elsewhere POSIX mode bits are authoritative.
func readKeyFileACL(string) (keyACL, error) {
	return keyACL{}, errors.New("file ACLs are only read on Windows")
}

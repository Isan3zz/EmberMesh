//go:build !windows

package app

import "os"

// RestrictDirToCurrentUser enforces 0700 owner-only permissions on Unix platforms.
func RestrictDirToCurrentUser(dir string) error {
	return os.Chmod(dir, 0o700)
}

// RestrictFileToCurrentUser enforces 0600 owner-only permissions on Unix platforms.
func RestrictFileToCurrentUser(path string) error {
	return os.Chmod(path, 0o600)
}

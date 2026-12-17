//go:build !windows

package sandbox

import "path/filepath"

// realPath resolves every symlink in an existing path.
func realPath(p string) (string, error) {
	return filepath.EvalSymlinks(p)
}

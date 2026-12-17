package handler

import (
	"path/filepath"
	"testing"

	"github.com/RayanYousef/datagate/internal/sandbox"
	"github.com/stretchr/testify/require"
)

// realTempDir returns a new temporary folder as the server sees it: the real
// path, as sandbox resolves it. On Windows a temp folder can be given by its
// short 8.3 name (C:\Users\RUNNER~1\...), and the server answers with the
// long one, so tests that compare paths must start from the real path.
func realTempDir(t *testing.T) string {
	t.Helper()
	root, err := sandbox.NewRoot(t.TempDir())
	require.NoError(t, err)
	return root.Real()
}

// resolveAllowedDirs generates a list of allowed paths, including their resolved symlinks.
// This ensures both the original paths and their symlink-resolved counterparts are included,
// which is useful when paths may be symlinks (e.g., t.TempDir() on some Unix systems).
func resolveAllowedDirs(t *testing.T, dirs ...string) []string {
	t.Helper()
	allowedDirs := make([]string, 0)
	for _, dir := range dirs {
		allowedDirs = append(allowedDirs, dir)

		resolvedPath, err := filepath.EvalSymlinks(dir)
		require.NoError(t, err, "Failed to resolve symlinks for directory: %s", dir)

		if resolvedPath != dir {
			allowedDirs = append(allowedDirs, resolvedPath)
		}
	}
	return allowedDirs
}

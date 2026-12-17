package handler

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRoot checks that the file system root (the drive root on Windows) can
// be an allowed directory. The path is built as an absolute path: on Windows
// "/etc/hostname" is rooted on the current drive, which the path checks
// refuse because its meaning depends on where the server runs.
func TestRoot(t *testing.T) {
	cwd, err := os.Getwd()
	require.NoError(t, err)
	root := filepath.VolumeName(cwd) + string(filepath.Separator)

	handler, err := NewFilesystemHandler([]string{root})
	assert.NoError(t, err)
	assert.True(t, handler.isPathInAllowedDirs(filepath.Join(root, "etc", "hostname")))
}

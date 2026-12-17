package handler

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Copying a folder must not copy what a link inside it points to: the link
// target may be outside the allowed folder.
func TestCopyDirSkipsLinksToOutside(t *testing.T) {
	base := t.TempDir()
	allowed := filepath.Join(base, "allowed")
	outside := filepath.Join(base, "outside")
	src := filepath.Join(allowed, "src")
	require.NoError(t, os.MkdirAll(src, 0o755))
	require.NoError(t, os.MkdirAll(outside, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(src, "plain.txt"), []byte("plain"), 0o644))

	links := 0
	if runtime.GOOS == "windows" {
		out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(src, "junction"), outside).CombinedOutput()
		require.NoError(t, err, string(out))
		links++
	}
	if os.Symlink(outside, filepath.Join(src, "dirlink")) == nil {
		links++
	}
	if os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(src, "filelink.txt")) == nil {
		links++
	}
	if links == 0 {
		t.Skip("no kind of link can be created here")
	}

	h, err := NewFilesystemHandler([]string{allowed})
	require.NoError(t, err)
	req := mcp.CallToolRequest{}
	req.Params.Name = "copy_file"
	req.Params.Arguments = map[string]any{"source": src, "destination": filepath.Join(allowed, "dst")}
	res, err := h.HandleCopyFile(context.Background(), req)
	require.NoError(t, err)
	require.False(t, res.IsError, "%v", res.Content)

	entries, err := os.ReadDir(filepath.Join(allowed, "dst"))
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	assert.Equal(t, []string{"plain.txt"}, names, "only the plain file should be copied")
}

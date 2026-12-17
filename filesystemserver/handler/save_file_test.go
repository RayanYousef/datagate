package handler

import (
	"context"
	"encoding/base64"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func saveReq(name string, args map[string]any) mcp.CallToolRequest {
	r := mcp.CallToolRequest{}
	r.Params.Name = name
	r.Params.Arguments = args
	return r
}

func resultText(r *mcp.CallToolResult) string {
	return r.Content[0].(mcp.TextContent).Text
}

func TestWriteBinaryFile(t *testing.T) {
	dir := t.TempDir()
	h, err := NewFilesystemHandler(resolveAllowedDirs(t, dir))
	require.NoError(t, err)
	png := []byte{0x89, 'P', 'N', 'G', 0, 1, 2, 255}
	enc := base64.StdEncoding.EncodeToString(png)

	for name, content := range map[string]string{
		"plain":      enc,
		"data URL":   "data:image/png;base64," + enc,
		"url-safe":   base64.RawURLEncoding.EncodeToString(png),
		"line-broke": enc[:4] + "\n" + enc[4:],
	} {
		p := filepath.Join(dir, "assets", strings.ReplaceAll(name, " ", "_")+".png")
		res, err := h.HandleWriteBinaryFile(context.Background(), saveReq("write_binary_file", map[string]any{"path": p, "content_base64": content}))
		require.NoError(t, err)
		require.False(t, res.IsError, "%s: %s", name, resultText(res))
		got, err := os.ReadFile(p)
		require.NoError(t, err)
		assert.Equal(t, png, got, name)
	}

	res, err := h.HandleWriteBinaryFile(context.Background(), saveReq("write_binary_file", map[string]any{"path": filepath.Join(dir, "x.png"), "content_base64": "not base64!!"}))
	require.NoError(t, err)
	assert.True(t, res.IsError)

	outside := filepath.Join(t.TempDir(), "x.png")
	res, err = h.HandleWriteBinaryFile(context.Background(), saveReq("write_binary_file", map[string]any{"path": outside, "content_base64": enc}))
	require.NoError(t, err)
	assert.True(t, res.IsError)
	_, err = os.Stat(outside)
	assert.True(t, os.IsNotExist(err))
}

func TestDownloadFile(t *testing.T) {
	body := []byte{'i', 'm', 'g', 0, 1, 255}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/img.png":
			w.Write(body)
		case "/go":
			http.Redirect(w, r, "/img.png", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	h, err := NewFilesystemHandler(resolveAllowedDirs(t, dir))
	require.NoError(t, err)
	dl := func(u, p string) *mcp.CallToolResult {
		res, err := h.HandleDownloadFile(context.Background(), saveReq("download_file", map[string]any{"url": u, "path": p}))
		require.NoError(t, err)
		return res
	}

	// The test server is on this computer, which is refused by default.
	res := dl(srv.URL+"/img.png", filepath.Join(dir, "a.png"))
	require.True(t, res.IsError)
	assert.Contains(t, resultText(res), "private network")

	old := addrAllowed
	addrAllowed = func(net.IP) bool { return true }
	defer func() { addrAllowed = old }()

	for _, u := range []string{srv.URL + "/img.png", srv.URL + "/go"} {
		p := filepath.Join(dir, "assets", "layer.png")
		res = dl(u, p)
		require.False(t, res.IsError, resultText(res))
		got, err := os.ReadFile(p)
		require.NoError(t, err)
		assert.Equal(t, body, got)
	}

	res = dl(srv.URL+"/missing", filepath.Join(dir, "m.png"))
	assert.True(t, res.IsError)
	_, err = os.Stat(filepath.Join(dir, "m.png"))
	assert.True(t, os.IsNotExist(err))

	for _, u := range []string{"file:///etc/passwd", "ftp://example.com/x", "example.com/x", "https://user:pw@example.com/x"} {
		assert.True(t, dl(u, filepath.Join(dir, "b.png")).IsError, u)
	}
	assert.True(t, dl(srv.URL+"/img.png", filepath.Join(t.TempDir(), "c.png")).IsError, "outside the folder")

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	for _, e := range entries {
		assert.False(t, strings.HasSuffix(e.Name(), ".part"), "temporary file left: %s", e.Name())
	}
}

func TestPublicAddress(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "::1", "10.1.2.3", "192.168.1.5", "172.16.0.1", "100.100.1.1", "169.254.1.1", "0.0.0.0", "fd00::1", "fe80::1", "224.0.0.1", "::ffff:127.0.0.1"} {
		assert.False(t, publicAddress(net.ParseIP(s)), s)
	}
	for _, s := range []string{"8.8.8.8", "142.250.1.1", "2606:4700::1111"} {
		assert.True(t, publicAddress(net.ParseIP(s)), s)
	}
}

package handler

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
)

// MaxSavedFileSize is the largest file that download_file and
// write_binary_file will save.
const MaxSavedFileSize = 50 << 20

const downloadTimeout = 2 * time.Minute

// addrAllowed decides which addresses download_file may connect to. It is a
// variable so tests can let it reach a local test server.
var addrAllowed = publicAddress

// cgnat is 100.64.0.0/10, used by Tailscale and some providers inside
// their own networks.
var cgnat = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// publicAddress refuses this computer, private networks (home, office,
// Tailscale), link-local and multicast addresses, so a download can only
// reach the public internet.
func publicAddress(ip net.IP) bool {
	if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		if v4[0] == 0 || cgnat.Contains(v4) || v4.Equal(net.IPv4bcast) {
			return false
		}
	}
	return true
}

var errBlockedAddress = errors.New("that address is on this computer or a private network, which downloads may not reach")

// downloadClient checks the address it actually connects to (after DNS),
// so a name that points at a private address is refused too. It ignores
// proxy settings, which would hide the real address.
func downloadClient() *http.Client {
	dialer := &net.Dialer{
		Timeout: 30 * time.Second,
		Control: func(network, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			if !addrAllowed(net.ParseIP(host)) {
				return errBlockedAddress
			}
			return nil
		},
	}
	return &http.Client{
		Timeout: downloadTimeout,
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   30 * time.Second,
			ResponseHeaderTimeout: time.Minute,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return errors.New("redirected to an address that is not http or https")
			}
			return nil
		},
	}
}

func toolError(format string, args ...any) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{mcp.TextContent{Type: "text", Text: fmt.Sprintf(format, args...)}},
		IsError: true,
	}
}

// saveTarget checks path like write_file does and makes its parent folders.
func (fs *FilesystemHandler) saveTarget(path string) (string, *mcp.CallToolResult) {
	validPath, err := fs.validatePath(path)
	if err != nil {
		return "", toolError("Error: %v", err)
	}
	if info, err := os.Stat(validPath); err == nil && info.IsDir() {
		return "", toolError("Error: Cannot write to a directory")
	}
	if err := os.MkdirAll(filepath.Dir(validPath), 0755); err != nil {
		return "", toolError("Error creating parent directories: %v", err)
	}
	return validPath, nil
}

// saveFrom writes r to validPath through a temporary file in the same
// folder, so a failed or too large save leaves nothing behind.
func saveFrom(validPath string, r io.Reader) (int64, error) {
	tmp, err := os.CreateTemp(filepath.Dir(validPath), ".datagate-*.part")
	if err != nil {
		return 0, err
	}
	tmpName := tmp.Name()
	n, err := io.Copy(tmp, io.LimitReader(r, MaxSavedFileSize+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > MaxSavedFileSize {
		err = fmt.Errorf("the file is larger than %d MB", MaxSavedFileSize>>20)
	}
	if err == nil {
		err = os.Rename(tmpName, validPath)
	}
	if err != nil {
		os.Remove(tmpName)
		return 0, err
	}
	return n, nil
}

func savedResult(path, validPath string, n int64, from string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			mcp.TextContent{Type: "text", Text: fmt.Sprintf("Saved %d bytes to %s%s", n, path, from)},
			mcp.EmbeddedResource{
				Type: "resource",
				Resource: mcp.TextResourceContents{
					URI:      pathToResourceURI(validPath),
					MIMEType: "text/plain",
					Text:     fmt.Sprintf("File: %s (%d bytes)", validPath, n),
				},
			},
		},
	}
}

// HandleDownloadFile saves the file at an http or https address.
func (fs *FilesystemHandler) HandleDownloadFile(
	ctx context.Context,
	request mcp.CallToolRequest,
) (*mcp.CallToolResult, error) {
	raw, err := request.RequireString("url")
	if err != nil {
		return nil, err
	}
	path, err := request.RequireString("path")
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return toolError("Error: the url must be a full http:// or https:// address"), nil
	}
	if u.User != nil {
		return toolError("Error: addresses with a user name or password are not allowed"), nil
	}
	validPath, res := fs.saveTarget(path)
	if res != nil {
		return res, nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return toolError("Error: %v", err), nil
	}
	req.Header.Set("User-Agent", "DataGate")
	resp, err := downloadClient().Do(req)
	if err != nil {
		if errors.Is(err, errBlockedAddress) {
			return toolError("Error: %v", errBlockedAddress), nil
		}
		return toolError("Error downloading: %v", err), nil
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return toolError("Error downloading: the server answered %s", resp.Status), nil
	}
	if resp.ContentLength > MaxSavedFileSize {
		return toolError("Error: the file is larger than %d MB", MaxSavedFileSize>>20), nil
	}
	n, err := saveFrom(validPath, resp.Body)
	if err != nil {
		return toolError("Error saving the download: %v", err), nil
	}
	return savedResult(path, validPath, n, " from "+u.Host), nil
}

// HandleWriteBinaryFile saves base64 content, for example an image.
func (fs *FilesystemHandler) HandleWriteBinaryFile(
	ctx context.Context,
	request mcp.CallToolRequest,
) (*mcp.CallToolResult, error) {
	path, err := request.RequireString("path")
	if err != nil {
		return nil, err
	}
	content, err := request.RequireString("content_base64")
	if err != nil {
		return nil, err
	}
	content = strings.TrimSpace(content)
	// Accept a data URL like "data:image/png;base64,...." too.
	if strings.HasPrefix(content, "data:") {
		if i := strings.Index(content, ","); i >= 0 && strings.Contains(content[:i], ";base64") {
			content = content[i+1:]
		} else {
			return toolError("Error: a data URL must be base64 (data:<type>;base64,<data>)"), nil
		}
	}
	content = strings.Map(func(r rune) rune {
		if r == ' ' || r == '\n' || r == '\r' || r == '\t' {
			return -1
		}
		return r
	}, content)
	if base64.StdEncoding.DecodedLen(len(content)) > MaxSavedFileSize+3 {
		return toolError("Error: the file is larger than %d MB", MaxSavedFileSize>>20), nil
	}
	data, err := decodeBase64(content)
	if err != nil {
		return toolError("Error: content_base64 is not valid base64: %v", err), nil
	}
	validPath, res := fs.saveTarget(path)
	if res != nil {
		return res, nil
	}
	n, err := saveFrom(validPath, strings.NewReader(string(data)))
	if err != nil {
		return toolError("Error writing file: %v", err), nil
	}
	return savedResult(path, validPath, n, ""), nil
}

// decodeBase64 takes standard or URL-safe base64, with or without padding.
func decodeBase64(s string) ([]byte, error) {
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			return b, nil
		}
	}
	_, err := base64.StdEncoding.DecodeString(s)
	return nil, err
}

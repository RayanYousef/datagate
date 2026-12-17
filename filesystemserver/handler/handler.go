package handler

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/RayanYousef/datagate/internal/sandbox"
)

type FilesystemHandler struct {
	allowedDirs []string        // as configured, with a trailing separator (for display)
	roots       []*sandbox.Root // the same folders, used for every path check
}

func NewFilesystemHandler(allowedDirs []string) (*FilesystemHandler, error) {
	// Normalize and validate directories
	normalized := make([]string, 0, len(allowedDirs))
	roots := make([]*sandbox.Root, 0, len(allowedDirs))
	for _, dir := range allowedDirs {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return nil, fmt.Errorf("failed to resolve path %s: %w", dir, err)
		}

		info, err := os.Stat(abs)
		if err != nil {
			return nil, fmt.Errorf(
				"failed to access directory %s: %w",
				abs,
				err,
			)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("path is not a directory: %s", abs)
		}

		// Ensure the path ends with a separator to prevent prefix matching issues
		// For example, /tmp/foo should not match /tmp/foobar
		cleanPath := filepath.Clean(abs)
		if !strings.HasSuffix(cleanPath, string(filepath.Separator)) {
			cleanPath = cleanPath + string(filepath.Separator)
		}
		normalized = append(normalized, cleanPath)

		root, err := sandbox.NewRoot(abs)
		if err != nil {
			return nil, err
		}
		roots = append(roots, root)
	}
	return &FilesystemHandler{
		allowedDirs: normalized,
		roots:       roots,
	}, nil
}

// pathToResourceURI converts a file path to a resource URI
func pathToResourceURI(path string) string {
	return "file://" + path
}

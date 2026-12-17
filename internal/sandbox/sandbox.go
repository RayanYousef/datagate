// Package sandbox decides whether a requested path stays inside one folder.
//
// Every path is turned into the real path the operating system would open:
// symlinks, Windows junctions and other reparse points are followed, and the
// result must still be inside the real path of the folder. The caller must
// then use the returned path, never the path it was given, so that what was
// checked is what gets opened.
//
// Known limits: a hard link inside the folder can point at a file outside it
// (hard links cannot be told apart from normal files), and a link created
// between the check and the use is not seen (a time-of-check race).
package sandbox

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ErrOutside is returned when a path resolves to a place outside the folder.
// The text matches the upstream server, so existing clients see the same message.
var ErrOutside = errors.New("access denied - path outside allowed directories")

// Root is one folder that paths are confined to.
type Root struct {
	configured string // the folder as configured, made absolute and clean
	real       string // the real path of the folder, links resolved
}

// NewRoot checks that dir is an existing folder and resolves its real path.
func NewRoot(dir string) (*Root, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("folder is empty")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("invalid folder %q: %w", dir, err)
	}
	abs = filepath.Clean(abs)
	real, err := realPath(abs)
	if err != nil {
		return nil, fmt.Errorf("folder %q is not available: %w", abs, err)
	}
	info, err := os.Stat(real)
	if err != nil {
		return nil, fmt.Errorf("folder %q is not available: %w", abs, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%q is not a folder", abs)
	}
	return &Root{configured: abs, real: real}, nil
}

// Configured returns the folder as it was configured (absolute, clean).
func (r *Root) Configured() string { return r.configured }

// Real returns the real path of the folder.
func (r *Root) Real() string { return r.real }

// Resolve returns the real path that requested points to, or an error if it
// is not inside the folder. Relative paths are taken from the folder. The
// path does not have to exist yet, but its nearest existing parent must be
// inside the folder, and no part of it may be a broken link.
func (r *Root) Resolve(requested string) (string, error) {
	p, err := r.absolute(requested)
	if err != nil {
		return "", err
	}

	// Walk up to the nearest part of the path that exists and resolve it.
	cur := p
	var missing []string
	var real string
	for {
		real, err = realPath(cur)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("access denied: cannot resolve %q: %w", requested, err)
		}
		// The entry exists but cannot be followed: a broken link. Writing
		// through it would create its target, which may be outside.
		if _, lerr := os.Lstat(cur); lerr == nil {
			return "", fmt.Errorf("access denied: %q is a broken link", requested)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", fmt.Errorf("access denied: no part of %q exists", requested)
		}
		missing = append([]string{filepath.Base(cur)}, missing...)
		cur = parent
	}

	final := filepath.Join(append([]string{real}, missing...)...)
	if !r.Contains(final) {
		return "", ErrOutside
	}
	// Every name below the folder must be a plain local name: no "..",
	// no Windows device names such as CON or NUL, no drive letters.
	if rel, err := filepath.Rel(r.real, final); err != nil || (rel != "." && !filepath.IsLocal(rel)) {
		return "", fmt.Errorf("access denied: %q is not a valid name inside the folder", requested)
	}
	return final, nil
}

// Contains reports whether the real path p is the folder or inside it.
// On Windows the comparison ignores letter case, like the file system.
func (r *Root) Contains(p string) bool {
	root := r.real
	if runtime.GOOS == "windows" {
		p, root = strings.ToLower(p), strings.ToLower(root)
	}
	if p == root {
		return true
	}
	if !strings.HasSuffix(root, string(filepath.Separator)) {
		root += string(filepath.Separator)
	}
	return strings.HasPrefix(p, root)
}

// absolute turns requested into a clean absolute path, taking relative paths
// from the configured folder. Paths whose meaning depends on the process
// (the current drive or folder) or that use Windows device syntax are refused.
func (r *Root) absolute(requested string) (string, error) {
	if requested == "" {
		return "", errors.New("access denied: path is empty")
	}
	if strings.ContainsRune(requested, 0) {
		return "", errors.New("access denied: path contains a NUL character")
	}
	p := requested
	if runtime.GOOS == "windows" {
		norm := strings.ReplaceAll(p, "/", `\`)
		if strings.HasPrefix(norm, `\\.\`) || strings.HasPrefix(norm, `\\?\`) || strings.HasPrefix(norm, `\??\`) {
			return "", fmt.Errorf("access denied: device paths are not allowed: %q", requested)
		}
		// A colon after the drive letter names an alternate data stream
		// ("file.txt:hidden"). Streams are hidden from normal listings, so
		// they are refused outright.
		if strings.Contains(norm[len(filepath.VolumeName(norm)):], ":") {
			return "", fmt.Errorf("access denied: ':' is not allowed in a path: %q", requested)
		}
	}
	if !filepath.IsAbs(p) {
		// On Windows, "C:foo" (drive-relative) and "\foo" (current-drive
		// rooted) are not absolute but also not relative to the folder.
		if filepath.VolumeName(p) != "" || strings.HasPrefix(p, `\`) || strings.HasPrefix(p, "/") {
			return "", fmt.Errorf("access denied: ambiguous path %q; use an absolute path or a path relative to the folder", requested)
		}
		p = filepath.Join(r.configured, p)
	}
	return filepath.Clean(p), nil
}

//go:build windows

package sandbox

import (
	"io/fs"
	"strings"

	"golang.org/x/sys/windows"
)

// Flags for GetFinalPathNameByHandle (fileapi.h); both are zero.
const (
	fileNameNormalized = 0x0 // FILE_NAME_NORMALIZED
	volumeNameDOS      = 0x0 // VOLUME_NAME_DOS
)

// realPath asks Windows for the final path of an existing file or folder.
// Opening the entry follows every reparse point (symlinks, junctions, mount
// points), and GetFinalPathNameByHandle reports where it really is, with the
// letter case and long names stored on disk. filepath.EvalSymlinks is not
// used: since Go 1.23 it no longer follows junctions.
func realPath(p string) (string, error) {
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return "", &fs.PathError{Op: "resolve", Path: p, Err: err}
	}
	h, err := windows.CreateFile(
		name,
		0, // no read or write access needed, only the handle
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS, // needed to open folders
		0,
	)
	if err != nil {
		return "", &fs.PathError{Op: "resolve", Path: p, Err: err}
	}
	defer windows.CloseHandle(h)

	buf := make([]uint16, 512)
	for {
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), fileNameNormalized|volumeNameDOS)
		if err != nil {
			return "", &fs.PathError{Op: "resolve", Path: p, Err: err}
		}
		if int(n) < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]uint16, n+1)
	}
	s := windows.UTF16ToString(buf)
	switch {
	case strings.HasPrefix(s, `\\?\UNC\`):
		s = `\\` + s[len(`\\?\UNC\`):]
	case strings.HasPrefix(s, `\\?\`):
		s = s[len(`\\?\`):]
	}
	return s, nil
}

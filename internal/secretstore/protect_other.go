//go:build !windows

package secretstore

// On other systems the token file is protected only by its file mode (0600).
func protect(b []byte) ([]byte, error)   { return append([]byte(nil), b...), nil }
func unprotect(b []byte) ([]byte, error) { return append([]byte(nil), b...), nil }

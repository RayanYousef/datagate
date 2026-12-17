// Package secretstore keeps one secret (a token, or a small JSON value
// holding one) in one file on this computer. On Windows the file is
// encrypted with DPAPI, so only the same Windows user can read it; on other
// systems it is protected by its file mode (0600) only.
package secretstore

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Store keeps one secret in one file.
type Store struct {
	path string
	what string // like "GitHub token", for error messages
	mu   sync.Mutex
}

// New returns a store for the secret file at path. what names the secret
// in error messages, like "GitHub token".
func New(path, what string) *Store { return &Store{path: path, what: what} }

// Path returns the secret file.
func (t *Store) Path() string { return t.path }

// Get returns the secret, or "" if none is set.
func (t *Store) Get() (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	data, err := os.ReadFile(t.path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	plain, err := unprotect(data)
	if err != nil {
		return "", fmt.Errorf("the saved %s cannot be read (was it saved by another Windows user?); save it again in the settings page", t.what)
	}
	return strings.TrimSpace(string(plain)), nil
}

// Has reports whether a secret file exists.
func (t *Store) Has() bool {
	_, err := os.Stat(t.path)
	return err == nil
}

// Set saves the secret, replacing any earlier one.
func (t *Store) Set(secret string) error {
	enc, err := protect([]byte(secret))
	if err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	dir := filepath.Dir(t.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(t.path)+"-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(enc); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), t.path)
}

// Clear deletes the secret.
func (t *Store) Clear() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	err := os.Remove(t.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

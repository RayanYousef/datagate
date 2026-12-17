package youtrack

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/RayanYousef/datagate/internal/secretstore"
)

// Status is what the settings page shows about YouTrack. It never holds
// the token.
type Status struct {
	Configured bool   `json:"configured"`
	URL        string `json:"url,omitempty"`
	Login      string `json:"login,omitempty"`
	Name       string `json:"name,omitempty"`
	Error      string `json:"error,omitempty"`
}

type saved struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

// Settings keeps the YouTrack address and token together in one secret
// file, encrypted for the Windows user like the GitHub token.
type Settings struct {
	store *secretstore.Store

	mu      sync.Mutex
	client  *Client
	user    User
	lastErr string
}

// NewSettings returns the YouTrack settings kept in the file at path.
func NewSettings(path string) *Settings {
	return &Settings{store: secretstore.New(path, "YouTrack token")}
}

// Path returns the settings file.
func (s *Settings) Path() string { return s.store.Path() }

// Client returns a client for the saved site, or an error when YouTrack is
// not set up.
func (s *Settings) Client() (*Client, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client != nil {
		return s.client, nil
	}
	raw, err := s.store.Get()
	if err != nil {
		return nil, err
	}
	if raw == "" {
		return nil, errors.New("YouTrack is not set up: the owner can add the address and a token in DataGate's settings page")
	}
	var v saved
	if err := json.Unmarshal([]byte(raw), &v); err != nil || v.URL == "" || v.Token == "" {
		return nil, errors.New("the saved YouTrack settings are damaged; save them again in the settings page")
	}
	s.client = NewClient(v.URL, v.Token)
	return s.client, nil
}

// Configured reports whether an address and token are saved.
func (s *Settings) Configured() bool { return s.store.Has() }

// Set checks the address and token with YouTrack, then saves them.
func (s *Settings) Set(ctx context.Context, rawURL, token string) (Status, error) {
	base, err := NormalizeURL(rawURL)
	if err != nil {
		return s.Status(), err
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return s.Status(), errors.New("paste a YouTrack permanent token (it starts with perm-)")
	}
	c := NewClient(base, token)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	u, err := c.Me(ctx)
	if err != nil {
		return s.Status(), err
	}
	data, _ := json.Marshal(saved{URL: base, Token: token})
	if err := s.store.Set(string(data)); err != nil {
		return s.Status(), err
	}
	s.mu.Lock()
	s.client, s.user, s.lastErr = c, u, ""
	s.mu.Unlock()
	return s.Status(), nil
}

// Clear deletes the saved address and token.
func (s *Settings) Clear() error {
	s.mu.Lock()
	s.client, s.user, s.lastErr = nil, User{}, ""
	s.mu.Unlock()
	return s.store.Clear()
}

// Refresh asks YouTrack who the saved token belongs to, for the settings
// page. Errors are kept for the status.
func (s *Settings) Refresh(ctx context.Context) {
	c, err := s.Client()
	if err != nil {
		s.mu.Lock()
		if s.store.Has() {
			s.lastErr = err.Error()
		}
		s.mu.Unlock()
		return
	}
	u, err := c.Me(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.lastErr = err.Error()
		return
	}
	s.user, s.lastErr = u, ""
}

// Status returns what the settings page shows.
func (s *Settings) Status() Status {
	st := Status{Configured: s.store.Has()}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client != nil {
		st.URL = s.client.Base()
	}
	st.Login, st.Name, st.Error = s.user.Login, s.user.FullName, s.lastErr
	return st
}

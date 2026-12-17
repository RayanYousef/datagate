package httpserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

// OAuthMCPPath and OAuthGitHubPath are the key-less addresses for apps that
// sign in with OAuth, like the Gemini app (see internal/oauth). The access
// token decides which client key's settings apply.
const (
	OAuthMCPPath    = "/mcp"
	OAuthGitHubPath = "/github"
)

var errOAuthOff = errors.New("OAuth sign-in is not enabled in this server")

// revokeOAuthGrant signs one app sign-in out at once.
func (s *settings) revokeOAuthGrant(w http.ResponseWriter, r *http.Request) {
	if s.opts.OAuth == nil {
		writeError(w, http.StatusNotFound, errOAuthOff)
		return
	}
	if err := s.opts.OAuth.RevokeGrant(r.PathValue("id")); err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// removeOAuthApp removes a registered app and all its sign-ins.
func (s *settings) removeOAuthApp(w http.ResponseWriter, r *http.Request) {
	if s.opts.OAuth == nil {
		writeError(w, http.StatusNotFound, errOAuthOff)
		return
	}
	if err := s.opts.OAuth.RemoveApp(r.PathValue("id")); err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// createOAuthApp makes an OAuth app by hand, for an app (like the Gemini
// app) that asks for a client ID and secret. The secret is in this answer
// only; the server keeps just its hash.
func (s *settings) createOAuthApp(w http.ResponseWriter, r *http.Request) {
	if s.opts.OAuth == nil {
		writeError(w, http.StatusNotFound, errOAuthOff)
		return
	}
	var in struct {
		Name         string   `json:"name"`
		RedirectURIs []string `json:"redirectUris"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid request: %v", err))
		return
	}
	app, secret, err := s.opts.OAuth.CreateApp(in.Name, in.RedirectURIs)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"clientId":     app.ID,
		"clientSecret": secret,
		"name":         app.Name,
		"redirectUris": app.RedirectURIs,
	})
}

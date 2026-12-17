package httpserver

import (
	"embed"
	"encoding/json"
	"fmt"
	"mime"
	"net"
	"net/http"
	"strings"

	"github.com/RayanYousef/datagate/internal/clients"
	"github.com/RayanYousef/datagate/internal/ghbridge"
	"github.com/RayanYousef/datagate/internal/oauth"
	"github.com/RayanYousef/datagate/internal/youtrack"
)

//go:embed ui/index.html
var uiFiles embed.FS

// RequireLoopback returns an error unless addr (host:port) listens only on
// this computer. The settings page must never be reachable from outside.
func RequireLoopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid address %q: %w", addr, err)
	}
	if host == "localhost" {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("the settings page may only listen on 127.0.0.1, ::1 or localhost, not %q", host)
	}
	return nil
}

// SettingsOptions describe the running server for the settings page.
type SettingsOptions struct {
	MCPBaseURL string        // like "http://127.0.0.1:8090"; the link adds /mcp/<key>
	GitHub     *GitHub       // nil when GitHub support is off
	YouTrack   *YouTrack     // nil when YouTrack support is off
	OAuth      *oauth.Server // nil when OAuth sign-in is off
	// Changed runs after a switch was turned (for example, to tell
	// connected apps that the tool list changed). May be nil.
	Changed func()
}

type settings struct {
	store   *clients.Store
	tracker *clients.Tracker
	opts    SettingsOptions
}

// NewSettingsHandler returns the settings page and its JSON API.
func NewSettingsHandler(store *clients.Store, tracker *clients.Tracker, opts SettingsOptions) http.Handler {
	s := &settings{store: store, tracker: tracker, opts: opts}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.page)
	mux.HandleFunc("GET /api/state", s.state)
	mux.HandleFunc("PUT /api/gate", s.setGate)
	mux.HandleFunc("POST /api/link", s.newLink)
	mux.HandleFunc("DELETE /api/link/older", s.dropOlderLinks)
	mux.HandleFunc("POST /api/pick-folder", s.pickFolderAPI)
	mux.HandleFunc("PUT /api/github/token", s.setGitHubToken)
	mux.HandleFunc("DELETE /api/github/token", s.clearGitHubToken)
	mux.HandleFunc("PUT /api/youtrack", s.setYouTrack)
	mux.HandleFunc("DELETE /api/youtrack", s.clearYouTrack)
	mux.HandleFunc("POST /api/oauth/apps", s.createOAuthApp)
	mux.HandleFunc("DELETE /api/oauth/grants/{id}", s.revokeOAuthGrant)
	mux.HandleFunc("DELETE /api/oauth/apps/{id}", s.removeOAuthApp)
	return guard(mux)
}

func (s *settings) setGitHubToken(w http.ResponseWriter, r *http.Request) {
	if s.opts.GitHub == nil {
		writeError(w, http.StatusNotFound, errGitHubOff)
		return
	}
	var in struct {
		Token string `json:"token"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid request: %v", err))
		return
	}
	if err := s.opts.GitHub.SetToken(r.Context(), in.Token); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, s.opts.GitHub.Status())
}

func (s *settings) clearGitHubToken(w http.ResponseWriter, r *http.Request) {
	if s.opts.GitHub == nil {
		writeError(w, http.StatusNotFound, errGitHubOff)
		return
	}
	if err := s.opts.GitHub.ClearToken(); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// setYouTrack checks the YouTrack address and token with YouTrack, then
// saves them. The token is never sent back.
func (s *settings) setYouTrack(w http.ResponseWriter, r *http.Request) {
	if s.opts.YouTrack == nil {
		writeError(w, http.StatusNotFound, errYouTrackOff)
		return
	}
	var in struct {
		URL   string `json:"url"`
		Token string `json:"token"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid request: %v", err))
		return
	}
	st, err := s.opts.YouTrack.Set(r.Context(), in.URL, in.Token)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.changed()
	writeJSON(w, http.StatusOK, st)
}

func (s *settings) clearYouTrack(w http.ResponseWriter, r *http.Request) {
	if s.opts.YouTrack == nil {
		writeError(w, http.StatusNotFound, errYouTrackOff)
		return
	}
	if err := s.opts.YouTrack.Clear(); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.changed()
	w.WriteHeader(http.StatusNoContent)
}

// guard blocks requests that do not come from a page on this computer:
//   - the Host header must be a loopback name, which stops DNS rebinding
//     (a website pointing its own name at 127.0.0.1);
//   - a request that changes something must carry no Origin or a matching
//     one, and send JSON, which a plain cross-site form cannot do.
func guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		host = strings.Trim(host, "[]")
		ip := net.ParseIP(host)
		if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host {
				http.Error(w, "forbidden origin", http.StatusForbidden)
				return
			}
			if r.Method != http.MethodDelete {
				ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
				if ct != "application/json" {
					http.Error(w, "send JSON", http.StatusUnsupportedMediaType)
					return
				}
			}
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (s *settings) page(w http.ResponseWriter, r *http.Request) {
	data, err := uiFiles.ReadFile("ui/index.html")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(data)
}

type stateResponse struct {
	ConfigPath string           `json:"configPath"`
	Link       string           `json:"link"`
	OlderLinks int              `json:"olderLinks"`
	Gate       clients.Gate     `json:"gate"`
	Sessions   []sessionView    `json:"sessions"`
	GitHub     *ghbridge.Status `json:"github,omitempty"`
	YouTrack   *youtrack.Status `json:"youtrack,omitempty"`
	OAuth      bool             `json:"oauth"`
	OAuthLink  string           `json:"oauthLink,omitempty"`
	OAuthApps  []oauth.AppView  `json:"oauthApps,omitempty"`
}

// sessionView is a session as the page shows it: which link it used, not
// the key itself.
type sessionView struct {
	clients.Session
	Key  string `json:"key,omitempty"`
	Link string `json:"link"` // "this" or "older"
}

func (s *settings) state(w http.ResponseWriter, r *http.Request) {
	sessions, _ := s.tracker.Snapshot()
	main := s.store.MainKey()
	resp := stateResponse{
		ConfigPath: s.store.Path(),
		Gate:       s.store.Gate(),
		Sessions:   []sessionView{},
	}
	if main != "" {
		resp.Link = s.opts.MCPBaseURL + MCPPathPrefix + main
	}
	if n := len(s.store.List()); n > 1 {
		resp.OlderLinks = n - 1
	}
	for _, se := range sessions {
		v := sessionView{Session: se, Link: "older"}
		if se.Key == main {
			v.Link = "this"
		}
		resp.Sessions = append(resp.Sessions, v)
	}
	if s.opts.GitHub != nil {
		st := s.opts.GitHub.Status()
		resp.GitHub = &st
	}
	if s.opts.YouTrack != nil {
		st := s.opts.YouTrack.Status()
		resp.YouTrack = &st
	}
	if s.opts.OAuth != nil {
		resp.OAuth = true
		resp.OAuthLink = s.opts.MCPBaseURL + OAuthMCPPath
		resp.OAuthApps = s.opts.OAuth.Overview()
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *settings) changed() {
	if s.opts.Changed != nil {
		s.opts.Changed()
	}
}

// setGate saves the switches and the folders.
func (s *settings) setGate(w http.ResponseWriter, r *http.Request) {
	var in clients.Gate
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid request: %v", err))
		return
	}
	g, err := s.store.SetGate(in)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.changed()
	writeJSON(w, http.StatusOK, g)
}

// newLink replaces every link with a new one. Apps using an old link, and
// apps that signed in with one, are cut off at once.
func (s *settings) newLink(w http.ResponseWriter, r *http.Request) {
	k, err := s.store.NewLink()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"link": s.opts.MCPBaseURL + MCPPathPrefix + k})
}

// dropOlderLinks turns off the links of older versions (one per key).
func (s *settings) dropOlderLinks(w http.ResponseWriter, r *http.Request) {
	n, err := s.store.DropOldKeys()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"removed": n})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

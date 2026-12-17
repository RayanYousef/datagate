// Package oauth lets MCP clients that sign in with OAuth (like the Gemini
// app) use the server. It follows the MCP authorization spec: protected
// resource metadata, authorization server metadata, dynamic client
// registration, the authorization code flow with PKCE (S256 only), refresh
// tokens and token revocation.
//
// There are no user accounts. On the Allow page the owner pastes one of the
// existing client keys, and the tokens the app gets are bound to that key:
// the key's folder, access mode and GitHub setting apply, and deleting the
// key cuts the app off at once.
//
// Tokens and client secrets are stored only as SHA-256 hashes, in oauth.json
// next to sessions.json. The client key itself is never stored here either,
// only a hash of it.
package oauth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/RayanYousef/datagate/internal/clients"
)

const (
	// Scope is the one scope this server knows. Any scope an app asks for
	// is accepted; the grant is always this one.
	Scope = "mcp"

	accessTTL       = time.Hour
	refreshTTL      = 90 * 24 * time.Hour // extended on every refresh
	codeTTL         = 5 * time.Minute
	maxClients      = 100
	unusedClientTTL = 24 * time.Hour // registered apps that never signed in
	maxCodes        = 200
	maxFailures     = 10 // wrong keys on the Allow page...
	failureWindow   = 10 * time.Minute
	saveUseEvery    = 10 * time.Minute // how often "last used" times are written
)

// DefaultRedirectHosts are the https hosts an app may be sent back to after
// the Allow page. Google's list for Gemini connected apps, plus Claude and
// ChatGPT. http://localhost and http://127.0.0.1 (any port) are always
// allowed, for local tools such as the MCP Inspector.
var DefaultRedirectHosts = []string{
	"oauth-redirect.googleusercontent.com",
	"oauth-redirect-sandbox.googleusercontent.com",
	"oauth-redirect-test.googleusercontent.com",
	"claude.ai",
	"claude.com",
	"chatgpt.com",
}

// App is an app that registered itself (RFC 7591 dynamic registration).
type App struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	RedirectURIs []string  `json:"redirectUris"`
	AuthMethod   string    `json:"authMethod"` // none, client_secret_post or client_secret_basic
	SecretHash   string    `json:"secretHash,omitempty"`
	Created      time.Time `json:"created"`
	// Manual is set for apps made by hand on the settings page. They are
	// kept until removed there.
	Manual bool `json:"manual,omitempty"`
}

// Grant is one sign-in: an app allowed to act with one client key.
type Grant struct {
	ID             string        `json:"id"`
	AppID          string        `json:"appId"`
	KeyHash        string        `json:"keyHash"`
	Scope          string        `json:"scope"`
	RefreshHash    string        `json:"refreshHash"`
	RefreshExpires time.Time     `json:"refreshExpires"`
	Access         []AccessToken `json:"access"`
	Created        time.Time     `json:"created"`
	LastUsed       time.Time     `json:"lastUsed"`
}

// AccessToken is the hash of one access token and when it ends.
type AccessToken struct {
	Hash    string    `json:"hash"`
	Expires time.Time `json:"expires"`
}

type authCode struct {
	appID, redirectURI, keyHash string
	challenge, method           string // PKCE; empty for an app with a secret that sent none
	expires                     time.Time
}

type fileFormat struct {
	Version int      `json:"version"`
	Apps    []*App   `json:"apps"`
	Grants  []*Grant `json:"grants"`
}

// Server keeps the OAuth state and serves the OAuth endpoints.
type Server struct {
	path          string
	keys          *clients.Store
	redirectHosts map[string]bool
	now           func() time.Time
	logf          func(format string, args ...any) // request log; never given secrets

	resMu     sync.RWMutex
	resources map[string]bool // key-less MCP paths, like "/mcp"

	mu       sync.Mutex
	apps     map[string]*App
	grants   map[string]*Grant
	codes    map[string]authCode // by hash of the code
	failures []time.Time
	lastSave time.Time
}

// Open loads the OAuth state from path (created on first save). Extra
// redirect hosts are added to DefaultRedirectHosts.
func Open(path string, keys *clients.Store, extraRedirectHosts []string) (*Server, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	s := &Server{
		path:          abs,
		keys:          keys,
		redirectHosts: map[string]bool{},
		now:           time.Now,
		logf:          log.Printf,
		resources:     map[string]bool{},
		apps:          map[string]*App{},
		grants:        map[string]*Grant{},
		codes:         map[string]authCode{},
	}
	for _, h := range append(append([]string{}, DefaultRedirectHosts...), extraRedirectHosts...) {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			s.redirectHosts[h] = true
		}
	}
	data, err := os.ReadFile(abs)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		var f fileFormat
		if err := json.Unmarshal(data, &f); err != nil {
			return nil, fmt.Errorf("%s is not valid JSON: %w", abs, err)
		}
		for _, a := range f.Apps {
			if a != nil && a.ID != "" {
				s.apps[a.ID] = a
			}
		}
		for _, g := range f.Grants {
			if g != nil && g.ID != "" && s.apps[g.AppID] != nil {
				s.grants[g.ID] = g
			}
		}
	}
	return s, nil
}

// Path returns the file the OAuth state is saved in.
func (s *Server) Path() string { return s.path }

func hashOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// keyHash is what a grant stores instead of the client key.
func keyHash(key string) string { return hashOf("client-key:" + key) }

func sameHash(a, b string) bool {
	return len(a) == len(b) && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func randomString(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// clientKeyFor finds the client key a grant is bound to. It is gone when
// the key was deleted in the settings page.
func (s *Server) clientKeyFor(kh string) (clients.Client, bool) {
	for _, c := range s.keys.List() {
		if sameHash(keyHash(c.Key), kh) {
			return c, true
		}
	}
	return clients.Client{}, false
}

// grantByAccessLocked finds the grant holding an unexpired access token.
func (s *Server) grantByAccessLocked(token string) *Grant {
	h := hashOf(token)
	now := s.now()
	for _, g := range s.grants {
		for _, a := range g.Access {
			if sameHash(a.Hash, h) && now.Before(a.Expires) {
				return g
			}
		}
	}
	return nil
}

func (s *Server) grantByRefreshLocked(token string) *Grant {
	h := hashOf(token)
	for _, g := range s.grants {
		if sameHash(g.RefreshHash, h) {
			return g
		}
	}
	return nil
}

// newAccessLocked adds a new access token to g and returns it. Older
// tokens stay valid until they end, at most one of them, so calls already
// on their way during a refresh still work.
func (s *Server) newAccessLocked(g *Grant) string {
	now := s.now()
	tok := "sfm_at_" + randomString(32)
	kept := g.Access[:0]
	for _, a := range g.Access {
		if now.Before(a.Expires) {
			kept = append(kept, a)
		}
	}
	if len(kept) > 1 {
		kept = kept[len(kept)-1:]
	}
	g.Access = append(kept, AccessToken{Hash: hashOf(tok), Expires: now.Add(accessTTL)})
	return tok
}

// pruneLocked drops ended grants and apps that registered themselves but
// never signed in within a day.
func (s *Server) pruneLocked() {
	now := s.now()
	used := map[string]bool{}
	for id, g := range s.grants {
		if !now.Before(g.RefreshExpires) {
			delete(s.grants, id)
			continue
		}
		used[g.AppID] = true
	}
	for id, a := range s.apps {
		if !a.Manual && !used[id] && now.Sub(a.Created) > unusedClientTTL {
			delete(s.apps, id)
		}
	}
	for h, c := range s.codes {
		if !now.Before(c.expires) {
			delete(s.codes, h)
		}
	}
}

// makeRoomLocked keeps the number of registered apps under maxClients by
// removing the oldest app that has no sign-in. Registration is open to
// anyone who can reach the server, so it must not grow without end.
func (s *Server) makeRoomLocked() error {
	s.pruneLocked()
	for len(s.apps) >= maxClients {
		used := map[string]bool{}
		for _, g := range s.grants {
			used[g.AppID] = true
		}
		var oldest *App
		for _, a := range s.apps {
			if !a.Manual && !used[a.ID] && (oldest == nil || a.Created.Before(oldest.Created)) {
				oldest = a
			}
		}
		if oldest == nil {
			return errors.New("too many apps are signed in; revoke some in the settings page")
		}
		delete(s.apps, oldest.ID)
	}
	return nil
}

// failedKeyLocked records a wrong key on the Allow page.
func (s *Server) failedKeyLocked() { s.failures = append(s.failures, s.now()) }

// tooManyFailuresLocked reports whether the Allow page is locked for now.
func (s *Server) tooManyFailuresLocked() bool {
	cutoff := s.now().Add(-failureWindow)
	kept := s.failures[:0]
	for _, t := range s.failures {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	s.failures = kept
	return len(s.failures) >= maxFailures
}

// saveLocked writes the file atomically, as the client key store does.
func (s *Server) saveLocked() error {
	f := fileFormat{Version: 1}
	for _, a := range s.apps {
		f.Apps = append(f.Apps, a)
	}
	for _, g := range s.grants {
		f.Grants = append(f.Grants, g)
	}
	sort.Slice(f.Apps, func(i, j int) bool { return f.Apps[i].Created.Before(f.Apps[j].Created) })
	sort.Slice(f.Grants, func(i, j int) bool { return f.Grants[i].Created.Before(f.Grants[j].Created) })
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".oauth-*.json.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), s.path); err != nil {
		return err
	}
	s.lastSave = s.now()
	return nil
}

// AppView is one app, for the settings page. It holds no secrets.
type AppView struct {
	ID            string      `json:"id"`
	Name          string      `json:"name"`
	RedirectHosts []string    `json:"redirectHosts"`
	Created       time.Time   `json:"created"`
	Manual        bool        `json:"manual"`
	Grants        []GrantView `json:"grants"`
}

// GrantView is one sign-in of an app, for the settings page.
type GrantView struct {
	ID       string    `json:"id"`
	KeyLabel string    `json:"keyLabel"`
	KeyFound bool      `json:"keyFound"`
	Created  time.Time `json:"created"`
	LastUsed time.Time `json:"lastUsed"`
	Expires  time.Time `json:"expires"`
}

// Overview lists the apps that are signed in, and the apps made by hand,
// newest first.
func (s *Server) Overview() []AppView {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	byApp := map[string][]GrantView{}
	for _, g := range s.grants {
		v := GrantView{ID: g.ID, Created: g.Created, LastUsed: g.LastUsed, Expires: g.RefreshExpires}
		if c, ok := s.clientKeyFor(g.KeyHash); ok {
			v.KeyFound = true
			v.KeyLabel = c.Label
			if v.KeyLabel == "" {
				v.KeyLabel = c.Key[:6] + "…"
			}
		} else {
			v.KeyLabel = "(deleted key)"
		}
		byApp[g.AppID] = append(byApp[g.AppID], v)
	}
	out := []AppView{}
	for id, a := range s.apps {
		gs := byApp[id]
		if len(gs) == 0 && !a.Manual {
			continue
		}
		sort.Slice(gs, func(i, j int) bool { return gs[i].Created.After(gs[j].Created) })
		v := AppView{ID: a.ID, Name: a.Name, Created: a.Created, Manual: a.Manual, Grants: gs}
		if v.Grants == nil {
			v.Grants = []GrantView{}
		}
		seen := map[string]bool{}
		for _, u := range a.RedirectURIs {
			if h := redirectHost(u); h != "" && !seen[h] {
				seen[h] = true
				v.RedirectHosts = append(v.RedirectHosts, h)
			}
		}
		out = append(out, v)
	}
	latest := func(v AppView) time.Time {
		if len(v.Grants) > 0 {
			return v.Grants[0].Created
		}
		return v.Created
	}
	sort.Slice(out, func(i, j int) bool { return latest(out[i]).After(latest(out[j])) })
	return out
}

// CreateApp makes an app by hand, for an app (like the Gemini app) that is
// given a client ID and secret instead of registering itself. It returns
// the app and its secret, which is stored only as a hash and so can be
// shown only this once. redirectURIs are the addresses the app may be sent
// back to: https on any host, or http on this computer.
func (s *Server) CreateApp(name string, redirectURIs []string) (App, string, error) {
	var uris []string
	for _, u := range redirectURIs {
		if u = strings.TrimSpace(u); u != "" {
			uris = append(uris, u)
		}
	}
	if len(uris) == 0 || len(uris) > 10 {
		return App{}, "", errors.New("give one to ten redirect addresses")
	}
	for _, u := range uris {
		if !validManualRedirect(u) {
			return App{}, "", fmt.Errorf("not a usable redirect address (it must start with https://): %s", u)
		}
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = "App made by hand"
	}
	if len([]rune(name)) > 100 {
		name = string([]rune(name)[:100])
	}
	secret := "sfm_cs_" + randomString(32)
	a := &App{
		ID:           "sfm-app-" + randomString(16),
		Name:         name,
		RedirectURIs: uris,
		AuthMethod:   "client_secret_post",
		SecretHash:   hashOf(secret),
		Manual:       true,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.makeRoomLocked(); err != nil {
		return App{}, "", err
	}
	a.Created = s.now().UTC().Truncate(time.Second)
	s.apps[a.ID] = a
	if err := s.saveLocked(); err != nil {
		delete(s.apps, a.ID)
		return App{}, "", err
	}
	return *a, secret, nil
}

// RevokeGrant ends one sign-in at once.
func (s *Server) RevokeGrant(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.grants[id]
	if !ok {
		return errors.New("unknown sign-in")
	}
	delete(s.grants, id)
	if err := s.saveLocked(); err != nil {
		s.grants[id] = g
		return err
	}
	return nil
}

// RemoveApp removes an app and ends all its sign-ins at once.
func (s *Server) RemoveApp(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.apps[id]
	if !ok {
		return errors.New("unknown app")
	}
	removed := map[string]*Grant{}
	for gid, g := range s.grants {
		if g.AppID == id {
			removed[gid] = g
			delete(s.grants, gid)
		}
	}
	delete(s.apps, id)
	if err := s.saveLocked(); err != nil {
		s.apps[id] = a
		for gid, g := range removed {
			s.grants[gid] = g
		}
		return err
	}
	return nil
}

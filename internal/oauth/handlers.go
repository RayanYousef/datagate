package oauth

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/RayanYousef/datagate/internal/clients"
)

// Paths served by the OAuth handler.
const (
	ResourceMetadataPath = "/.well-known/oauth-protected-resource"
	ServerMetadataPath   = "/.well-known/oauth-authorization-server"
	OpenIDMetadataPath   = "/.well-known/openid-configuration"
	AuthorizePath        = "/oauth/authorize"
	TokenPath            = "/oauth/token"
	RegisterPath         = "/oauth/register"
	RevokePath           = "/oauth/revoke"
)

const maxForm = 64 << 10

// Handles reports whether path is one of the OAuth endpoints.
func Handles(path string) bool {
	return path == ResourceMetadataPath || strings.HasPrefix(path, ResourceMetadataPath+"/") ||
		path == ServerMetadataPath || strings.HasPrefix(path, ServerMetadataPath+"/") ||
		path == OpenIDMetadataPath || strings.HasPrefix(path, OpenIDMetadataPath+"/") ||
		strings.HasPrefix(path, "/oauth/")
}

var hostPattern = regexp.MustCompile(`^(\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9.-]+)(:[0-9]{1,5})?$`)

// baseURL is the public address the request came in on, like
// https://name.ngrok-free.dev or https://pc.tailnet.ts.net. The server
// listens on this computer only, so any other host name reached it through
// an https tunnel (ngrok or Tailscale Funnel, which both pass the public
// host name on). Plain http is used only for localhost.
func baseURL(r *http.Request) (string, bool) {
	host := strings.ToLower(r.Host)
	if !hostPattern.MatchString(host) {
		return "", false
	}
	name := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		name = h
	}
	name = strings.Trim(name, "[]")
	if ip := net.ParseIP(name); name == "localhost" || (ip != nil && ip.IsLoopback()) {
		return "http://" + host, true
	}
	return "https://" + host, true
}

// Protect serves a key-less MCP path (like /mcp) for apps that signed in
// with OAuth. A request with a valid access token is passed to next with
// its path changed to keyPrefix + the client key the token is bound to, so
// it is checked and served exactly as the key's own address. Any other
// request gets 401 with a pointer to the resource metadata, which is how an
// MCP client finds out that it has to sign in.
func (s *Server) Protect(resourcePath, keyPrefix string, next http.Handler) http.Handler {
	s.resMu.Lock()
	s.resources[resourcePath] = true
	s.resMu.Unlock()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base, ok := baseURL(r)
		if !ok {
			http.Error(w, "bad host", http.StatusBadRequest)
			return
		}
		meta := base + ResourceMetadataPath + resourcePath
		token, ok := bearerToken(r)
		if !ok {
			challenge(w, meta, "", "")
			s.logRequest(r, http.StatusUnauthorized, []string{"no access token, sent the sign-in pointer"})
			return
		}
		c, err := s.checkAccess(token)
		if err != nil {
			challenge(w, meta, "invalid_token", err.Error())
			s.logRequest(r, http.StatusUnauthorized, []string{err.Error()})
			return
		}
		r2 := r.Clone(r.Context())
		r2.URL.Path = keyPrefix + c.Key
		r2.URL.RawPath = ""
		r2.Header.Del("Authorization")
		s.serveSignedIn(w, r, r2, c, next)
	})
}

func bearerToken(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	if len(h) < 7 || !strings.EqualFold(h[:7], "Bearer ") {
		return "", false
	}
	t := strings.TrimSpace(h[7:])
	return t, t != ""
}

func challenge(w http.ResponseWriter, meta, code, desc string) {
	v := `Bearer resource_metadata="` + meta + `", scope="` + Scope + `"`
	if code != "" {
		v = `Bearer error="` + code + `", error_description="` + desc + `", resource_metadata="` + meta + `", scope="` + Scope + `"`
	}
	w.Header().Set("WWW-Authenticate", v)
	w.Header().Set("Access-Control-Expose-Headers", "WWW-Authenticate")
	http.Error(w, "sign-in required", http.StatusUnauthorized)
}

var errTokenInvalid = errors.New("the access token is unknown or has expired")
var errKeyGone = errors.New("the link this sign-in used was replaced; sign in again")

// checkAccess returns the client key an access token is bound to.
func (s *Server) checkAccess(token string) (clients.Client, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g := s.grantByAccessLocked(token)
	if g == nil {
		return clients.Client{}, errTokenInvalid
	}
	c, ok := s.clientKeyFor(g.KeyHash)
	if !ok {
		return clients.Client{}, errKeyGone
	}
	g.LastUsed = s.now()
	if s.now().Sub(s.lastSave) > saveUseEvery {
		_ = s.saveLocked()
	}
	return c, nil
}

// ServeHTTP serves the OAuth endpoints (see Handles), and logs each request.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rec := &logRecorder{ResponseWriter: w}
	s.serve(rec, r)
	status := rec.status
	if status == 0 {
		status = http.StatusOK
	}
	s.logRequest(r, status, rec.notes)
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	base, ok := baseURL(r)
	if !ok {
		http.Error(w, "bad host", http.StatusBadRequest)
		return
	}
	p := r.URL.Path
	if p != AuthorizePath {
		// Apps running in a browser (like the MCP Inspector) read these.
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, MCP-Protocol-Version")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	switch {
	case p == ResourceMetadataPath || strings.HasPrefix(p, ResourceMetadataPath+"/"):
		s.resourceMetadata(w, r, base, strings.TrimPrefix(p, ResourceMetadataPath))
	case p == ServerMetadataPath || strings.HasPrefix(p, ServerMetadataPath+"/") ||
		p == OpenIDMetadataPath || strings.HasPrefix(p, OpenIDMetadataPath+"/"):
		s.serverMetadata(w, r, base)
	case p == RegisterPath:
		s.register(w, r)
	case p == AuthorizePath:
		s.authorize(w, r, base)
	case p == TokenPath:
		s.token(w, r)
	case p == RevokePath:
		s.revoke(w, r)
	default:
		http.NotFound(w, r)
	}
}

func allowGet(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return false
	}
	return true
}

func allowPost(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	h.Set("Pragma", "no-cache")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func oauthError(w http.ResponseWriter, status int, code, desc string) {
	note(w, "error "+code+": "+desc)
	writeJSON(w, status, map[string]string{"error": code, "error_description": desc})
}

// resourceMetadata is RFC 9728 protected resource metadata. suffix is ""
// for the bare well-known address, or a key-less MCP path like "/mcp".
func (s *Server) resourceMetadata(w http.ResponseWriter, r *http.Request, base, suffix string) {
	if !allowGet(w, r) {
		return
	}
	if suffix == "/" {
		suffix = ""
	}
	if suffix != "" {
		s.resMu.RLock()
		known := s.resources[suffix]
		s.resMu.RUnlock()
		if !known {
			http.NotFound(w, r)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"resource":                 base + suffix,
		"authorization_servers":    []string{base},
		"scopes_supported":         []string{Scope},
		"bearer_methods_supported": []string{"header"},
		"resource_name":            "DataGate",
	})
}

// serverMetadata is RFC 8414 authorization server metadata. The issuer is
// the public address the request came in on, so the ngrok and the
// Tailscale address both work.
func (s *Server) serverMetadata(w http.ResponseWriter, r *http.Request, base string) {
	if !allowGet(w, r) {
		return
	}
	methods := []string{"none", "client_secret_post", "client_secret_basic"}
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                         base,
		"authorization_endpoint":                         base + AuthorizePath,
		"token_endpoint":                                 base + TokenPath,
		"registration_endpoint":                          base + RegisterPath,
		"revocation_endpoint":                            base + RevokePath,
		"response_types_supported":                       []string{"code"},
		"response_modes_supported":                       []string{"query"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          methods,
		"revocation_endpoint_auth_methods_supported":     methods,
		"scopes_supported":                               []string{Scope},
		"client_id_metadata_document_supported":          false,
		"authorization_response_iss_parameter_supported": true,
	})
}

// redirectHost returns the host of a redirect address, for display.
func redirectHost(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return ""
	}
	return strings.ToLower(p.Hostname())
}

// validRedirect accepts https addresses on an allowed host, and http on
// localhost. Fragments and user names are refused.
func (s *Server) validRedirect(u string) bool {
	if len(u) > 2000 {
		return false
	}
	p, err := url.Parse(u)
	if err != nil || p.Opaque != "" || p.Fragment != "" || p.User != nil || p.Host == "" {
		return false
	}
	host := strings.ToLower(p.Hostname())
	switch p.Scheme {
	case "https":
		return s.redirectHosts[host]
	case "http":
		ip := net.ParseIP(host)
		return host == "localhost" || (ip != nil && ip.IsLoopback())
	}
	return false
}

// validManualRedirect checks a redirect address typed on the settings page
// for an app made by hand: https on any host, or http on this computer.
func validManualRedirect(u string) bool {
	if len(u) > 2000 {
		return false
	}
	p, err := url.Parse(u)
	if err != nil || p.Opaque != "" || p.Fragment != "" || p.User != nil || p.Host == "" {
		return false
	}
	host := strings.ToLower(p.Hostname())
	switch p.Scheme {
	case "https":
		return true
	case "http":
		ip := net.ParseIP(host)
		return host == "localhost" || (ip != nil && ip.IsLoopback())
	}
	return false
}

// register is RFC 7591 dynamic client registration.
func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	if !allowPost(w, r) {
		return
	}
	var in struct {
		RedirectURIs            []string `json:"redirect_uris"`
		ClientName              string   `json:"client_name"`
		TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
		GrantTypes              []string `json:"grant_types"`
		ResponseTypes           []string `json:"response_types"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxForm)).Decode(&in); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "the body must be a JSON object")
		return
	}
	if len(in.RedirectURIs) == 0 || len(in.RedirectURIs) > 10 {
		oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "give one to ten redirect_uris")
		return
	}
	for _, u := range in.RedirectURIs {
		if !s.validRedirect(u) {
			oauthError(w, http.StatusBadRequest, "invalid_redirect_uri",
				"redirect address not allowed by this server: "+redirectHost(u))
			return
		}
	}
	for _, g := range in.GrantTypes {
		if g != "authorization_code" && g != "refresh_token" {
			oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "unsupported grant type: "+g)
			return
		}
	}
	for _, t := range in.ResponseTypes {
		if t != "code" {
			oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "unsupported response type: "+t)
			return
		}
	}
	method := in.TokenEndpointAuthMethod
	if method == "" {
		method = "none"
	}
	if method != "none" && method != "client_secret_post" && method != "client_secret_basic" {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "unsupported token_endpoint_auth_method: "+method)
		return
	}
	name := strings.TrimSpace(in.ClientName)
	if name == "" {
		name = "Unnamed app"
	}
	if len([]rune(name)) > 100 {
		name = string([]rune(name)[:100])
	}

	a := &App{
		ID:           "sfm-app-" + randomString(16),
		Name:         name,
		RedirectURIs: in.RedirectURIs,
		AuthMethod:   method,
	}
	var secret string
	if method != "none" {
		secret = "sfm_cs_" + randomString(32)
		a.SecretHash = hashOf(secret)
	}

	s.mu.Lock()
	if err := s.makeRoomLocked(); err != nil {
		s.mu.Unlock()
		oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", err.Error())
		return
	}
	a.Created = s.now().UTC().Truncate(time.Second)
	s.apps[a.ID] = a
	if err := s.saveLocked(); err != nil {
		delete(s.apps, a.ID)
		s.mu.Unlock()
		oauthError(w, http.StatusInternalServerError, "server_error", "could not save the registration")
		return
	}
	s.mu.Unlock()

	out := map[string]any{
		"client_id":                  a.ID,
		"client_id_issued_at":        a.Created.Unix(),
		"client_name":                a.Name,
		"redirect_uris":              a.RedirectURIs,
		"token_endpoint_auth_method": a.AuthMethod,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"scope":                      Scope,
	}
	if secret != "" {
		out["client_secret"] = secret
		out["client_secret_expires_at"] = 0
	}
	note(w, "registered "+a.ID+" ("+a.AuthMethod+")")
	writeJSON(w, http.StatusCreated, out)
}

// authRequest is a checked authorization request.
type authRequest struct {
	app                                  App
	redirectURI, state, challenge, scope string
	method, resource                     string
}

// authError is a problem with an authorization request. When the app or
// its redirect address is not known, the error is shown on a page;
// otherwise the browser is sent back to the app with it.
type authError struct {
	onPage     bool
	code, desc string
}

var challengePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43,128}$`)

func (s *Server) parseAuthorize(v url.Values) (authRequest, *authError) {
	var req authRequest
	s.mu.Lock()
	a := s.apps[v.Get("client_id")]
	var app App
	if a != nil {
		app = *a
	}
	s.mu.Unlock()
	if a == nil {
		return req, &authError{onPage: true, desc: "This app is not registered with the server (or its registration was removed). Remove the server in the app and add it again."}
	}
	req.app = app
	req.redirectURI = v.Get("redirect_uri")
	if req.redirectURI == "" && len(app.RedirectURIs) == 1 {
		req.redirectURI = app.RedirectURIs[0]
	}
	found := false
	for _, u := range app.RedirectURIs {
		if u == req.redirectURI {
			found = true
		}
	}
	if !found {
		return req, &authError{onPage: true, desc: "The app asked to be sent back to an address it did not register. Nothing was allowed."}
	}
	req.state = v.Get("state")
	if len(req.state) > 4096 {
		req.state = ""
		return req, &authError{code: "invalid_request", desc: "state is too long"}
	}
	if v.Get("response_type") != "code" {
		return req, &authError{code: "unsupported_response_type", desc: "only response_type=code is supported"}
	}
	// PKCE (S256) is required for apps without a secret. An app with a
	// secret (like Gemini) may leave it out, or use plain; its secret is
	// checked when it collects the tokens.
	req.challenge = v.Get("code_challenge")
	req.method = v.Get("code_challenge_method")
	confidential := app.SecretHash != ""
	switch {
	case req.challenge == "" && req.method == "" && confidential:
	case !challengePattern.MatchString(req.challenge):
		return req, &authError{code: "invalid_request", desc: "a PKCE code_challenge is required"}
	case req.method == "S256":
	case (req.method == "plain" || req.method == "") && confidential:
		req.method = "plain"
	default:
		return req, &authError{code: "invalid_request", desc: "code_challenge_method must be S256"}
	}
	req.scope = v.Get("scope")
	req.resource = v.Get("resource")
	if len(req.scope) > 500 || len(req.resource) > 500 {
		return req, &authError{code: "invalid_request", desc: "scope or resource is too long"}
	}
	return req, nil
}

// authorize shows the Allow page (GET) and handles its answer (POST).
func (s *Server) authorize(w http.ResponseWriter, r *http.Request, base string) {
	var v url.Values
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		v = r.URL.Query()
	case http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, maxForm)
		if err := r.ParseForm(); err != nil {
			showError(w, http.StatusBadRequest, "The form could not be read.")
			return
		}
		v = r.PostForm
	default:
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	req, aerr := s.parseAuthorize(v)
	if aerr != nil {
		if aerr.onPage {
			showError(w, http.StatusBadRequest, aerr.desc)
		} else {
			sendBack(w, req.redirectURI, url.Values{"error": {aerr.code}, "error_description": {aerr.desc}, "state": {req.state}, "iss": {base}})
		}
		return
	}
	page := consentPage{
		AppName:      req.app.Name,
		Host:         strings.TrimPrefix(strings.TrimPrefix(base, "https://"), "http://"),
		RedirectHost: redirectHost(req.redirectURI),
		Fields: []hiddenField{
			{"client_id", req.app.ID}, {"redirect_uri", req.redirectURI}, {"response_type", "code"},
			{"code_challenge", req.challenge}, {"code_challenge_method", req.method},
			{"state", req.state}, {"scope", req.scope}, {"resource", req.resource},
		},
	}
	if r.Method != http.MethodPost {
		note(w, "showed the Allow page")
		showConsent(w, http.StatusOK, page)
		return
	}
	if v.Get("decision") != "allow" {
		sendBack(w, req.redirectURI, url.Values{"error": {"access_denied"}, "error_description": {"the owner pressed Deny"}, "state": {req.state}, "iss": {base}})
		return
	}

	key := extractKey(v.Get("client_key"))
	s.mu.Lock()
	if s.tooManyFailuresLocked() {
		s.mu.Unlock()
		page.Error = "Too many wrong links were entered. Wait 10 minutes and try again."
		showConsent(w, http.StatusTooManyRequests, page)
		return
	}
	c, known := clients.Client{}, false
	if clients.ValidKey(key) {
		c, known = s.keys.Get(key)
	}
	if !known {
		note(w, "wrong client key entered")
		s.failedKeyLocked()
		s.mu.Unlock()
		page.Error = "That is not your DataGate link. Copy the link from DataGate's settings page."
		showConsent(w, http.StatusForbidden, page)
		return
	}
	code := "sfm_ac_" + randomString(32)
	s.pruneLocked()
	if len(s.codes) >= maxCodes {
		s.mu.Unlock()
		page.Error = "Too many sign-ins are in progress. Try again in a few minutes."
		showConsent(w, http.StatusServiceUnavailable, page)
		return
	}
	s.codes[hashOf(code)] = authCode{
		appID:       req.app.ID,
		redirectURI: req.redirectURI,
		challenge:   req.challenge,
		method:      req.method,
		keyHash:     keyHash(c.Key),
		expires:     s.now().Add(codeTTL),
	}
	s.mu.Unlock()
	note(w, "allowed with key "+labelOf(c))
	sendBack(w, req.redirectURI, url.Values{"code": {code}, "state": {req.state}, "iss": {base}})
}

// extractKey accepts a bare client key, or a whole client address
// (…/mcp/<key> or …/github/<key>) pasted from the settings page.
func extractKey(in string) string {
	in = strings.TrimSpace(in)
	if i := strings.IndexAny(in, "?#"); i >= 0 {
		in = in[:i]
	}
	in = strings.TrimRight(in, "/")
	if i := strings.LastIndex(in, "/"); i >= 0 {
		in = in[i+1:]
	}
	return in
}

// sendBack sends the browser to the app's redirect address with params, by
// a 303 redirect (the usual OAuth way). The body is a page with a refresh
// tag and a Continue link, for a browser that does not follow the redirect.
// No page here sets a CSP form-action, which is what made browsers drop a
// redirect after the form post to Gemini's Google relay.
func sendBack(w http.ResponseWriter, redirectURI string, params url.Values) {
	u, err := url.Parse(redirectURI)
	if err != nil {
		showError(w, http.StatusBadRequest, "The app's redirect address is not valid.")
		return
	}
	q := u.Query()
	for k, vs := range params {
		for _, v := range vs {
			if v != "" {
				q.Set(k, v)
			}
		}
	}
	u.RawQuery = q.Encode()
	how := "by 303 redirect to " + u.Host + ", state "
	if params.Get("state") != "" {
		how += "included"
	} else {
		how += "not sent by the app"
	}
	if e := params.Get("error"); e != "" {
		note(w, "sent back to the app with error "+e+": "+params.Get("error_description")+" ("+how+")")
	} else {
		note(w, "sent back to the app with a code ("+how+")")
	}
	showContinue(w, u.String())
}

// clientAuth finds the app calling the token or revoke endpoint and checks
// its secret when it has one.
func (s *Server) clientAuth(r *http.Request) (*App, bool) {
	id, secret, basic := r.BasicAuth()
	if basic {
		if u, err := url.QueryUnescape(id); err == nil {
			id = u
		}
		if u, err := url.QueryUnescape(secret); err == nil {
			secret = u
		}
	} else {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	a := s.apps[id]
	if a == nil {
		return nil, false
	}
	if a.SecretHash != "" && !sameHash(hashOf(secret), a.SecretHash) {
		return nil, false
	}
	return a, true
}

// parseBody reads a form body, or a JSON object of strings, into r.PostForm.
func parseBody(w http.ResponseWriter, r *http.Request) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if ct == "application/json" {
		var m map[string]any
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
			return err
		}
		r.PostForm = url.Values{}
		for k, v := range m {
			if s, ok := v.(string); ok {
				r.PostForm.Set(k, s)
			}
		}
		return nil
	}
	return r.ParseForm()
}

func pkceOK(verifier, challenge, method string) bool {
	if len(verifier) < 43 || len(verifier) > 128 {
		return false
	}
	if method == "plain" {
		return sameHash(verifier, challenge)
	}
	sum := sha256.Sum256([]byte(verifier))
	return sameHash(base64.RawURLEncoding.EncodeToString(sum[:]), challenge)
}

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope"`
}

// token is the token endpoint: authorization_code (with PKCE) and
// refresh_token. As Google asks for Gemini, a refresh returns the same
// refresh token with its end moved later, instead of a new one.
func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	if !allowPost(w, r) {
		return
	}
	if err := parseBody(w, r); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", "the body could not be read")
		return
	}
	v := r.PostForm
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.clientAuth(r)
	if !ok {
		if _, _, basic := r.BasicAuth(); basic {
			w.Header().Set("WWW-Authenticate", `Basic realm="oauth"`)
		}
		oauthError(w, http.StatusUnauthorized, "invalid_client", "unknown app or wrong client secret")
		return
	}
	now := s.now()
	switch v.Get("grant_type") {
	case "authorization_code":
		h := hashOf(v.Get("code"))
		c, found := s.codes[h]
		delete(s.codes, h) // a code works once
		if !found || !now.Before(c.expires) || c.appID != a.ID {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the code is unknown, used or expired")
			return
		}
		if ru := v.Get("redirect_uri"); ru != "" && ru != c.redirectURI {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "redirect_uri does not match")
			return
		}
		// A code without a challenge was given only to an app with a
		// secret, and clientAuth has checked that secret.
		if c.challenge != "" && !pkceOK(v.Get("code_verifier"), c.challenge, c.method) {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "code_verifier does not match the code_challenge")
			return
		}
		if c.challenge == "" && a.SecretHash == "" {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "a PKCE code_verifier is required")
			return
		}
		if _, ok := s.clientKeyFor(c.keyHash); !ok {
			oauthError(w, http.StatusBadRequest, "invalid_grant", errKeyGone.Error())
			return
		}
		g := &Grant{
			ID:             randomString(12),
			AppID:          a.ID,
			KeyHash:        c.keyHash,
			Scope:          Scope,
			RefreshExpires: now.Add(refreshTTL),
			Created:        now,
			LastUsed:       now,
		}
		refresh := "sfm_rt_" + randomString(32)
		g.RefreshHash = hashOf(refresh)
		access := s.newAccessLocked(g)
		s.grants[g.ID] = g
		if err := s.saveLocked(); err != nil {
			delete(s.grants, g.ID)
			oauthError(w, http.StatusInternalServerError, "server_error", "could not save the sign-in")
			return
		}
		note(w, "tokens issued")
		writeJSON(w, http.StatusOK, tokenResponse{access, "Bearer", int(accessTTL.Seconds()), refresh, Scope})

	case "refresh_token":
		refresh := v.Get("refresh_token")
		g := s.grantByRefreshLocked(refresh)
		if g == nil || g.AppID != a.ID {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the refresh token is unknown or was revoked")
			return
		}
		if !now.Before(g.RefreshExpires) {
			delete(s.grants, g.ID)
			_ = s.saveLocked()
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the refresh token has expired")
			return
		}
		if _, ok := s.clientKeyFor(g.KeyHash); !ok {
			oauthError(w, http.StatusBadRequest, "invalid_grant", errKeyGone.Error())
			return
		}
		prev := *g
		prev.Access = append([]AccessToken(nil), g.Access...)
		access := s.newAccessLocked(g)
		g.RefreshExpires = now.Add(refreshTTL)
		g.LastUsed = now
		if err := s.saveLocked(); err != nil {
			*g = prev
			oauthError(w, http.StatusInternalServerError, "server_error", "could not save the sign-in")
			return
		}
		note(w, "tokens refreshed")
		writeJSON(w, http.StatusOK, tokenResponse{access, "Bearer", int(accessTTL.Seconds()), refresh, Scope})

	default:
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "use authorization_code or refresh_token")
	}
}

// revoke is RFC 7009 token revocation. Revoking either token of a sign-in
// ends the whole sign-in. The answer is 200 even for unknown tokens.
func (s *Server) revoke(w http.ResponseWriter, r *http.Request) {
	if !allowPost(w, r) {
		return
	}
	if err := parseBody(w, r); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", "the body could not be read")
		return
	}
	token := r.PostForm.Get("token")
	s.mu.Lock()
	defer s.mu.Unlock()
	g := s.grantByRefreshLocked(token)
	if g == nil {
		g = s.grantByAccessLocked(token)
	}
	if g != nil {
		if a, ok := s.clientAuth(r); ok && a.ID == g.AppID {
			delete(s.grants, g.ID)
			if err := s.saveLocked(); err != nil {
				s.grants[g.ID] = g
				oauthError(w, http.StatusInternalServerError, "server_error", "could not save")
				return
			}
			note(w, "sign-in revoked by the app")
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
}

// logRecorder notes the status of an OAuth response, and short notes the
// handlers add, for the request log.
type logRecorder struct {
	http.ResponseWriter
	status int
	notes  []string
}

func (l *logRecorder) WriteHeader(code int) {
	if l.status == 0 {
		l.status = code
	}
	l.ResponseWriter.WriteHeader(code)
}

func (l *logRecorder) Write(b []byte) (int, error) {
	if l.status == 0 {
		l.status = http.StatusOK
	}
	return l.ResponseWriter.Write(b)
}

// note adds text to the request log line. Never pass it a secret, a code,
// a token or a client key.
func note(w http.ResponseWriter, text string) {
	if l, ok := w.(*logRecorder); ok {
		l.notes = append(l.notes, text)
	}
}

// labelOf names a client key for the log without showing the key.
func labelOf(c clients.Client) string {
	if c.Label != "" {
		return strconv.Quote(c.Label)
	}
	return c.Key[:4] + "…"
}

// logRequest writes one line about an OAuth request: what was asked, by
// which app, and what was answered. It reads only fields that are not
// secret (no client key, code, token, verifier, secret or state).
// logPath hides a key that an app put after /mcp/ or /github/ (for
// example when it looks for sign-in details under a keyed link), so the
// log never holds a key.
func logPath(p string) string {
	for _, pre := range []string{"/mcp/", "/github/"} {
		if i := strings.Index(p, pre); i >= 0 && len(p) > i+len(pre) {
			return p[:i+len(pre)] + "<key>"
		}
	}
	return p
}

func (s *Server) logRequest(r *http.Request, status int, notes []string) {
	if s.logf == nil {
		return
	}
	get := func(k string) string {
		if v := r.URL.Query().Get(k); v != "" {
			return v
		}
		if r.PostForm != nil {
			return r.PostForm.Get(k)
		}
		return ""
	}
	parts := []string{"oauth:", r.Method, r.Host + logPath(r.URL.Path), "->", strconv.Itoa(status)}
	add := func(k, v string) {
		if v != "" {
			if len(v) > 120 {
				v = v[:120] + "…"
			}
			parts = append(parts, k+"="+strconv.Quote(v))
		}
	}
	clientAuth := ""
	id := get("client_id")
	if bid, _, ok := r.BasicAuth(); ok {
		clientAuth = "basic"
		if u, err := url.QueryUnescape(bid); err == nil {
			bid = u
		}
		if id == "" {
			id = bid
		}
	} else if get("client_secret") != "" {
		clientAuth = "post"
	}
	add("client_id", id)
	add("client_auth", clientAuth)
	if ru := get("redirect_uri"); ru != "" {
		add("redirect_host", redirectHost(ru))
	}
	add("response_type", get("response_type"))
	add("grant_type", get("grant_type"))
	if r.URL.Path == AuthorizePath {
		pkce := "none"
		if get("code_challenge") != "" {
			pkce = get("code_challenge_method")
			if pkce == "" {
				pkce = "plain"
			}
		}
		add("pkce", pkce)
		add("scope", get("scope"))
		add("resource", get("resource"))
	}
	if r.URL.Path == TokenPath {
		verifier := "no"
		if get("code_verifier") != "" {
			verifier = "yes"
		}
		add("verifier", verifier)
	}
	add("ua", r.UserAgent())
	if len(notes) > 0 {
		n := strings.Join(notes, "; ")
		if len(n) > 300 {
			n = n[:300] + "…"
		}
		parts = append(parts, "note="+strconv.Quote(n))
	}
	s.logf("%s", strings.Join(parts, " "))
}

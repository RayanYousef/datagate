package oauth

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/RayanYousef/datagate/internal/clients"
)

type testEnv struct {
	t      *testing.T
	keys   *clients.Store
	oauth  *Server
	srv    *httptest.Server
	key    string
	seen   *http.Request // last request that reached the protected handler
	client *http.Client
}

const gemini = "https://oauth-redirect.googleusercontent.com/r/my-project"

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	dir := t.TempDir()
	keys, err := clients.Open(filepath.Join(dir, "sessions.json"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := keys.Put(clients.Client{Key: clients.NewKey(), Label: "gemini key", Folder: dir, Mode: clients.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	o, err := Open(filepath.Join(dir, "oauth.json"), keys, nil)
	if err != nil {
		t.Fatal(err)
	}
	e := &testEnv{t: t, keys: keys, oauth: o, key: c.Key}
	protected := o.Protect("/mcp", "/mcp/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.seen = r
		io.WriteString(w, "ok")
	}))
	e.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/mcp":
			protected.ServeHTTP(w, r)
		case Handles(r.URL.Path):
			o.ServeHTTP(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(e.srv.Close)
	e.client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return e
}

func (e *testEnv) do(req *http.Request) (*http.Response, string) {
	e.t.Helper()
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

func (e *testEnv) get(path string) (*http.Response, string) {
	req, _ := http.NewRequest(http.MethodGet, e.srv.URL+path, nil)
	return e.do(req)
}

func (e *testEnv) postForm(path string, v url.Values) (*http.Response, string) {
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+path, strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return e.do(req)
}

func (e *testEnv) register(body string) map[string]any {
	e.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+RegisterPath, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, b := e.do(req)
	if resp.StatusCode != http.StatusCreated {
		e.t.Fatalf("register: %d %s", resp.StatusCode, b)
	}
	var out map[string]any
	json.Unmarshal([]byte(b), &out)
	return out
}

var continueRe = regexp.MustCompile(`href="([^"]+)"`)

// continueURL reads where the "returning to the app" page sends the browser.
func continueURL(t *testing.T, body string) *url.URL {
	t.Helper()
	m := continueRe.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no continue link in %s", body)
	}
	u, err := url.Parse(html.UnescapeString(m[1]))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, `content="0;url=`+html.EscapeString(u.String())) &&
		!strings.Contains(body, `content="0;url=`+m[1]) {
		t.Fatalf("refresh tag does not match the link:\n%s", body)
	}
	return u
}

func challengeFor(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (e *testEnv) authorize(clientID, verifier, key string) (*http.Response, string) {
	return e.postForm(AuthorizePath, url.Values{
		"client_id": {clientID}, "redirect_uri": {gemini}, "response_type": {"code"},
		"code_challenge": {challengeFor(verifier)}, "code_challenge_method": {"S256"},
		"state": {"xyz&a=b"}, "scope": {"mcp"}, "client_key": {key}, "decision": {"allow"},
	})
}

func TestFullFlow(t *testing.T) {
	e := newTestEnv(t)

	// An MCP request without a token gets 401 that points at the metadata.
	resp, _ := e.postForm("/mcp", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no token: %d", resp.StatusCode)
	}
	wa := resp.Header.Get("WWW-Authenticate")
	if !strings.Contains(wa, `resource_metadata="`+e.srv.URL+ResourceMetadataPath+`/mcp"`) {
		t.Fatalf("WWW-Authenticate = %q", wa)
	}

	resp, body := e.get(ResourceMetadataPath + "/mcp")
	var prm map[string]any
	json.Unmarshal([]byte(body), &prm)
	if resp.StatusCode != 200 || prm["resource"] != e.srv.URL+"/mcp" {
		t.Fatalf("resource metadata: %d %s", resp.StatusCode, body)
	}
	if resp, _ := e.get(ResourceMetadataPath + "/other"); resp.StatusCode != 404 {
		t.Fatalf("unknown resource: %d", resp.StatusCode)
	}
	resp, body = e.get(ServerMetadataPath)
	var asm map[string]any
	json.Unmarshal([]byte(body), &asm)
	if resp.StatusCode != 200 || asm["issuer"] != e.srv.URL || asm["registration_endpoint"] != e.srv.URL+RegisterPath {
		t.Fatalf("server metadata: %d %s", resp.StatusCode, body)
	}
	if resp, _ := e.get(OpenIDMetadataPath); resp.StatusCode != 200 {
		t.Fatalf("openid-configuration: %d", resp.StatusCode)
	}

	app := e.register(`{"client_name":"Gemini","redirect_uris":["` + gemini + `"],"logo_uri":"x"}`)
	id := app["client_id"].(string)
	if _, has := app["client_secret"]; has {
		t.Fatal("public client got a secret")
	}

	// The Allow page.
	q := url.Values{"client_id": {id}, "redirect_uri": {gemini}, "response_type": {"code"},
		"code_challenge": {challengeFor(strings.Repeat("v", 50))}, "code_challenge_method": {"S256"}, "state": {"s1"}}
	resp, body = e.get(AuthorizePath + "?" + q.Encode())
	if resp.StatusCode != 200 || !strings.Contains(body, "Allow Gemini to use DataGate?") || strings.Contains(resp.Header.Get("Content-Security-Policy"), "form-action") {
		t.Fatalf("consent page: %d %s", resp.StatusCode, body)
	}

	// A wrong key is refused and nothing goes back to the app.
	verifier := strings.Repeat("a", 64)
	resp, body = e.authorize(id, verifier, clients.NewKey())
	if resp.StatusCode != http.StatusForbidden || strings.Contains(body, "code=") {
		t.Fatalf("wrong key: %d %s", resp.StatusCode, body)
	}

	// The right key, pasted as a whole address.
	resp, body = e.authorize(id, verifier, "https://x.ngrok-free.dev/mcp/"+e.key+"/")
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("allow: %d %s", resp.StatusCode, body)
	}
	back := continueURL(t, body)
	if loc := resp.Header.Get("Location"); loc != back.String() || strings.Contains(resp.Header.Get("Content-Security-Policy"), "form-action") {
		t.Fatalf("Location %q, page link %q", loc, back)
	}
	if back.Host != "oauth-redirect.googleusercontent.com" || back.Path != "/r/my-project" ||
		back.Query().Get("state") != "xyz&a=b" || back.Query().Get("iss") != e.srv.URL {
		t.Fatalf("sent back to %s", back)
	}
	code := back.Query().Get("code")
	if strings.Contains(body, e.key) {
		t.Fatal("the client key appears in the page")
	}

	// A wrong verifier burns the code.
	resp, body = e.postForm(TokenPath, url.Values{"grant_type": {"authorization_code"}, "code": {code},
		"redirect_uri": {gemini}, "client_id": {id}, "code_verifier": {strings.Repeat("b", 64)}})
	if resp.StatusCode != 400 {
		t.Fatalf("bad verifier: %d %s", resp.StatusCode, body)
	}
	resp, body = e.postForm(TokenPath, url.Values{"grant_type": {"authorization_code"}, "code": {code},
		"redirect_uri": {gemini}, "client_id": {id}, "code_verifier": {verifier}})
	if resp.StatusCode != 400 {
		t.Fatalf("reused code: %d %s", resp.StatusCode, body)
	}

	resp, body = e.authorize(id, verifier, e.key)
	code = continueURL(t, body).Query().Get("code")
	resp, body = e.postForm(TokenPath, url.Values{"grant_type": {"authorization_code"}, "code": {code},
		"redirect_uri": {gemini}, "client_id": {id}, "code_verifier": {verifier}})
	if resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("token: %d %s", resp.StatusCode, body)
	}
	var tok tokenResponse
	json.Unmarshal([]byte(body), &tok)
	if tok.AccessToken == "" || tok.RefreshToken == "" || tok.TokenType != "Bearer" {
		t.Fatalf("token = %s", body)
	}

	call := func(token string) int {
		req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/mcp", strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer "+token)
		e.seen = nil
		resp, _ := e.do(req)
		return resp.StatusCode
	}
	if st := call(tok.AccessToken); st != 200 || e.seen.URL.Path != "/mcp/"+e.key || e.seen.Header.Get("Authorization") != "" {
		t.Fatalf("call with token: %d %+v", st, e.seen)
	}
	if st := call("nope"); st != 401 {
		t.Fatalf("bad token: %d", st)
	}

	// Refresh keeps the same refresh token; the old access token still works
	// until it ends.
	resp, body = e.postForm(TokenPath, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok.RefreshToken}, "client_id": {id}})
	var tok2 tokenResponse
	json.Unmarshal([]byte(body), &tok2)
	if resp.StatusCode != 200 || tok2.RefreshToken != tok.RefreshToken || tok2.AccessToken == tok.AccessToken {
		t.Fatalf("refresh: %d %s", resp.StatusCode, body)
	}
	if call(tok2.AccessToken) != 200 || call(tok.AccessToken) != 200 {
		t.Fatal("access tokens after refresh")
	}

	// Access token expiry.
	real := e.oauth.now
	e.oauth.now = func() time.Time { return real().Add(2 * time.Hour) }
	if call(tok2.AccessToken) != 401 {
		t.Fatal("expired access token accepted")
	}
	e.oauth.now = real

	// State survives a restart.
	o2, err := Open(e.oauth.Path(), e.keys, nil)
	if err != nil {
		t.Fatal(err)
	}
	if k, err := o2.checkAccess(tok2.AccessToken); err != nil || k.Key != e.key {
		t.Fatalf("after reload: %q %v", k.Label, err)
	}
	ov := e.oauth.Overview()
	if len(ov) != 1 || ov[0].Name != "Gemini" || len(ov[0].Grants) != 1 || ov[0].Grants[0].KeyLabel != "gemini key" {
		t.Fatalf("overview = %+v", ov)
	}

	// Deleting the client key cuts the app off.
	if err := e.keys.Delete(e.key); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	if call(tok2.AccessToken) != 401 {
		t.Fatal("token works after its key was deleted")
	}
}

func TestRevokeAndDeny(t *testing.T) {
	e := newTestEnv(t)
	id := e.register(`{"client_name":"Gemini","redirect_uris":["` + gemini + `"]}`)["client_id"].(string)

	resp, body := e.postForm(AuthorizePath, url.Values{
		"client_id": {id}, "redirect_uri": {gemini}, "response_type": {"code"},
		"code_challenge": {challengeFor(strings.Repeat("a", 64))}, "code_challenge_method": {"S256"},
		"state": {"s"}, "decision": {"deny"},
	})
	if back := continueURL(t, body); back.Query().Get("error") != "access_denied" || back.Query().Get("state") != "s" || resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("deny: %d %s", resp.StatusCode, body)
	}

	verifier := strings.Repeat("c", 60)
	_, body = e.authorize(id, verifier, e.key)
	code := continueURL(t, body).Query().Get("code")
	_, body = e.postForm(TokenPath, url.Values{"grant_type": {"authorization_code"}, "code": {code},
		"client_id": {id}, "code_verifier": {verifier}})
	var tok tokenResponse
	json.Unmarshal([]byte(body), &tok)
	if tok.AccessToken == "" {
		t.Fatalf("token: %s", body)
	}
	resp, _ = e.postForm(RevokePath, url.Values{"token": {tok.RefreshToken}, "client_id": {id}})
	if resp.StatusCode != 200 {
		t.Fatalf("revoke: %d", resp.StatusCode)
	}
	if _, err := e.oauth.checkAccess(tok.AccessToken); err == nil {
		t.Fatal("token works after revoke")
	}
	resp, _ = e.postForm(TokenPath, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok.RefreshToken}, "client_id": {id}})
	if resp.StatusCode != 400 {
		t.Fatalf("refresh after revoke: %d", resp.StatusCode)
	}
}

func TestConfidentialClient(t *testing.T) {
	e := newTestEnv(t)
	app := e.register(`{"client_name":"C","redirect_uris":["` + gemini + `"],"token_endpoint_auth_method":"client_secret_basic"}`)
	id, secret := app["client_id"].(string), app["client_secret"].(string)
	verifier := strings.Repeat("d", 60)
	_, body := e.authorize(id, verifier, e.key)
	code := continueURL(t, body).Query().Get("code")

	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {gemini}, "code_verifier": {verifier}}
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+TokenPath, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(id, "wrong")
	if resp, _ := e.do(req); resp.StatusCode != 401 {
		t.Fatalf("wrong secret: %d", resp.StatusCode)
	}
	// The code was not used by the failed try (the app was refused first).
	req, _ = http.NewRequest(http.MethodPost, e.srv.URL+TokenPath, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(url.QueryEscape(id), url.QueryEscape(secret))
	if resp, b := e.do(req); resp.StatusCode != 200 {
		t.Fatalf("right secret: %d %s", resp.StatusCode, b)
	}
}

func TestRegistrationRules(t *testing.T) {
	e := newTestEnv(t)
	for _, body := range []string{
		`{"redirect_uris":["https://evil.example.com/cb"]}`,
		`{"redirect_uris":["http://evil.example.com/cb"]}`,
		`{"redirect_uris":["https://oauth-redirect.googleusercontent.com/r/x#frag"]}`,
		`{"redirect_uris":[]}`,
		`{"redirect_uris":["` + gemini + `"],"token_endpoint_auth_method":"private_key_jwt"}`,
		`not json`,
	} {
		req, _ := http.NewRequest(http.MethodPost, e.srv.URL+RegisterPath, strings.NewReader(body))
		if resp, b := e.do(req); resp.StatusCode != 400 {
			t.Errorf("%s: %d %s", body, resp.StatusCode, b)
		}
	}
	e.register(`{"redirect_uris":["http://localhost:6274/oauth/callback"]}`)
	e.register(`{"redirect_uris":["https://claude.ai/api/mcp/auth_callback"]}`)

	// An unknown redirect address is shown on a page, never followed.
	id := e.register(`{"redirect_uris":["` + gemini + `"]}`)["client_id"].(string)
	q := url.Values{"client_id": {id}, "redirect_uri": {"https://oauth-redirect.googleusercontent.com/r/other"}, "response_type": {"code"},
		"code_challenge": {challengeFor(strings.Repeat("v", 50))}, "code_challenge_method": {"S256"}}
	resp, body := e.get(AuthorizePath + "?" + q.Encode())
	if resp.StatusCode != 400 || strings.Contains(body, "href=") {
		t.Fatalf("unregistered redirect: %d %s", resp.StatusCode, body)
	}
	// Missing PKCE goes back to the app as an error.
	q.Set("redirect_uri", gemini)
	q.Del("code_challenge")
	_, body = e.get(AuthorizePath + "?" + q.Encode())
	if continueURL(t, body).Query().Get("error") != "invalid_request" {
		t.Fatalf("no PKCE: %s", body)
	}
}

func TestWrongKeysLockTheAllowPage(t *testing.T) {
	e := newTestEnv(t)
	id := e.register(`{"redirect_uris":["` + gemini + `"]}`)["client_id"].(string)
	for i := 0; i < maxFailures; i++ {
		e.authorize(id, strings.Repeat("a", 64), "wrong-key-"+strings.Repeat("x", 20))
	}
	if resp, _ := e.authorize(id, strings.Repeat("a", 64), e.key); resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status %d, want 429", resp.StatusCode)
	}
}

func TestBaseURL(t *testing.T) {
	for host, want := range map[string]string{
		"name.ngrok-free.dev": "https://name.ngrok-free.dev",
		"pc.tail1234.ts.net":  "https://pc.tail1234.ts.net",
		"127.0.0.1:8090":      "http://127.0.0.1:8090",
		"localhost:8090":      "http://localhost:8090",
		"[::1]:8090":          "http://[::1]:8090",
		"evil.com\"><script>": "",
		"a.com/path":          "",
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Host = host
		got, ok := baseURL(r)
		if got != want || ok != (want != "") {
			t.Errorf("%q: got %q %v, want %q", host, got, ok, want)
		}
	}
}

func TestExtractKey(t *testing.T) {
	k := clients.NewKey()
	for _, in := range []string{k, " " + k + " ", "https://h/mcp/" + k, "https://h/github/" + k + "/", "https://h/mcp/" + k + "?x=1"} {
		if got := extractKey(in); got != k {
			t.Errorf("%q: got %q", in, got)
		}
	}
}

func TestManualAppWithoutPKCE(t *testing.T) {
	e := newTestEnv(t)
	var logged []string
	e.oauth.logf = func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) }

	if _, _, err := e.oauth.CreateApp("x", []string{"ftp://h/cb"}); err == nil {
		t.Fatal("ftp redirect accepted")
	}
	if _, _, err := e.oauth.CreateApp("x", nil); err == nil {
		t.Fatal("no redirect accepted")
	}
	app, secret, err := e.oauth.CreateApp("Gemini by hand", []string{" " + gemini + " ", ""})
	if err != nil {
		t.Fatal(err)
	}
	if !app.Manual || len(app.RedirectURIs) != 1 || app.RedirectURIs[0] != gemini || secret == "" {
		t.Fatalf("app = %+v", app)
	}

	// No PKCE: allowed for an app with a secret.
	resp, body := e.postForm(AuthorizePath, url.Values{
		"client_id": {app.ID}, "redirect_uri": {gemini}, "response_type": {"code"},
		"state": {"st"}, "client_key": {e.key}, "decision": {"allow"},
	})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("allow: %d %s", resp.StatusCode, body)
	}
	code := continueURL(t, body).Query().Get("code")
	if code == "" {
		t.Fatalf("no code: %s", body)
	}
	// Without the secret the code is refused, and it is not used up.
	resp, _ = e.postForm(TokenPath, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {app.ID}})
	if resp.StatusCode != 401 {
		t.Fatalf("no secret: %d", resp.StatusCode)
	}
	resp, body = e.postForm(TokenPath, url.Values{"grant_type": {"authorization_code"}, "code": {code},
		"redirect_uri": {gemini}, "client_id": {app.ID}, "client_secret": {secret}})
	if resp.StatusCode != 200 {
		t.Fatalf("token: %d %s", resp.StatusCode, body)
	}
	var tok tokenResponse
	json.Unmarshal([]byte(body), &tok)

	// plain PKCE also works for it.
	resp, body = e.postForm(AuthorizePath, url.Values{
		"client_id": {app.ID}, "redirect_uri": {gemini}, "response_type": {"code"},
		"code_challenge": {strings.Repeat("p", 50)}, "code_challenge_method": {"plain"},
		"client_key": {e.key}, "decision": {"allow"},
	})
	code = continueURL(t, body).Query().Get("code")
	resp, body = e.postForm(TokenPath, url.Values{"grant_type": {"authorization_code"}, "code": {code},
		"client_id": {app.ID}, "client_secret": {secret}, "code_verifier": {strings.Repeat("p", 50)}})
	if resp.StatusCode != 200 {
		t.Fatalf("plain PKCE: %d %s", resp.StatusCode, body)
	}

	// Kept after a day, unlike apps that registered themselves, and listed.
	real := e.oauth.now
	e.oauth.now = func() time.Time { return real().Add(48 * time.Hour) }
	ov := e.oauth.Overview()
	e.oauth.now = real
	if len(ov) != 1 || !ov[0].Manual || ov[0].ID != app.ID {
		t.Fatalf("overview = %+v", ov)
	}

	// The log names what happened but holds no secrets.
	all := strings.Join(logged, "\n")
	for _, secretPart := range []string{secret, e.key, tok.AccessToken, tok.RefreshToken, code} {
		if strings.Contains(all, secretPart) {
			t.Fatalf("log holds a secret:\n%s", all)
		}
	}
	if !strings.Contains(all, "pkce=\"none\"") || !strings.Contains(all, "tokens issued") || !strings.Contains(all, "client_auth=\"post\"") ||
		!strings.Contains(all, "by 303 redirect to oauth-redirect.googleusercontent.com, state included") {
		t.Fatalf("log:\n%s", all)
	}
}

func TestPublicAppNeedsS256(t *testing.T) {
	e := newTestEnv(t)
	id := e.register(`{"redirect_uris":["` + gemini + `"]}`)["client_id"].(string)
	_, body := e.postForm(AuthorizePath, url.Values{
		"client_id": {id}, "redirect_uri": {gemini}, "response_type": {"code"},
		"code_challenge": {strings.Repeat("p", 50)}, "code_challenge_method": {"plain"},
		"client_key": {e.key}, "decision": {"allow"},
	})
	if continueURL(t, body).Query().Get("error") != "invalid_request" {
		t.Fatalf("plain accepted for a public app: %s", body)
	}
}

func TestLogPathHidesKeys(t *testing.T) {
	for in, want := range map[string]string{
		"/.well-known/oauth-protected-resource/mcp/abc123": "/.well-known/oauth-protected-resource/mcp/<key>",
		"/mcp/abc123":  "/mcp/<key>",
		"/github/abc":  "/github/<key>",
		"/mcp":         "/mcp",
		"/oauth/token": "/oauth/token",
		"/.well-known/oauth-protected-resource/mcp": "/.well-known/oauth-protected-resource/mcp",
	} {
		if got := logPath(in); got != want {
			t.Errorf("logPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSignedInRequestsAreLogged(t *testing.T) {
	dir := t.TempDir()
	keys, err := clients.Open(filepath.Join(dir, "sessions.json"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := keys.Put(clients.Client{Key: clients.NewKey(), Label: "gemini key", Folder: dir, Mode: clients.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	o, err := Open(filepath.Join(dir, "oauth.json"), keys, nil)
	if err != nil {
		t.Fatal(err)
	}
	var logged []string
	o.logf = func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) }
	app, secret, err := o.CreateApp("x", []string{gemini})
	if err != nil {
		t.Fatal(err)
	}
	var gotBody string
	h := o.Protect("/github", "/github/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		if r.Method == http.MethodPost && r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "Invalid content type: must be 'application/json'", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.(http.Flusher).Flush()
		io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	}))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if Handles(r.URL.Path) {
			o.ServeHTTP(w, r)
			return
		}
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()
	e := &testEnv{t: t, keys: keys, oauth: o, srv: srv, key: c.Key,
		client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	_, body := e.postForm(AuthorizePath, url.Values{
		"client_id": {app.ID}, "redirect_uri": {gemini}, "response_type": {"code"},
		"client_key": {c.Key}, "decision": {"allow"},
	})
	code := continueURL(t, body).Query().Get("code")
	_, body = e.postForm(TokenPath, url.Values{"grant_type": {"authorization_code"}, "code": {code},
		"client_id": {app.ID}, "client_secret": {secret}})
	var tok tokenResponse
	json.Unmarshal([]byte(body), &tok)
	if tok.AccessToken == "" {
		t.Fatalf("no token: %s", body)
	}

	call := func(ctype, rpc string) int {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/github", strings.NewReader(rpc))
		req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
		req.Header.Set("Content-Type", ctype)
		req.Header.Set("Mcp-Session-Id", "mcp-session-secretish")
		resp, _ := e.do(req)
		return resp.StatusCode
	}
	init := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`
	if s := call("application/json", init); s != 200 {
		t.Fatalf("status %d", s)
	}
	if gotBody != init {
		t.Fatalf("body changed: %q", gotBody)
	}
	if s := call("text/plain", `[{"jsonrpc":"2.0","method":"notifications/initialized"},{"jsonrpc":"2.0","id":2,"method":"tools/list"}]`); s != 400 {
		t.Fatalf("status %d", s)
	}
	all := strings.Join(logged, "\n")
	for _, want := range []string{
		`POST ` + strings.TrimPrefix(srv.URL, "http://") + `/github -> 200 key="gemini key" rpc="initialize"`,
		`answer_type="application/json"`,
		`-> 400 key="gemini key" rpc="batch:notifications/initialized,tools/list" content_type="text/plain"`,
		`reason="Invalid content type: must be 'application/json'"`,
	} {
		if !strings.Contains(all, want) {
			t.Fatalf("log lacks %q:\n%s", want, all)
		}
	}
	for _, s := range []string{c.Key, tok.AccessToken, "secretish", secret} {
		if strings.Contains(all, s) {
			t.Fatalf("log holds a secret:\n%s", all)
		}
	}
}

package httpserver

import (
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

	"github.com/RayanYousef/datagate/internal/clients"
	"github.com/RayanYousef/datagate/internal/ghbridge"
	"github.com/RayanYousef/datagate/internal/oauth"
)

// TestGeminiStyleRequests signs in with OAuth and talks to /mcp, and to
// the older /github addresses, the way the Gemini app does: HEAD first, JSON with a charset, and so on.
func TestGeminiStyleRequests(t *testing.T) {
	base := t.TempDir()
	store, err := clients.Open(filepath.Join(base, "sessions.json"))
	if err != nil {
		t.Fatal(err)
	}
	tracker := clients.NewTracker()
	c, err := store.Put(clients.Client{Key: clients.NewKey(), Label: "gemini"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetGate(clients.Gate{Files: clients.ReadOnly, GitHub: clients.ReadOnly, Folders: []clients.Folder{{Path: base, On: true}}}); err != nil {
		t.Fatal(err)
	}
	o, err := oauth.Open(filepath.Join(base, "oauth.json"), store, nil)
	if err != nil {
		t.Fatal(err)
	}
	var logged []string
	o.SetLogger(func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) })

	gh := NewGitHub(store, ghbridge.NewManager(ghbridge.NewTokenStore(filepath.Join(base, "token.dat")), filepath.Join(base, "none.exe"), io.Discard))
	gateway := NewMCPHandler(store, tracker, gh, nil)
	viaOAuth := o.Protect(OAuthMCPPath, MCPPathPrefix, gateway)
	viaOAuthOld := o.Protect(OAuthGitHubPath, MCPPathPrefix, gateway)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case p == OAuthMCPPath:
			viaOAuth.ServeHTTP(w, r)
		case p == OAuthGitHubPath:
			viaOAuthOld.ServeHTTP(w, r)
		case oauth.Handles(p):
			o.ServeHTTP(w, r)
		default:
			gateway.ServeHTTP(w, r)
		}
	}))
	defer srv.Close()

	// Sign in.
	const redirect = "https://oauth-redirect.googleusercontent.com/r/test"
	app, secret, err := o.CreateApp("test", []string{redirect})
	if err != nil {
		t.Fatal(err)
	}
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	form := func(path string, v url.Values) string {
		resp, err := noRedirect.PostForm(srv.URL+path, v)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	page := form(oauth.AuthorizePath, url.Values{"client_id": {app.ID}, "redirect_uri": {redirect},
		"response_type": {"code"}, "client_key": {c.Key}, "decision": {"allow"}})
	m := regexp.MustCompile(`href="([^"]+)"`).FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no continue link: %s", page)
	}
	back, _ := url.Parse(html.UnescapeString(m[1]))
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	json.Unmarshal([]byte(form(oauth.TokenPath, url.Values{"grant_type": {"authorization_code"},
		"code": {back.Query().Get("code")}, "client_id": {app.ID}, "client_secret": {secret}})), &tok)
	if tok.AccessToken == "" {
		t.Fatal("no access token")
	}

	do := func(method, path, ctype, accept, sid, body string) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		if !strings.HasPrefix(path, MCPPathPrefix) && !strings.HasPrefix(path, GitHubPathPrefix) {
			req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
		}
		if ctype != "" {
			req.Header.Set("Content-Type", ctype)
		}
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		if sid != "" {
			req.Header.Set(sessionHeader, sid)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp, string(b)
	}

	const initBody = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"Google","version":"1"}}}`
	for _, path := range []string{OAuthMCPPath, OAuthGitHubPath, MCPPathPrefix + c.Key, GitHubPathPrefix + c.Key} {
		if resp, _ := do(http.MethodHead, path, "", "", "", ""); resp.StatusCode != http.StatusOK {
			t.Fatalf("HEAD %s: %d", path, resp.StatusCode)
		}
		if resp, b := do(http.MethodGet, path, "", "*/*", "", ""); resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("GET %s: %d %s", path, resp.StatusCode, b)
		}
		resp, b := do(http.MethodPost, path, "application/json; charset=utf-8", "application/json, text/event-stream", "", initBody)
		if resp.StatusCode != http.StatusOK || !strings.Contains(b, `"instructions"`) {
			t.Fatalf("initialize %s: %d %s", path, resp.StatusCode, b)
		}
		sid := resp.Header.Get(sessionHeader)
		if sid == "" {
			t.Fatalf("initialize %s: no session", path)
		}
		if resp, b := do(http.MethodPost, path, "application/json", "application/json, text/event-stream", sid,
			`{"jsonrpc":"2.0","method":"notifications/initialized"}`); resp.StatusCode != http.StatusAccepted {
			t.Fatalf("initialized %s: %d %s", path, resp.StatusCode, b)
		}
		if resp, b := do(http.MethodPost, path, "application/json", "application/json, text/event-stream", sid,
			`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`); resp.StatusCode != http.StatusOK || !strings.Contains(b, `"read_file"`) {
			t.Fatalf("tools/list %s: %d %s", path, resp.StatusCode, b)
		}
	}

	all := strings.Join(logged, "\n")
	for _, want := range []string{`HEAD `, `/github -> 200 key="gemini"`, `rpc="initialize"`, `rpc="tools/list"`, `/mcp -> 405`} {
		if !strings.Contains(all, want) {
			t.Fatalf("log lacks %q:\n%s", want, all)
		}
	}
	for _, s := range []string{c.Key, tok.AccessToken, secret} {
		if strings.Contains(all, s) {
			t.Fatalf("log holds a secret:\n%s", all)
		}
	}
}

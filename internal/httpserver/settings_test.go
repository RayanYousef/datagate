package httpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/RayanYousef/datagate/internal/clients"
)

func newSettings(t *testing.T) (*clients.Store, *clients.Tracker, http.Handler, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := clients.Open(filepath.Join(dir, "sessions.json"))
	if err != nil {
		t.Fatal(err)
	}
	tracker := clients.NewTracker()
	return store, tracker, NewSettingsHandler(store, tracker, SettingsOptions{MCPBaseURL: "http://127.0.0.1:8090"}), dir
}

// do sends a request as a page on 127.0.0.1:8091 would, unless the caller
// changes the headers.
func do(h http.Handler, method, path, body string, edit func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "127.0.0.1:8091"
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if edit != nil {
		edit(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestRequireLoopback(t *testing.T) {
	for _, ok := range []string{"127.0.0.1:8091", "localhost:1", "[::1]:8091", "127.0.0.2:80"} {
		if err := RequireLoopback(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{":8091", "0.0.0.0:8091", "[::]:8091", "192.168.1.5:8091", "example.com:80", "127.0.0.1"} {
		if err := RequireLoopback(bad); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
}

func TestSettingsPageLoads(t *testing.T) {
	_, _, h, _ := newSettings(t)
	rec := do(h, "GET", "/", "", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "<title>DataGate</title>") {
		t.Fatalf("status %d", rec.Code)
	}
	if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatal("missing CSP")
	}
}

func TestSetGate(t *testing.T) {
	store, _, h, dir := newSettings(t)
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	for _, d := range []string{a, b} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	js := func(v any) string { data, _ := json.Marshal(v); return string(data) }
	changed := 0
	h = NewSettingsHandler(store, clients.NewTracker(), SettingsOptions{MCPBaseURL: "http://127.0.0.1:8090", Changed: func() { changed++ }})

	want := clients.Gate{Files: clients.ReadWrite, GitHub: clients.ReadOnly, Folders: []clients.Folder{{Path: a, On: true}, {Path: b}}}
	rec := do(h, "PUT", "/api/gate", js(want), nil)
	if rec.Code != http.StatusOK || changed != 1 {
		t.Fatalf("set: %d %s (changed %d)", rec.Code, rec.Body, changed)
	}
	if got := store.Gate(); !reflect.DeepEqual(got, want) {
		t.Fatalf("stored %+v", got)
	}

	// Bad input is refused and nothing changes.
	for _, bad := range []string{
		`{"files":"admin"}`,
		`{"github":"everything"}`,
		`{"folders":[{"path":"relative\\path","on":true}]}`,
		`{"folders":[{"path":` + js(filepath.Join(dir, "missing")) + `,"on":true}]}`,
		`{"unknown":1}`,
		`not json`,
	} {
		if rec := do(h, "PUT", "/api/gate", bad, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d", bad, rec.Code)
		}
	}
	if got := store.Gate(); !reflect.DeepEqual(got, want) || changed != 1 {
		t.Fatalf("bad input changed the gate: %+v", got)
	}

	// Turning everything off.
	rec = do(h, "PUT", "/api/gate", js(clients.Gate{Files: "off", GitHub: "off", Folders: want.Folders}), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("off: %d %s", rec.Code, rec.Body)
	}
	if g := store.Gate(); g.FilesOn() || g.GitHubOn() || len(g.Folders) != 2 {
		t.Fatalf("after off: %+v", g)
	}
}

func TestLinks(t *testing.T) {
	store, _, h, _ := newSettings(t)
	main := store.MainKey()
	if _, err := store.Put(clients.Client{Key: clients.NewKey(), Label: "older"}); err != nil {
		t.Fatal(err)
	}
	state := func() stateResponse {
		var st stateResponse
		if err := json.Unmarshal(do(h, "GET", "/api/state", "", nil).Body.Bytes(), &st); err != nil {
			t.Fatal(err)
		}
		return st
	}
	if st := state(); st.Link != "http://127.0.0.1:8090/mcp/"+main || st.OlderLinks != 1 {
		t.Fatalf("state: %+v", st)
	}
	rec := do(h, "DELETE", "/api/link/older", "", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"removed":1`) {
		t.Fatalf("drop older: %d %s", rec.Code, rec.Body)
	}
	if st := state(); st.OlderLinks != 0 || !store.Known(main) {
		t.Fatalf("after dropping older links: %+v", st)
	}
	rec = do(h, "POST", "/api/link", `{}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("new link: %d %s", rec.Code, rec.Body)
	}
	if store.Known(main) || store.MainKey() == main || !strings.Contains(rec.Body.String(), store.MainKey()) {
		t.Fatal("a new link did not replace the old one")
	}
}

func TestSettingsGuards(t *testing.T) {
	store, _, h, dir := newSettings(t)
	main := store.MainKey()
	before := store.Gate()
	js, _ := json.Marshal(clients.Gate{Files: clients.ReadWrite, Folders: []clients.Folder{{Path: dir, On: true}}})
	gate := string(js)

	cases := []struct {
		name, method, path, body string
		edit                     func(*http.Request)
		want                     int
	}{
		{"DNS rebinding: foreign Host on read", "GET", "/api/state", "", func(r *http.Request) { r.Host = "evil.example:8091" }, 403},
		{"DNS rebinding: foreign Host on page", "GET", "/", "", func(r *http.Request) { r.Host = "evil.example" }, 403},
		{"LAN address as Host", "GET", "/api/state", "", func(r *http.Request) { r.Host = "192.168.1.5:8091" }, 403},
		{"cross-site switch", "PUT", "/api/gate", gate, func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }, 403},
		{"cross-site new link", "POST", "/api/link", `{}`, func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }, 403},
		{"cross-site drop links", "DELETE", "/api/link/older", "", func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }, 403},
		{"other local port as origin", "PUT", "/api/gate", gate, func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:3000") }, 403},
		{"form post (not JSON)", "POST", "/api/link", "x=1", func(r *http.Request) { r.Header.Set("Content-Type", "application/x-www-form-urlencoded") }, 415},
		{"text/plain put", "PUT", "/api/gate", gate, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }, 415},
	}
	for _, tc := range cases {
		if rec := do(h, tc.method, tc.path, tc.body, tc.edit); rec.Code != tc.want {
			t.Errorf("%s: status %d, want %d", tc.name, rec.Code, tc.want)
		}
	}
	if store.MainKey() != main || !reflect.DeepEqual(store.Gate(), before) {
		t.Fatal("a blocked request changed the settings")
	}

	// The real page on its own origin works.
	rec := do(h, "PUT", "/api/gate", gate, func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:8091") })
	if rec.Code != http.StatusOK {
		t.Fatalf("same-origin change: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "GET", "/api/state", "", func(r *http.Request) { r.Host = "localhost:8091" }); rec.Code != 200 {
		t.Fatalf("localhost host: %d", rec.Code)
	}
}

func TestStateShowsSessionsWithoutKeys(t *testing.T) {
	store, tracker, h, _ := newSettings(t)
	main := store.MainKey()
	old, _ := store.Put(clients.Client{Key: clients.NewKey(), Label: "one"})
	tracker.Touch("mcp-session-1", main, nil)
	tracker.SetClientInfo("mcp-session-1", main, "claude", "1.0")
	tracker.Touch("mcp-session-2", old.Key, nil)

	rec := do(h, "GET", "/api/state", "", nil)
	b, _ := io.ReadAll(rec.Body)
	var st stateResponse
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatal(err)
	}
	if len(st.Sessions) != 2 || st.Gate.Files != clients.ReadOnly {
		t.Fatalf("state = %s", b)
	}
	links := map[string]string{}
	for _, s := range st.Sessions {
		links[s.ID] = s.Link
	}
	if links["mcp-session-1"] != "this" || links["mcp-session-2"] != "older" {
		t.Fatalf("links = %v", links)
	}
	if strings.Contains(strings.Replace(string(b), main, "", 1), main) || strings.Contains(string(b), old.Key) {
		t.Fatalf("the state shows a key outside the link: %s", b)
	}
}

func TestPickFolder(t *testing.T) {
	_, _, h, dir := newSettings(t)
	old := pickFolderFunc
	t.Cleanup(func() { pickFolderFunc = old })

	var gotStart string
	pickFolderFunc = func(_ context.Context, start string) (string, error) { gotStart = start; return dir, nil }
	rec := do(h, "POST", "/api/pick-folder", `{"start":"C:\\start"}`, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"path"`) || gotStart != `C:\start` {
		t.Fatalf("pick: %d %s (start %q)", rec.Code, rec.Body, gotStart)
	}

	pickFolderFunc = func(context.Context, string) (string, error) { return "", nil }
	rec = do(h, "POST", "/api/pick-folder", `{}`, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"cancelled":true`) {
		t.Fatalf("cancel: %d %s", rec.Code, rec.Body)
	}

	pickFolderFunc = func(context.Context, string) (string, error) { return "", errNoPicker }
	if rec = do(h, "POST", "/api/pick-folder", `{}`, nil); rec.Code != http.StatusNotImplemented {
		t.Fatalf("no picker: %d", rec.Code)
	}

	// Only one picker at a time.
	release := make(chan struct{})
	started := make(chan struct{})
	pickFolderFunc = func(context.Context, string) (string, error) { close(started); <-release; return "", nil }
	done := make(chan int)
	go func() { done <- do(h, "POST", "/api/pick-folder", `{}`, nil).Code }()
	<-started
	if rec = do(h, "POST", "/api/pick-folder", `{}`, nil); rec.Code != http.StatusConflict {
		t.Fatalf("second picker: %d", rec.Code)
	}
	close(release)
	if code := <-done; code != http.StatusOK {
		t.Fatalf("first picker: %d", code)
	}

	// The same guards as the rest of the page: no other website may open it.
	pickFolderFunc = func(context.Context, string) (string, error) { t.Error("picker opened"); return "", nil }
	if rec = do(h, "POST", "/api/pick-folder", `{}`, func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }); rec.Code != http.StatusForbidden {
		t.Fatalf("other origin: %d", rec.Code)
	}
	if rec = do(h, "POST", "/api/pick-folder", `{}`, func(r *http.Request) { r.Host = "evil.example" }); rec.Code != http.StatusForbidden {
		t.Fatalf("other host: %d", rec.Code)
	}
	if rec = do(h, "POST", "/api/pick-folder", `{}`, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }); rec.Code == http.StatusOK {
		t.Fatalf("plain text was accepted")
	}
}

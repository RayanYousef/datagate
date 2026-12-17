package httpserver

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RayanYousef/datagate/internal/clients"
	"github.com/RayanYousef/datagate/internal/ghbridge"
	"github.com/RayanYousef/datagate/internal/youtrack"
	"github.com/mark3labs/mcp-go/mcp"
)

func TestToolFilterHidesWhatIsOff(t *testing.T) {
	dir := t.TempDir()
	store, err := clients.Open(filepath.Join(dir, "sessions.json"))
	if err != nil {
		t.Fatal(err)
	}
	tools := []mcp.Tool{{Name: "read_file"}, {Name: "write_file"}, {Name: "github_get_me"}, {Name: "github_delete_file"}}
	names := func() string {
		var n []string
		for _, t := range toolFilter(store, nil, nil)(context.Background(), tools) {
			n = append(n, t.Name)
		}
		return strings.Join(n, ",")
	}
	for _, tc := range []struct {
		files, github clients.Mode
		want          string
	}{
		{clients.ReadWrite, clients.ReadWrite, "read_file,write_file,github_get_me,github_delete_file"},
		{clients.ReadOnly, "", "read_file"},
		{"", clients.ReadWrite, "github_get_me,github_delete_file"},
		{"", "", ""},
	} {
		if _, err := store.SetGate(clients.Gate{Files: tc.files, GitHub: tc.github}); err != nil {
			t.Fatal(err)
		}
		if got := names(); got != tc.want {
			t.Errorf("files %q github %q: %q, want %q", tc.files, tc.github, got, tc.want)
		}
	}
}

func TestGitHubSwitchBlocksCalls(t *testing.T) {
	dir := t.TempDir()
	store, err := clients.Open(filepath.Join(dir, "sessions.json"))
	if err != nil {
		t.Fatal(err)
	}
	gh := NewGitHub(store, ghbridge.NewManager(ghbridge.NewTokenStore(filepath.Join(dir, "token.dat")), filepath.Join(dir, "none.exe"), io.Discard))
	call := func(key string) string {
		ctx := context.WithValue(context.Background(), ctxKey{}, key)
		res, err := gh.callFor("get_me")(ctx, mcp.CallToolRequest{})
		if err != nil || !res.IsError {
			t.Fatalf("call was not refused: %v %+v", err, res)
		}
		return res.Content[0].(mcp.TextContent).Text
	}
	if got := call(store.MainKey()); !strings.Contains(got, "GitHub is turned off") {
		t.Fatalf("GitHub off: %q", got)
	}
	if got := call(clients.NewKey()); !strings.Contains(got, "unknown link") {
		t.Fatalf("unknown key: %q", got)
	}
	if _, err := store.SetGate(clients.Gate{GitHub: clients.ReadWrite}); err != nil {
		t.Fatal(err)
	}
	// On, but no token: the call goes through to the manager, which says so.
	if got := call(store.MainKey()); !strings.Contains(got, "no token") {
		t.Fatalf("GitHub on without a token: %q", got)
	}
}

// fakeYouTrack answers /api/users/me, so the settings can be saved.
func fakeYouTrack(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/users/me" && r.Header.Get("Authorization") == "Bearer perm-x" {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"login":"jdoe"}`)
			return
		}
		http.Error(w, `{"error":"no"}`, http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestYouTrackSwitchHidesAndBlocks(t *testing.T) {
	dir := t.TempDir()
	store, err := clients.Open(filepath.Join(dir, "sessions.json"))
	if err != nil {
		t.Fatal(err)
	}
	yt := NewYouTrack(store, youtrack.NewSettings(filepath.Join(dir, "youtrack.dat")))
	tools := []mcp.Tool{{Name: "read_file"}, {Name: "youtrack_search_issues"}, {Name: "youtrack_create_issue"}}
	names := func() string {
		var n []string
		for _, t := range toolFilter(store, nil, yt)(context.Background(), tools) {
			n = append(n, t.Name)
		}
		return strings.Join(n, ",")
	}
	call := func(name string) (string, bool) {
		ctx := context.WithValue(context.Background(), ctxKey{}, store.MainKey())
		var tl youtrack.Tool
		for _, x := range youtrack.Tools() {
			if YouTrackToolPrefix+x.Name == name {
				tl = x
			}
		}
		res, err := yt.callFor(tl)(ctx, mcp.CallToolRequest{})
		if err != nil {
			t.Fatal(err)
		}
		return res.Content[0].(mcp.TextContent).Text, res.IsError
	}

	// On, but nothing saved: no YouTrack tools are listed.
	if _, err := store.SetGate(clients.Gate{YouTrack: clients.ReadWrite}); err != nil {
		t.Fatal(err)
	}
	if got := names(); got != "" {
		t.Fatalf("not set up: %q", got)
	}
	if got, isErr := call("youtrack_search_issues"); !isErr || !strings.Contains(got, "not set up") {
		t.Fatalf("call without settings: %q", got)
	}

	srv := fakeYouTrack(t)
	if _, err := yt.Set(context.Background(), srv.URL, "perm-x"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		mode clients.Mode
		want string
	}{
		{clients.ReadWrite, "youtrack_search_issues,youtrack_create_issue"},
		{clients.ReadOnly, "youtrack_search_issues"},
		{"", ""},
	} {
		if _, err := store.SetGate(clients.Gate{YouTrack: tc.mode}); err != nil {
			t.Fatal(err)
		}
		if got := names(); got != tc.want {
			t.Errorf("youtrack %q: %q, want %q", tc.mode, got, tc.want)
		}
	}
	// Off: refused. Read-only: a write is refused even if called anyway.
	if got, isErr := call("youtrack_get_me"); !isErr || !strings.Contains(got, "YouTrack is turned off") {
		t.Fatalf("off: %q", got)
	}
	if _, err := store.SetGate(clients.Gate{YouTrack: clients.ReadOnly}); err != nil {
		t.Fatal(err)
	}
	if got, isErr := call("youtrack_create_issue"); !isErr || !strings.Contains(got, "read-only") {
		t.Fatalf("write while read-only: %q", got)
	}
	if got, isErr := call("youtrack_get_me"); isErr || !strings.Contains(got, `"login": "jdoe"`) {
		t.Fatalf("read while read-only: %q %v", got, isErr)
	}
}

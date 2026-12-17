package httpserver

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/RayanYousef/datagate/filesystemserver"
	"github.com/RayanYousef/datagate/internal/clients"
)

type env struct {
	t       *testing.T
	store   *clients.Store
	tracker *clients.Tracker
	srv     *httptest.Server
	base    string // temp folder holding all test folders
}

func newEnv(t *testing.T) *env {
	t.Helper()
	base := t.TempDir()
	store, err := clients.Open(filepath.Join(base, "sessions.json"))
	if err != nil {
		t.Fatal(err)
	}
	tracker := clients.NewTracker()
	srv := httptest.NewServer(NewMCPHandler(store, tracker, nil, nil)) // served directly, as in main.go
	t.Cleanup(srv.Close)
	return &env{t: t, store: store, tracker: tracker, srv: srv, base: base}
}

// folder makes a folder under the test base with one file in it.
func (e *env) folder(name, file, content string) string {
	e.t.Helper()
	dir := filepath.Join(e.base, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		e.t.Fatal(err)
	}
	if file != "" {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
			e.t.Fatal(err)
		}
	}
	return dir
}

// setGate turns files on with mode and the given folders (all on), and
// returns the link's key.
func (e *env) setGate(mode clients.Mode, folders ...string) string {
	e.t.Helper()
	g := clients.Gate{Files: mode}
	for _, f := range folders {
		g.Folders = append(g.Folders, clients.Folder{Path: f, On: true})
	}
	if _, err := e.store.SetGate(g); err != nil {
		e.t.Fatal(err)
	}
	return e.store.MainKey()
}

// toolNames lists the tools the session sees.
func (s *session) toolNames() []string {
	s.e.t.Helper()
	s.n++
	resp := s.e.post(s.key, s.id, map[string]any{"jsonrpc": "2.0", "id": s.n, "method": "tools/list"})
	defer resp.Body.Close()
	var out struct {
		Result struct {
			Tools []struct{ Name string } `json:"tools"`
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		s.e.t.Fatal(err)
	}
	var names []string
	for _, t := range out.Result.Tools {
		names = append(names, t.Name)
	}
	return names
}

// session is one MCP client talking to /mcp/<key>.
type session struct {
	e   *env
	key string
	id  string
	n   int
}

func (e *env) post(key, sid string, body any) *http.Response {
	e.t.Helper()
	data, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+MCPPathPrefix+key, bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if sid != "" {
		req.Header.Set(sessionHeader, sid)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	return resp
}

func (e *env) connect(key string) *session {
	e.t.Helper()
	resp := e.post(key, "", map[string]any{
		"jsonrpc": "2.0", "id": 0, "method": "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-03-26", "capabilities": map[string]any{},
			"clientInfo": map[string]any{"name": "test-client", "version": "1.2.3"},
		},
	})
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		e.t.Fatalf("initialize: status %d: %s", resp.StatusCode, b)
	}
	s := &session{e: e, key: key, id: resp.Header.Get(sessionHeader)}
	if s.id == "" {
		e.t.Fatal("no session ID returned")
	}
	e.post(key, s.id, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}).Body.Close()
	return s
}

// call runs a tool and returns its text and whether it is an error result.
func (s *session) call(tool string, args map[string]any) (string, bool) {
	s.e.t.Helper()
	s.n++
	resp := s.e.post(s.key, s.id, map[string]any{
		"jsonrpc": "2.0", "id": s.n, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args},
	})
	defer resp.Body.Close()
	var out struct {
		Result struct {
			Content []struct {
				Text     string `json:"text"`
				Resource struct {
					Text string `json:"text"`
				} `json:"resource"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
		Error *struct{ Message string } `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		s.e.t.Fatalf("%s: bad response: %v", tool, err)
	}
	if out.Error != nil {
		return out.Error.Message, true
	}
	var b strings.Builder
	for _, c := range out.Result.Content {
		b.WriteString(c.Text)
		b.WriteString(c.Resource.Text)
	}
	return b.String(), out.Result.IsError
}

func (s *session) mustAllow(tool string, args map[string]any) string {
	s.e.t.Helper()
	text, isErr := s.call(tool, args)
	if isErr {
		s.e.t.Fatalf("%s %v was refused: %s", tool, args, text)
	}
	return text
}

func (s *session) mustDeny(tool string, args map[string]any, want string) {
	s.e.t.Helper()
	text, isErr := s.call(tool, args)
	if !isErr {
		s.e.t.Fatalf("%s %v was allowed, want refused: %s", tool, args, text)
	}
	if want != "" && !strings.Contains(text, want) {
		s.e.t.Fatalf("%s %v refused with %q, want it to mention %q", tool, args, text, want)
	}
}

func TestUnknownKeyIsRefusedAndRecorded(t *testing.T) {
	e := newEnv(t)
	key := clients.NewKey()
	resp := e.post(key, "", map[string]any{"jsonrpc": "2.0", "id": 0, "method": "initialize", "params": map[string]any{}})
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status %d, want 404", resp.StatusCode)
	}
	_, rejected := e.tracker.Snapshot()
	if len(rejected) != 1 || rejected[0].Key != key || rejected[0].Count != 1 {
		t.Fatalf("rejected = %+v", rejected)
	}
}

func TestMalformedKeysAndPathsAreRefused(t *testing.T) {
	e := newEnv(t)
	key := e.setGate(clients.ReadWrite, e.folder("a", "f.txt", "x"))
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	paths := []string{"/", "/mcp", "/mcp/", "/mcp/short", "/mcp/" + key + "/extra", "/mcp/" + key + "/../" + key,
		"/mcp/../" + key, "/mcp/../api/state", "/api/state", "/" + key, "/mcp/" + key + "%2Fx", "/mcp//" + key,
		"/github", "/github/", "/github/" + key + "/x", "/githubx/" + key}
	for _, path := range paths {
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
			req, _ := http.NewRequest(method, e.srv.URL+path, strings.NewReader("{}"))
			req.URL.Opaque = path // send the path exactly as written, without cleaning
			req.Header.Set("Content-Type", "application/json")
			resp, err := noRedirect.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusNotFound {
				t.Errorf("%s %q got status %d, want 404", method, path, resp.StatusCode)
			}
		}
	}
	if _, rejected := e.tracker.Snapshot(); len(rejected) != 0 {
		t.Fatalf("malformed keys must not be recorded: %+v", rejected)
	}
}

func TestNoFolderTurnedOnHasNoAccess(t *testing.T) {
	e := newEnv(t)
	dir := e.folder("off", "f.txt", "x")
	key := e.setGate(clients.ReadWrite)
	s := e.connect(key)
	s.mustDeny("list_allowed_directories", nil, "no folder is turned on")
	s.mustDeny("read_file", map[string]any{"path": filepath.Join(e.base, "sessions.json")}, "no folder is turned on")
	if _, err := e.store.SetGate(clients.Gate{Files: clients.ReadWrite, Folders: []clients.Folder{{Path: dir, On: false}}}); err != nil {
		t.Fatal(err)
	}
	s.mustDeny("read_file", map[string]any{"path": filepath.Join(dir, "f.txt")}, "no folder is turned on")
	s.mustDeny("write_file", map[string]any{"path": filepath.Join(e.base, "x.txt"), "content": "x"}, "no folder is turned on")
	if _, err := os.Stat(filepath.Join(e.base, "x.txt")); err == nil {
		t.Fatal("file was written")
	}
}

func TestReadOnlyFiles(t *testing.T) {
	e := newEnv(t)
	dir := e.folder("ro", "doc.txt", "hello")
	s := e.connect(e.setGate(clients.ReadOnly, dir))

	if got := s.mustAllow("read_file", map[string]any{"path": filepath.Join(dir, "doc.txt")}); !strings.Contains(got, "hello") {
		t.Fatalf("read_file = %q", got)
	}
	s.mustAllow("read_file", map[string]any{"path": "doc.txt"}) // relative to the folder
	s.mustAllow("list_directory", map[string]any{"path": dir})
	s.mustAllow("search_files", map[string]any{"path": dir, "pattern": "doc"})

	p := filepath.Join(dir, "doc.txt")
	for tool, args := range map[string]map[string]any{
		"write_file":       {"path": filepath.Join(dir, "new.txt"), "content": "x"},
		"modify_file":      {"path": p, "find": "hello", "replace": "bye"},
		"delete_file":      {"path": p},
		"move_file":        {"source": p, "destination": filepath.Join(dir, "moved.txt")},
		"copy_file":        {"source": p, "destination": filepath.Join(dir, "copy.txt")},
		"create_directory": {"path": filepath.Join(dir, "newdir")},
	} {
		s.mustDeny(tool, args, "read-only")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("folder changed: %d entries", len(entries))
	}
	if b, _ := os.ReadFile(p); string(b) != "hello" {
		t.Fatalf("file changed: %q", b)
	}
}

func TestReadWriteFiles(t *testing.T) {
	e := newEnv(t)
	dir := e.folder("rw", "doc.txt", "hello")
	s := e.connect(e.setGate(clients.ReadWrite, dir))
	s.mustAllow("write_file", map[string]any{"path": filepath.Join(dir, "new.txt"), "content": "made"})
	s.mustAllow("create_directory", map[string]any{"path": filepath.Join(dir, "a", "b")})
	s.mustAllow("write_file", map[string]any{"path": filepath.Join("a", "b", "rel.txt"), "content": "rel"})
	s.mustAllow("modify_file", map[string]any{"path": filepath.Join(dir, "doc.txt"), "find": "hello", "replace": "bye"})
	if b, _ := os.ReadFile(filepath.Join(dir, "a", "b", "rel.txt")); string(b) != "rel" {
		t.Fatalf("relative write landed elsewhere: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "doc.txt")); string(b) != "bye" {
		t.Fatalf("modify_file: %q", b)
	}
}

func TestFoldersThatAreOffCannotBeReached(t *testing.T) {
	e := newEnv(t)
	dirA := e.folder("alice", "a.txt", "alice secret")
	dirB := e.folder("bob", "b.txt", "bob secret")
	key := e.setGate(clients.ReadWrite, dirA)
	if _, err := e.store.SetGate(clients.Gate{Files: clients.ReadWrite, Folders: []clients.Folder{{Path: dirA, On: true}, {Path: dirB, On: false}}}); err != nil {
		t.Fatal(err)
	}
	a := e.connect(key)

	a.mustDeny("read_file", map[string]any{"path": filepath.Join(dirB, "b.txt")}, "outside")
	a.mustDeny("read_file", map[string]any{"path": filepath.Join("..", "bob", "b.txt")}, "outside")
	a.mustDeny("write_file", map[string]any{"path": filepath.Join(dirB, "evil.txt"), "content": "x"}, "outside")
	a.mustDeny("copy_file", map[string]any{"source": filepath.Join(dirB, "b.txt"), "destination": filepath.Join(dirA, "stolen.txt")}, "")
	a.mustDeny("move_file", map[string]any{"source": filepath.Join(dirA, "a.txt"), "destination": filepath.Join(dirB, "pushed.txt")}, "")
	a.mustDeny("list_directory", map[string]any{"path": e.base}, "outside")
	a.mustDeny("search_files", map[string]any{"path": e.base, "pattern": "secret"}, "outside")
	if got := a.mustAllow("list_allowed_directories", map[string]any{}); strings.Contains(got, "bob") {
		t.Fatalf("a folder that is off is listed: %q", got)
	}

	for _, p := range []string{filepath.Join(dirA, "stolen.txt"), filepath.Join(dirB, "evil.txt"), filepath.Join(dirB, "pushed.txt")} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s exists", p)
		}
	}
}

func TestLinkEscapesOverHTTP(t *testing.T) {
	e := newEnv(t)
	dir := e.folder("linked", "", "")
	outside := e.folder("outside", "secret.txt", "secret")
	made := 0
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(dir, "junction"), outside).CombinedOutput(); err != nil {
			t.Fatalf("mklink: %v %s", err, out)
		}
		made++
	}
	if os.Symlink(outside, filepath.Join(dir, "symlink")) == nil {
		made++
	}
	if made == 0 {
		t.Skip("cannot create links here")
	}
	s := e.connect(e.setGate(clients.ReadWrite, dir))
	for _, link := range []string{"junction", "symlink"} {
		if _, err := os.Lstat(filepath.Join(dir, link)); err != nil {
			continue
		}
		s.mustDeny("read_file", map[string]any{"path": filepath.Join(dir, link, "secret.txt")}, "")
		s.mustDeny("write_file", map[string]any{"path": filepath.Join(dir, link, "planted.txt"), "content": "x"}, "")
		s.mustDeny("list_directory", map[string]any{"path": filepath.Join(dir, link)}, "")
		s.mustDeny("delete_file", map[string]any{"path": filepath.Join(dir, link, "secret.txt")}, "")
	}
	if text := s.mustAllow("tree", map[string]any{"path": dir, "follow_symlinks": true}); strings.Contains(text, "secret.txt") {
		t.Fatalf("tree shows a file outside the folder: %s", text)
	}
	if text := s.mustAllow("search_within_files", map[string]any{"path": dir, "substring": "secret"}); strings.Contains(text, "secret.txt") {
		t.Fatalf("search_within_files read a file outside the folder: %s", text)
	}
	if _, err := os.Stat(filepath.Join(outside, "planted.txt")); err == nil {
		t.Fatal("a file was written outside the folder")
	}
	if _, err := os.Stat(filepath.Join(outside, "secret.txt")); err != nil {
		t.Fatal("a file outside the folder was deleted")
	}
}

func TestSwitchesApplyToTheNextCall(t *testing.T) {
	e := newEnv(t)
	dirA := e.folder("first", "one.txt", "1")
	dirB := e.folder("second", "two.txt", "2")
	key := e.setGate(clients.ReadOnly, dirA)
	s := e.connect(key)
	s.mustAllow("read_file", map[string]any{"path": "one.txt"})
	s.mustDeny("write_file", map[string]any{"path": "w.txt", "content": "x"}, "read-only")

	e.setGate(clients.ReadWrite, dirB)
	s.mustDeny("read_file", map[string]any{"path": filepath.Join(dirA, "one.txt")}, "outside")
	s.mustAllow("read_file", map[string]any{"path": "two.txt"})
	s.mustAllow("write_file", map[string]any{"path": "w.txt", "content": "x"})

	// The files switch off blocks every file tool at once.
	if _, err := e.store.SetGate(clients.Gate{Files: "", Folders: []clients.Folder{{Path: dirB, On: true}}}); err != nil {
		t.Fatal(err)
	}
	s.mustDeny("read_file", map[string]any{"path": "two.txt"}, "turned off")
	s.mustDeny("write_file", map[string]any{"path": "w2.txt", "content": "x"}, "turned off")
	if _, err := os.Stat(filepath.Join(dirB, "w2.txt")); err == nil {
		t.Fatal("a file was written with files turned off")
	}

	// A new link cuts the old one off.
	if _, err := e.store.NewLink(); err != nil {
		t.Fatal(err)
	}
	resp := e.post(key, s.id, map[string]any{"jsonrpc": "2.0", "id": 99, "method": "tools/call",
		"params": map[string]any{"name": "read_file", "arguments": map[string]any{"path": "two.txt"}}})
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("old link: status %d, want 404", resp.StatusCode)
	}
}

func TestOlderLinksReachTheSameThings(t *testing.T) {
	e := newEnv(t)
	dir := e.folder("shared", "f.txt", "same")
	e.setGate(clients.ReadOnly, dir)
	old, err := e.store.Put(clients.Client{Key: clients.NewKey(), Label: "older"})
	if err != nil {
		t.Fatal(err)
	}
	s := e.connect(old.Key)
	s.mustAllow("read_file", map[string]any{"path": "f.txt"})
	s.mustDeny("write_file", map[string]any{"path": "w.txt", "content": "x"}, "read-only")

	// The GitHub address of an older version is the same link.
	data, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 0, "method": "initialize",
		"params": map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "x", "version": "1"}}})
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+GitHubPathPrefix+old.Key, bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get(sessionHeader) == "" {
		t.Fatalf("older GitHub address: %d", resp.StatusCode)
	}

	if n, err := e.store.DropOldKeys(); err != nil || n != 1 {
		t.Fatalf("drop: %d %v", n, err)
	}
	resp = e.post(old.Key, s.id, map[string]any{"jsonrpc": "2.0", "id": 9, "method": "tools/list"})
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("an older link that was turned off: %d", resp.StatusCode)
	}
}

func TestMissingFolderDeniesAccess(t *testing.T) {
	e := newEnv(t)
	dir := e.folder("gone", "f.txt", "x")
	s := e.connect(e.setGate(clients.ReadWrite, dir))
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	s.mustDeny("write_file", map[string]any{"path": filepath.Join(dir, "f.txt"), "content": "x"}, "not available")
}

func TestSessionsAreTracked(t *testing.T) {
	e := newEnv(t)
	key := e.setGate(clients.ReadOnly, e.folder("t", "f.txt", "x"))
	s := e.connect(key)
	s.mustAllow("read_file", map[string]any{"path": "f.txt"})

	sessions, _ := e.tracker.Snapshot()
	if len(sessions) != 1 {
		t.Fatalf("sessions = %+v", sessions)
	}
	got := sessions[0]
	if got.ID != s.id || got.Key != key || got.ClientName != "test-client" || got.ClientVersion != "1.2.3" || got.Requests < 3 || got.Ended {
		t.Fatalf("session = %+v", got)
	}

	req, _ := http.NewRequest(http.MethodDelete, e.srv.URL+MCPPathPrefix+key, nil)
	req.Header.Set(sessionHeader, s.id)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	sessions, _ = e.tracker.Snapshot()
	if !sessions[0].Ended {
		t.Fatalf("session not marked closed: %+v", sessions[0])
	}
}

func TestToolListFollowsTheSwitches(t *testing.T) {
	e := newEnv(t)
	dir := e.folder("l", "", "")
	s := e.connect(e.setGate(clients.ReadWrite, dir))
	if got := s.toolNames(); len(got) != 16 {
		t.Fatalf("read and write: got %d tools: %v", len(got), got)
	}
	e.setGate(clients.ReadOnly, dir)
	got := s.toolNames()
	if len(got) != 16-len(filesystemserver.WriteTools) {
		t.Fatalf("read-only: got %d tools: %v", len(got), got)
	}
	for _, n := range got {
		if filesystemserver.WriteTools[n] {
			t.Fatalf("read-only lists %s", n)
		}
	}
	e.setGate("", dir)
	if got := s.toolNames(); len(got) != 0 {
		t.Fatalf("files off: got %d tools: %v", len(got), got)
	}
}

func TestSeveralFolders(t *testing.T) {
	e := newEnv(t)
	dirA := e.folder("projA", "a.txt", "from A")
	dirB := e.folder("projB", "b.txt", "from B")
	dirC := e.folder("other", "c.txt", "not yours")
	s := e.connect(e.setGate(clients.ReadWrite, dirA, dirB))

	if got := s.mustAllow("read_file", map[string]any{"path": filepath.Join(dirA, "a.txt")}); !strings.Contains(got, "from A") {
		t.Fatalf("read a.txt: %q", got)
	}
	if got := s.mustAllow("read_file", map[string]any{"path": filepath.Join(dirB, "b.txt")}); !strings.Contains(got, "from B") {
		t.Fatalf("read b.txt: %q", got)
	}
	s.mustAllow("write_file", map[string]any{"path": filepath.Join(dirB, "new.txt"), "content": "x"})
	s.mustAllow("copy_file", map[string]any{"source": filepath.Join(dirA, "a.txt"), "destination": filepath.Join(dirB, "a-copy.txt")})
	if got := s.mustAllow("list_allowed_directories", map[string]any{}); !strings.Contains(got, "projA") || !strings.Contains(got, "projB") || strings.Contains(got, "other") {
		t.Fatalf("allowed directories: %q", got)
	}

	s.mustDeny("read_file", map[string]any{"path": filepath.Join(dirC, "c.txt")}, "outside")
	s.mustDeny("write_file", map[string]any{"path": filepath.Join(dirC, "evil.txt"), "content": "x"}, "outside")
	s.mustDeny("copy_file", map[string]any{"source": filepath.Join(dirC, "c.txt"), "destination": filepath.Join(dirA, "stolen.txt")}, "")
	s.mustDeny("list_directory", map[string]any{"path": e.base}, "outside")
	s.mustDeny("search_files", map[string]any{"path": e.base, "pattern": "not yours"}, "outside")

	// A folder that goes missing is left out; the other still works.
	if err := os.RemoveAll(dirB); err != nil {
		t.Fatal(err)
	}
	s.mustAllow("read_file", map[string]any{"path": filepath.Join(dirA, "a.txt")})
	s.mustDeny("read_file", map[string]any{"path": filepath.Join(dirB, "b.txt")}, "")
	if err := os.RemoveAll(dirA); err != nil {
		t.Fatal(err)
	}
	s.mustDeny("read_file", map[string]any{"path": filepath.Join(dirA, "a.txt")}, "none of the folders")

	// Turning a folder off takes effect at the next call.
	e.folder("projA", "a.txt", "from A")
	e.folder("projB", "b.txt", "from B")
	if _, err := e.store.SetGate(clients.Gate{Files: clients.ReadWrite, Folders: []clients.Folder{{Path: dirA}, {Path: dirB, On: true}}}); err != nil {
		t.Fatal(err)
	}
	s.mustDeny("read_file", map[string]any{"path": filepath.Join(dirA, "a.txt")}, "outside")
	s.mustAllow("read_file", map[string]any{"path": filepath.Join(dirB, "b.txt")})
	for _, p := range []string{filepath.Join(dirC, "evil.txt"), filepath.Join(dirA, "stolen.txt")} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s exists", p)
		}
	}
}

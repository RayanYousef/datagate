package youtrack

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const testToken = "perm-test-token"

// fake is a small YouTrack: it answers the calls the tools make and
// records what was sent.
type fake struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	calls    []string         // "METHOD path?query"
	bodies   map[string][]any // path -> JSON bodies sent
	failCmd  bool
	archived bool
}

func newFake(t *testing.T) *fake {
	f := &fake{t: t, bodies: map[string][]any{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fake) client() *Client { return NewClient(f.srv.URL, testToken) }

func (f *fake) sent(path string) []any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.bodies[path]
}

func (f *fake) serve(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+testToken {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":"Unauthorized","error_description":"Invalid token"}`)
		return
	}
	f.mu.Lock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
	if r.Body != nil {
		var v any
		if json.NewDecoder(r.Body).Decode(&v) == nil {
			f.bodies[r.URL.Path] = append(f.bodies[r.URL.Path], v)
		}
	}
	failCmd, archived := f.failCmd, f.archived
	f.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	p := r.URL.Path
	switch {
	case p == "/api/users/me":
		io.WriteString(w, `{"login":"jdoe","fullName":"Jane Doe","email":"jd@example.com"}`)
	case p == "/api/admin/projects":
		io.WriteString(w, `[{"id":"0-1","shortName":"ABC","name":"Alpha","archived":false},{"id":"0-2","shortName":"OLD","name":"Old","archived":true}]`)
	case p == "/api/issues" && r.Method == http.MethodGet:
		q := r.URL.Query().Get("query")
		if strings.HasPrefix(q, "issue id: ") {
			io.WriteString(w, `[{"idReadable":"ABC-7"}]`)
			return
		}
		io.WriteString(w, `[{"id":"2-7","idReadable":"ABC-7","summary":"Login fails","created":1700000000000,"project":{"shortName":"ABC"},
			"customFields":[{"name":"State","value":{"name":"Open"}},{"name":"Assignee","value":{"login":"jdoe","fullName":"Jane"}},
			{"name":"Estimation","value":{"minutes":360,"presentation":"6h"}},{"name":"Sprints","value":[{"name":"S1"},{"name":"S2"}]},
			{"name":"Priority","value":null},{"name":"Points","value":3}]}]`)
	case p == "/api/issues" && r.Method == http.MethodPost:
		io.WriteString(w, `{"id":"2-7","idReadable":"ABC-7"}`)
	case p == "/api/issues/ABC-7" && r.Method == http.MethodGet:
		io.WriteString(w, `{"id":"2-7","idReadable":"ABC-7","summary":"Login fails","description":"Steps","project":{"shortName":"ABC"},
			"parent":{"issues":[{"idReadable":"ABC-1","summary":"Epic"}]},"subtasks":{"issues":[]},
			"links":[{"direction":"OUTWARD","linkType":{"name":"Depend"},"issues":[{"idReadable":"ABC-2"}]},{"direction":"INWARD","linkType":{"name":"Subtask"},"issues":[{"idReadable":"ABC-1"}]}],
			"attachments":[{"name":"a.png","size":10}]}`)
	case p == "/api/issues/ABC-7" && r.Method == http.MethodPost:
		io.WriteString(w, `{"idReadable":"ABC-7"}`)
	case p == "/api/commands":
		if failCmd {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":"bad","error_description":"Unknown user: nobody"}`)
			return
		}
		io.WriteString(w, `{}`)
	case p == "/api/agiles":
		io.WriteString(w, `[{"id":"121-1","name":"Team Board","projects":[{"shortName":"ABC"}],"currentSprint":{"name":"S2"},
			"sprints":[{"id":"122-2","name":"S2","archived":`+map[bool]string{true: "true", false: "false"}[archived]+`,"start":1700000000000,"finish":4100000000000},
			{"id":"122-1","name":"S1","archived":false,"start":1600000000000,"finish":1600900000000}]}]`)
	case p == "/api/agiles/121-1/sprints/122-2/issues":
		io.WriteString(w, `{}`)
	case p == "/api/issues/ABC-7/comments" && r.Method == http.MethodPost:
		io.WriteString(w, `{"id":"4-1"}`)
	case p == "/api/issues/ABC-7/timeTracking/workItems" && r.Method == http.MethodPost:
		io.WriteString(w, `{"id":"5-1","duration":{"presentation":"1h 30m"}}`)
	case p == "/api/issues/NOPE-1":
		w.WriteHeader(http.StatusNotFound)
		io.WriteString(w, `{"error":"Not Found","error_description":"Entity with id NOPE-1 not found"}`)
	default:
		f.t.Errorf("unexpected call %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusNotFound)
	}
}

func tool(t *testing.T, name string) Tool {
	for _, x := range Tools() {
		if x.Name == name {
			return x
		}
	}
	t.Fatalf("no tool %q", name)
	return Tool{}
}

func run(t *testing.T, c *Client, name string, a Args) map[string]any {
	t.Helper()
	out, err := tool(t, name).Run(context.Background(), c, a)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	data, _ := json.Marshal(out)
	var m map[string]any
	if json.Unmarshal(data, &m) != nil {
		m = map[string]any{"list": out}
	}
	return m
}

func TestNormalizeURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://yt.example.com":               "https://yt.example.com",
		" https://yt.example.com/ ":            "https://yt.example.com",
		"https://yt.example.com/api":           "https://yt.example.com",
		"https://yt.example.com/youtrack/api/": "https://yt.example.com/youtrack",
	} {
		if got, err := NormalizeURL(in); err != nil || got != want {
			t.Errorf("NormalizeURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "yt.example.com", "ftp://yt.example.com", "https://yt.example.com/?a=1", "https://u:p@yt.example.com"} {
		if _, err := NormalizeURL(bad); err == nil {
			t.Errorf("NormalizeURL(%q) took a bad address", bad)
		}
	}
}

func TestIssueIDsAreChecked(t *testing.T) {
	for _, ok := range []string{"ABC-1", "AB_2-30", "2-97492"} {
		if _, err := checkIssueID(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "ABC", "../admin", "ABC-1/../x", "ABC-1?x=1", "ABC-1 2", "-1"} {
		if _, err := checkIssueID(bad); err == nil {
			t.Errorf("%q taken as an issue id", bad)
		}
	}
	f := newFake(t)
	if _, err := tool(t, "get_issue").Run(context.Background(), f.client(), Args{"id": "../api/admin"}); err == nil {
		t.Fatal("a path was taken as an issue id")
	}
}

func TestSearchIssuesShapesFields(t *testing.T) {
	f := newFake(t)
	m := run(t, f.client(), "search_issues", Args{"query": "project: ABC #Unresolved", "top": float64(500)})
	if m["count"] != float64(1) {
		t.Fatalf("count: %v", m)
	}
	is := m["issues"].([]any)[0].(map[string]any)
	fields := is["fields"].(map[string]any)
	if is["id"] != "ABC-7" || is["url"] != f.srv.URL+"/issue/ABC-7" || fields["State"] != "Open" || fields["Assignee"] != "jdoe" ||
		fields["Estimation"] != "6h" || fields["Points"] != float64(3) {
		t.Fatalf("issue: %v", is)
	}
	if s := fields["Sprints"].([]any); len(s) != 2 || s[1] != "S2" {
		t.Fatalf("sprints: %v", fields["Sprints"])
	}
	if _, ok := fields["Priority"]; ok {
		t.Fatal("an empty field was listed")
	}
	if !strings.Contains(f.calls[0], "%24top=200") {
		t.Fatalf("top was not capped at 200: %s", f.calls[0])
	}
}

func TestGetIssueLeavesSubtaskLinkToParent(t *testing.T) {
	f := newFake(t)
	m := run(t, f.client(), "get_issue", Args{"id": "ABC-7"})
	if m["description"] != "Steps" || m["parent"].([]any)[0] != "ABC-1 Epic" {
		t.Fatalf("issue: %v", m)
	}
	links := m["links"].([]any)
	if len(links) != 1 || links[0] != "Depend (outward): ABC-2" {
		t.Fatalf("links: %v", links)
	}
	m = run(t, f.client(), "get_issue", Args{"id": "ABC-7", "include_description": false})
	if _, ok := m["description"]; ok {
		t.Fatal("description was included")
	}
}

func TestCreateIssueRunsCommandAndSprint(t *testing.T) {
	f := newFake(t)
	m := run(t, f.client(), "create_issue", Args{
		"project": "abc", "summary": "Login fails", "description": "Steps\n", "command": "Assignee jdoe subtask of ABC-1",
		"board": "team board", "sprint": "s2",
	})
	if m["created"] != "ABC-7" || m["problems"] != nil {
		t.Fatalf("create: %v", m)
	}
	body := f.sent("/api/issues")[0].(map[string]any)
	if body["project"].(map[string]any)["id"] != "0-1" || body["description"] != "Steps\n" || body["usesMarkdown"] != true {
		t.Fatalf("create body: %v", body)
	}
	cmd := f.sent("/api/commands")[0].(map[string]any)
	if cmd["query"] != "Assignee jdoe subtask of ABC-1" || cmd["issues"].([]any)[0].(map[string]any)["idReadable"] != "ABC-7" {
		t.Fatalf("command body: %v", cmd)
	}
	// Sprints take the internal id; the readable one gives HTTP 400.
	if sp := f.sent("/api/agiles/121-1/sprints/122-2/issues")[0].(map[string]any); sp["id"] != "2-7" {
		t.Fatalf("sprint body: %v", sp)
	}
	if sp := m["sprint"].(map[string]any); sp["onBoard"] != true || sp["warning"] != nil {
		t.Fatalf("sprint check: %v", sp)
	}
}

func TestCreateIssueReportsFailedSteps(t *testing.T) {
	f := newFake(t)
	f.failCmd, f.archived = true, true
	m := run(t, f.client(), "create_issue", Args{"project": "ABC", "summary": "x", "command": "Assignee nobody", "board": "Team Board", "sprint": "S2"})
	if m["created"] != "ABC-7" {
		t.Fatalf("create: %v", m)
	}
	p := m["problems"].([]any)
	if len(p) != 2 || !strings.Contains(p[0].(string), "Unknown user: nobody") || !strings.Contains(p[1].(string), "archived") {
		t.Fatalf("problems: %v", p)
	}
	if _, err := tool(t, "create_issue").Run(context.Background(), f.client(), Args{"project": "ABC", "summary": "x", "board": "Team Board"}); err == nil {
		t.Fatal("a board without a sprint was taken")
	}
	if _, err := tool(t, "create_issue").Run(context.Background(), f.client(), Args{"project": "ZZZ", "summary": "x"}); err == nil {
		t.Fatal("an unknown project was taken")
	}
}

func TestAddToUnknownSprint(t *testing.T) {
	f := newFake(t)
	_, err := tool(t, "add_to_sprint").Run(context.Background(), f.client(), Args{"id": "ABC-7", "board": "Team Board", "sprint": "S9"})
	if err == nil || !strings.Contains(err.Error(), "not on board") {
		t.Fatalf("unknown sprint: %v", err)
	}
}

func TestApplyCommandAndComment(t *testing.T) {
	f := newFake(t)
	m := run(t, f.client(), "apply_command", Args{"issues": []any{"ABC-7"}, "command": "State Done", "comment": "fixed"})
	if m["applied"] != "State Done" || len(m["issues"].([]any)) != 1 {
		t.Fatalf("apply: %v", m)
	}
	if cmd := f.sent("/api/commands")[0].(map[string]any); cmd["comment"] != "fixed" {
		t.Fatalf("command body: %v", cmd)
	}
	if _, err := tool(t, "apply_command").Run(context.Background(), f.client(), Args{"issues": "ABC-7, ../x", "command": "State Done"}); err == nil {
		t.Fatal("a bad id in the list was taken")
	}
	m = run(t, f.client(), "add_comment", Args{"id": "ABC-7", "text": "Looks good"})
	if m["commentId"] != "4-1" {
		t.Fatalf("comment: %v", m)
	}
}

func TestLogWorkSendsDayInUTC(t *testing.T) {
	f := newFake(t)
	m := run(t, f.client(), "log_work", Args{"id": "ABC-7", "minutes": float64(90), "date": "2026-12-01", "text": "review"})
	if m["logged"] != "1h 30m" {
		t.Fatalf("log: %v", m)
	}
	body := f.sent("/api/issues/ABC-7/timeTracking/workItems")[0].(map[string]any)
	want := float64(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).UnixMilli())
	if body["date"] != want || body["duration"].(map[string]any)["minutes"] != float64(90) {
		t.Fatalf("work item body: %v", body)
	}
	for _, bad := range []Args{{"id": "ABC-7", "minutes": float64(0)}, {"id": "ABC-7", "minutes": float64(5000)}, {"id": "ABC-7", "minutes": float64(5), "date": "1 Dec"}} {
		if _, err := tool(t, "log_work").Run(context.Background(), f.client(), bad); err == nil {
			t.Errorf("bad work item taken: %v", bad)
		}
	}
}

func TestErrorsAreReadable(t *testing.T) {
	f := newFake(t)
	_, err := tool(t, "get_issue").Run(context.Background(), f.client(), Args{"id": "NOPE-1"})
	if err == nil || !strings.Contains(err.Error(), "Entity with id NOPE-1 not found") {
		t.Fatalf("404: %v", err)
	}
	_, err = NewClient(f.srv.URL, "perm-wrong").Me(context.Background())
	if err == nil || !strings.Contains(err.Error(), "token is wrong") || strings.Contains(err.Error(), "perm-wrong") {
		t.Fatalf("401: %v", err)
	}
}

func TestWritesAreMarked(t *testing.T) {
	writes := map[string]bool{}
	for _, x := range Tools() {
		if !json.Valid(x.Schema) {
			t.Errorf("%s: schema is not JSON", x.Name)
		}
		writes[x.Name] = x.Writes
	}
	for _, n := range []string{"create_issue", "update_issue", "apply_command", "add_comment", "add_to_sprint", "log_work"} {
		if !writes[n] {
			t.Errorf("%s changes YouTrack but is not marked Writes", n)
		}
	}
	for _, n := range []string{"get_me", "list_projects", "search_issues", "get_issue", "get_comments", "get_work_items", "list_boards"} {
		if w, ok := writes[n]; !ok || w {
			t.Errorf("%s: missing or marked Writes", n)
		}
	}
}

func TestSettingsSaveCheckAndReload(t *testing.T) {
	f := newFake(t)
	path := filepath.Join(t.TempDir(), "youtrack.dat")
	s := NewSettings(path)
	if _, err := s.Client(); err == nil || !strings.Contains(err.Error(), "not set up") {
		t.Fatalf("empty settings: %v", err)
	}
	if _, err := s.Set(context.Background(), f.srv.URL, "perm-wrong"); err == nil {
		t.Fatal("a wrong token was saved")
	}
	if s.Configured() {
		t.Fatal("a wrong token left a file")
	}
	st, err := s.Set(context.Background(), f.srv.URL+"/", " "+testToken+" ")
	if err != nil || st.Login != "jdoe" || st.URL != f.srv.URL || !st.Configured {
		t.Fatalf("set: %+v %v", st, err)
	}
	if data, _ := json.Marshal(st); strings.Contains(string(data), testToken) {
		t.Fatal("the status holds the token")
	}
	if raw, _ := os.ReadFile(path); strings.Contains(string(raw), testToken) && isWindows() {
		t.Fatal("the token is stored in plain text on Windows")
	}
	again := NewSettings(path) // as after a restart
	again.Refresh(context.Background())
	if st := again.Status(); st.Login != "jdoe" || st.URL != f.srv.URL || st.Error != "" {
		t.Fatalf("after reload: %+v", st)
	}
	if err := again.Clear(); err != nil || again.Configured() {
		t.Fatalf("clear: %v", err)
	}
}

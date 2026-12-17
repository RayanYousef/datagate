package clients

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sessions.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if l := s.List(); len(l) != 1 || s.MainKey() != l[0].Key {
		t.Fatalf("a new store should have one link, has %d", len(l))
	}
	c, err := s.Put(Client{Key: NewKey(), Label: " laptop ", Folder: dir, Mode: ReadWrite})
	if err != nil {
		t.Fatal(err)
	}
	if c.Label != "laptop" || c.Created.IsZero() {
		t.Fatalf("put returned %+v", c)
	}

	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := s2.Get(c.Key)
	if !ok || got.Folder != dir || got.Mode != ReadWrite || !got.Created.Equal(c.Created) {
		t.Fatalf("reloaded %+v", got)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("leftover temp files: %d entries", len(entries))
	}
}

func TestStoreDefaultsToReadOnly(t *testing.T) {
	s, _ := Open(filepath.Join(t.TempDir(), "s.json"))
	c, err := s.Put(Client{Key: NewKey()})
	if err != nil {
		t.Fatal(err)
	}
	if c.Mode != ReadOnly || c.CanWrite() {
		t.Fatalf("default mode %q", c.Mode)
	}
}

func TestStoreRejectsBadInput(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f.txt")
	_ = os.WriteFile(file, nil, 0o644)
	s, _ := Open(filepath.Join(dir, "s.json"))
	for name, c := range map[string]Client{
		"short key":       {Key: "abc"},
		"key with slash":  {Key: "abcdefghijklmnop/q"},
		"key with dots":   {Key: "..abcdefghijklmnop"},
		"bad mode":        {Key: NewKey(), Mode: "admin"},
		"relative folder": {Key: NewKey(), Folder: "shared"},
		"missing folder":  {Key: NewKey(), Folder: filepath.Join(dir, "missing")},
		"file not folder": {Key: NewKey(), Folder: file},
		"long label":      {Key: NewKey(), Label: strings.Repeat("x", 201)},
	} {
		if _, err := s.Put(c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if len(s.List()) != 1 {
		t.Fatal("a bad client was stored")
	}
}

func TestStorePicksUpHandEdits(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.json")
	s, _ := Open(path)
	now := time.Now()
	s.now = func() time.Time { return now }

	key := NewKey()
	edit := `{"version":1,"clients":[{"key":"` + key + `","folder":"","mode":"READ-WRITE"}]}`
	if err := os.WriteFile(path, []byte(edit), 0o600); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Second)
	c, ok := s.Get(key)
	if !ok {
		t.Fatal("hand edit not picked up")
	}
	if c.Mode != ReadOnly {
		t.Fatalf("a mistyped mode must mean read-only, got %q", c.Mode)
	}

	// A broken edit keeps the last good settings.
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Second)
	if _, ok := s.Get(key); !ok {
		t.Fatal("broken file dropped the settings")
	}
}

func TestNewKeysAreValidAndUnique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		k := NewKey()
		if !ValidKey(k) || seen[k] {
			t.Fatalf("bad key %q", k)
		}
		seen[k] = true
	}
}

func TestTrackerLimits(t *testing.T) {
	tr := NewTracker()
	for i := 0; i < maxRejected+50; i++ {
		tr.Reject(NewKey(), nil)
	}
	for i := 0; i < maxSessions+50; i++ {
		tr.Touch(NewKey(), "k", nil)
	}
	ss, rr := tr.Snapshot()
	if len(rr) > maxRejected || len(ss) > maxSessions {
		t.Fatalf("tracker grew to %d sessions, %d rejected", len(ss), len(rr))
	}
}

func TestSeveralFolders(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	for _, d := range []string{a, b} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "sessions.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Put(Client{Key: NewKey(), Folders: []string{" " + a + " ", "", b, a + string(filepath.Separator)}})
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Folders) != 2 || c.Folders[0] != a || c.Folders[1] != b || c.Folder != a {
		t.Fatalf("folders %q, folder %q", c.Folders, c.Folder)
	}
	if _, err := s.Put(Client{Key: NewKey(), Folders: []string{a, "relative"}}); err == nil {
		t.Fatal("relative folder accepted")
	}
	if _, err := s.Put(Client{Key: NewKey(), Folders: []string{a, filepath.Join(dir, "missing")}}); err == nil {
		t.Fatal("missing folder accepted")
	}
	many := make([]string, MaxFolders+1)
	for i := range many {
		many[i] = filepath.Join(dir, "m"+strings.Repeat("x", i))
		os.Mkdir(many[i], 0o755)
	}
	if _, err := s.Put(Client{Key: NewKey(), Folders: many}); err == nil {
		t.Fatal("too many folders accepted")
	}
	// Clearing the list removes all access.
	c2, err := s.Put(Client{Key: c.Key, Folders: []string{}})
	if err != nil || len(c2.FolderList()) != 0 || c2.Folder != "" {
		t.Fatalf("cleared: %+v %v", c2, err)
	}

	// A file written by an older version has only "folder".
	old := NewKey()
	data := `{"version":1,"clients":[{"key":"` + old + `","label":"old","folder":"` + strings.ReplaceAll(b, `\`, `\\`) + `","mode":"read-write","created":"2026-01-01T00:00:00Z"},` +
		`{"key":"` + NewKey() + `","label":"hand","folders":["relative","` + strings.ReplaceAll(a, `\`, `\\`) + `"],"folder":"","mode":"read-only","created":"2026-01-01T00:00:00Z"}]}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	s3, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := s3.Get(old)
	if l := got.FolderList(); len(l) != 1 || l[0] != b || got.Folder != b {
		t.Fatalf("old file: %+v", got)
	}
	for _, c := range s3.List() {
		if c.Label == "hand" && (len(c.Folders) != 1 || c.Folders[0] != a || c.Folder != a) {
			t.Fatalf("relative folder kept: %+v", c)
		}
	}
	// Saving keeps "folder" for older versions.
	if _, err := s3.Put(got); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), `"folder": "`+strings.ReplaceAll(b, `\`, `\\`)+`"`) || !strings.Contains(string(raw), `"folders": [`) {
		t.Fatalf("saved file:\n%s", raw)
	}
}

func TestGateSwitches(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	_ = os.Mkdir(a, 0o755)
	_ = os.Mkdir(b, 0o755)
	path := filepath.Join(dir, "sessions.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if g := s.Gate(); !g.FilesOn() || g.Files != ReadOnly || g.GitHubOn() || len(g.Folders) != 0 {
		t.Fatalf("a new gate should be read-only files, GitHub off, no folders: %+v", g)
	}
	g, err := s.SetGate(Gate{Files: ReadWrite, GitHub: "off", Folders: []Folder{{Path: " " + a + " ", On: true}, {Path: b}, {Path: a, On: false}, {Path: ""}}})
	if err != nil {
		t.Fatal(err)
	}
	if g.GitHub != "" || len(g.Folders) != 2 || g.Folders[0] != (Folder{Path: a, On: true}) || g.Folders[1] != (Folder{Path: b}) {
		t.Fatalf("set gate: %+v", g)
	}
	if on := g.OnFolders(); len(on) != 1 || on[0] != a {
		t.Fatalf("on folders %v", on)
	}
	for name, bad := range map[string]Gate{
		"bad files mode":  {Files: "admin"},
		"bad GitHub mode": {GitHub: "all"},
		"relative folder": {Folders: []Folder{{Path: "shared", On: true}}},
		"missing folder":  {Folders: []Folder{{Path: filepath.Join(dir, "missing")}}},
	} {
		if _, err := s.SetGate(bad); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// A folder already in the gate may go missing (an unplugged drive) and
	// stays when the switches are saved again.
	if err := os.Remove(b); err != nil {
		t.Fatal(err)
	}
	g.Folders[1].On = true
	if _, err := s.SetGate(g); err != nil {
		t.Fatalf("a known missing folder was refused: %v", err)
	}
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if g2 := s2.Gate(); g2.Files != ReadWrite || len(g2.OnFolders()) != 2 {
		t.Fatalf("reloaded gate %+v", g2)
	}
	// The returned gate is a copy.
	g3 := s2.Gate()
	g3.Folders[0].On = false
	if !s2.Gate().Folders[0].On {
		t.Fatal("changing a returned gate changed the store")
	}
}

func TestOlderFileIsMigrated(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	_ = os.Mkdir(a, 0o755)
	_ = os.Mkdir(b, 0o755)
	k1, k2 := NewKey(), NewKey()
	old := `{"version":1,"clients":[
	{"key":"` + k1 + `","label":"one","folders":[` + jsonString(a) + `],"folder":` + jsonString(a) + `,"mode":"read-only","github":"read-write","created":"2026-01-01T00:00:00Z"},
	{"key":"` + k2 + `","label":"two","folders":[` + jsonString(a) + `,` + jsonString(b) + `],"folder":` + jsonString(a) + `,"mode":"read-write","created":"2026-02-01T00:00:00Z"}]}`
	path := filepath.Join(dir, "sessions.json")
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	g := s.Gate()
	if g.Files != ReadWrite || g.GitHub != ReadWrite || len(g.Folders) != 2 || len(g.OnFolders()) != 2 {
		t.Fatalf("migrated gate %+v", g)
	}
	if s.MainKey() != k1 || !s.Known(k2) {
		t.Fatal("the oldest key should be the main link, and the others still known")
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), `"version": 2`) || !strings.Contains(string(data), `"gate"`) {
		t.Fatalf("the migrated file was not saved: %s", data)
	}
	n, err := s.DropOldKeys()
	if err != nil || n != 1 || s.Known(k2) || !s.Known(k1) {
		t.Fatalf("drop old keys: %d %v", n, err)
	}
	k3, err := s.NewLink()
	if err != nil || s.Known(k1) || !s.Known(k3) || s.MainKey() != k3 {
		t.Fatalf("new link: %v", err)
	}
	if g2 := s.Gate(); len(g2.Folders) != 2 {
		t.Fatal("a new link changed the switches")
	}
}

func TestHandEditedGateCannotGrantMore(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sessions.json")
	k := NewKey()
	if err := os.WriteFile(path, []byte(`{"version":2,"gate":{"files":"everything","github":"yes","folders":[{"path":"relative","on":true}]},"clients":[{"key":"`+k+`","created":"2026-01-01T00:00:00Z"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if g := s.Gate(); g.FilesOn() || g.GitHubOn() || len(g.Folders) != 0 {
		t.Fatalf("hand-edited gate %+v", g)
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

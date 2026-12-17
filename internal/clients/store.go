// Package clients keeps DataGate's settings in a JSON file (sessions.json):
// the secret links (client keys) and the switches that decide what every
// link may reach. It also tracks the live MCP sessions.
package clients

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Mode says what a client key may do in its folder.
type Mode string

const (
	ReadOnly  Mode = "read-only"
	ReadWrite Mode = "read-write"
)

// MaxFolders is the most folders a client key, or the gate, may have.
const MaxFolders = 50

// Gate holds the switches that apply to every link: whether files can be
// reached (off, read-only or read-write), whether GitHub and YouTrack can,
// and the folders, each turned on or off. A folder that is off cannot be
// reached.
type Gate struct {
	Files    Mode     `json:"files"`
	GitHub   Mode     `json:"github"`
	YouTrack Mode     `json:"youtrack"`
	Folders  []Folder `json:"folders"`
}

// Folder is one folder of the gate.
type Folder struct {
	Path string `json:"path"`
	On   bool   `json:"on"`
}

// OnFolders returns the paths of the folders that are turned on.
func (g Gate) OnFolders() []string {
	var out []string
	for _, f := range g.Folders {
		if f.On {
			out = append(out, f.Path)
		}
	}
	return out
}

// FilesOn reports whether files can be reached at all.
func (g Gate) FilesOn() bool { return g.Files == ReadOnly || g.Files == ReadWrite }

// GitHubOn reports whether GitHub can be reached at all.
func (g Gate) GitHubOn() bool { return g.GitHub == ReadOnly || g.GitHub == ReadWrite }

// YouTrackOn reports whether YouTrack can be reached at all.
func (g Gate) YouTrackOn() bool { return g.YouTrack == ReadOnly || g.YouTrack == ReadWrite }

func (g Gate) clone() Gate {
	g.Folders = slices.Clone(g.Folders)
	return g
}

// Client is one client key and its settings. A key with no folder has no
// access at all.
type Client struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	// Folders are the folders the key may reach. Folder is the first of
	// them, kept so that files written by older versions still load and
	// older versions can still read this file.
	Folders []string `json:"folders,omitempty"`
	Folder  string   `json:"folder"`
	Mode    Mode     `json:"mode"`
	// GitHub is the key's GitHub access: "" (off), read-only or read-write.
	GitHub  Mode      `json:"github,omitempty"`
	Created time.Time `json:"created"`
	// Main marks the link the settings page shows. Other keys are older
	// links that still work until they are turned off.
	Main bool `json:"main,omitempty"`
}

// FolderList returns the key's folders. A client saved by an older version
// has only Folder.
func (c Client) FolderList() []string {
	if len(c.Folders) > 0 {
		return c.Folders
	}
	if c.Folder != "" {
		return []string{c.Folder}
	}
	return nil
}

// CanWrite reports whether the key may change files. Anything other than
// an explicit read-write mode is read-only.
func (c Client) CanWrite() bool { return c.Mode == ReadWrite }

type fileFormat struct {
	Version int      `json:"version"`
	Gate    *Gate    `json:"gate,omitempty"`
	Clients []Client `json:"clients"`
}

var keyPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)

// ValidKey reports whether k has the form of a client key: 16 to 128
// letters, digits, "-" or "_". It does not say whether the key is known.
func ValidKey(k string) bool { return keyPattern.MatchString(k) }

// NewKey returns a new random client key (256 bits, URL-safe).
func NewKey() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// Store holds the client keys and saves them to a JSON file. Edits made to
// the file by hand are picked up on the next lookup.
type Store struct {
	path string

	mu        sync.Mutex
	clients   map[string]Client
	gate      Gate
	modTime   time.Time
	size      int64
	lastCheck time.Time
	now       func() time.Time
}

// reloadEvery limits how often the file is checked for outside edits.
const reloadEvery = time.Second

// Open loads the store from path, creating an empty file if there is none.
func Open(path string) (*Store, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	s := &Store{path: abs, clients: map[string]Client{}, now: time.Now}
	if _, err := os.Stat(abs); errors.Is(err, os.ErrNotExist) {
		s.gate = Gate{Files: ReadOnly}
		if err := s.saveLocked(); err != nil {
			return nil, err
		}
	}
	migrated, err := s.loadFile()
	if err != nil {
		return nil, err
	}
	// The first run makes the one link; a file from an older version gets
	// its gate (see migrateGate). Both are saved at once.
	if len(s.clients) == 0 {
		k := NewKey()
		s.clients[k] = Client{Key: k, Label: "DataGate link", Mode: ReadOnly, Created: s.now().UTC().Truncate(time.Second), Main: true}
		migrated = true
	}
	if migrated {
		if err := s.saveLocked(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// Gate returns the switches that apply to every link.
func (s *Store) Gate() Gate {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reloadIfChangedLocked()
	return s.gate.clone()
}

// SetGate checks and saves new switches. A folder that is new must exist;
// one that was already there is kept even if it is missing right now (an
// unplugged drive).
func (s *Store) SetGate(g Gate) (Gate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reloadIfChangedLocked()
	g, err := normalizeGate(g, s.gate)
	if err != nil {
		return Gate{}, err
	}
	prev := s.gate
	s.gate = g
	if err := s.saveLocked(); err != nil {
		s.gate = prev
		return Gate{}, err
	}
	return g.clone(), nil
}

// MainKey returns the key of the link the settings page shows.
func (s *Store) MainKey() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reloadIfChangedLocked()
	k, _ := s.mainLocked()
	return k
}

// mainLocked returns the main link: the one marked Main, else the oldest.
// The second result is the key marked Main, or "" if none is.
func (s *Store) mainLocked() (string, string) {
	l := s.sortedLocked()
	for _, c := range l {
		if c.Main {
			return c.Key, c.Key
		}
	}
	if len(l) > 0 {
		return l[0].Key, ""
	}
	return "", ""
}

// Known reports whether key is one of the links. Every link reaches the
// same things; only the main one is shown, older ones keep working until
// they are turned off.
func (s *Store) Known(key string) bool {
	if !ValidKey(key) {
		return false
	}
	_, ok := s.Get(key)
	return ok
}

// DropOldKeys removes every link but the main one, and returns how many it
// removed.
func (s *Store) DropOldKeys() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reloadIfChangedLocked()
	n := len(s.clients)
	if n <= 1 {
		return 0, nil
	}
	main, _ := s.mainLocked()
	keep := s.clients[main]
	keep.Main = true
	prev := s.clients
	s.clients = map[string]Client{main: keep}
	if err := s.saveLocked(); err != nil {
		s.clients = prev
		return 0, err
	}
	return n - 1, nil
}

// NewLink replaces every link with one new link, so every old link (and
// every app sign-in made with one) stops working at once.
func (s *Store) NewLink() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reloadIfChangedLocked()
	k := NewKey()
	prev := s.clients
	s.clients = map[string]Client{k: {Key: k, Label: "DataGate link", Mode: ReadOnly, Created: s.now().UTC().Truncate(time.Second), Main: true}}
	if err := s.saveLocked(); err != nil {
		s.clients = prev
		return "", err
	}
	return k, nil
}

// normalizeGate checks g. Folders already in old may be missing right now.
func normalizeGate(g Gate, old Gate) (Gate, error) {
	var err error
	if g.Files, err = gateMode(g.Files, "Files"); err != nil {
		return Gate{}, err
	}
	if g.GitHub, err = gateMode(g.GitHub, "GitHub"); err != nil {
		return Gate{}, err
	}
	if g.YouTrack, err = gateMode(g.YouTrack, "YouTrack"); err != nil {
		return Gate{}, err
	}
	var known []string
	for _, f := range old.Folders {
		known = append(known, f.Path)
	}
	var folders []Folder
	var paths []string
	for _, f := range g.Folders {
		p := strings.TrimSpace(f.Path)
		if p == "" {
			continue
		}
		if !filepath.IsAbs(p) {
			return Gate{}, fmt.Errorf("folder %q must be an absolute path, like C:\\Users\\you\\shared", p)
		}
		p = filepath.Clean(p)
		if containsPath(paths, p) {
			continue
		}
		if !containsPath(known, p) {
			info, err := os.Stat(p)
			if err != nil {
				return Gate{}, fmt.Errorf("folder %q cannot be opened: %v", p, err)
			}
			if !info.IsDir() {
				return Gate{}, fmt.Errorf("%q is not a folder", p)
			}
		}
		paths = append(paths, p)
		folders = append(folders, Folder{Path: p, On: f.On})
	}
	if len(folders) > MaxFolders {
		return Gate{}, fmt.Errorf("DataGate can have %d folders at most", MaxFolders)
	}
	g.Folders = folders
	return g, nil
}

func gateMode(m Mode, what string) (Mode, error) {
	switch m {
	case ReadOnly, ReadWrite:
		return m, nil
	case "", "off":
		return "", nil
	}
	return "", fmt.Errorf("%s must be off, %q or %q", what, ReadOnly, ReadWrite)
}

// cleanGate tidies a gate read from the file. A mistyped switch turns that
// part off, so a hand edit can never grant more than it says.
func cleanGate(g Gate) Gate {
	if g.Files != ReadOnly && g.Files != ReadWrite {
		g.Files = ""
	}
	if g.GitHub != ReadOnly && g.GitHub != ReadWrite {
		g.GitHub = ""
	}
	if g.YouTrack != ReadOnly && g.YouTrack != ReadWrite {
		g.YouTrack = ""
	}
	var folders []Folder
	var paths []string
	for _, f := range g.Folders {
		p := strings.TrimSpace(f.Path)
		if p == "" || !filepath.IsAbs(p) {
			continue
		}
		p = filepath.Clean(p)
		if !containsPath(paths, p) && len(folders) < MaxFolders {
			paths = append(paths, p)
			folders = append(folders, Folder{Path: p, On: f.On})
		}
	}
	g.Folders = folders
	return g
}

// migrateGate makes the gate for a file from a version that had settings
// per key: every key's folders, turned on; files read-write if any key with
// a folder could write, else read-only; GitHub the widest any key had.
func migrateGate(list []Client) Gate {
	var g Gate
	var paths []string
	for _, c := range list {
		fl := c.FolderList()
		if len(fl) > 0 {
			if g.Files == "" {
				g.Files = ReadOnly
			}
			if c.Mode == ReadWrite {
				g.Files = ReadWrite
			}
		}
		for _, p := range fl {
			if !containsPath(paths, p) && len(paths) < MaxFolders {
				paths = append(paths, p)
				g.Folders = append(g.Folders, Folder{Path: p, On: true})
			}
		}
		if c.GitHub == ReadWrite || (c.GitHub == ReadOnly && g.GitHub == "") {
			g.GitHub = c.GitHub
		}
	}
	if g.Files == "" {
		g.Files = ReadOnly
	}
	return g
}

// Path returns the file the store is saved in.
func (s *Store) Path() string { return s.path }

// Get returns the settings for key, if the key is known.
func (s *Store) Get(key string) (Client, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reloadIfChangedLocked()
	c, ok := s.clients[key]
	c.Folders = slices.Clone(c.Folders)
	return c, ok
}

// List returns all clients, oldest first.
func (s *Store) List() []Client {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reloadIfChangedLocked()
	return s.sortedLocked()
}

// Put adds or replaces a client after checking it, and saves the file.
func (s *Store) Put(c Client) (Client, error) {
	c, err := normalize(c)
	if err != nil {
		return Client{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reloadIfChangedLocked()
	if old, ok := s.clients[c.Key]; ok && !old.Created.IsZero() {
		c.Created = old.Created
	}
	if old, ok := s.clients[c.Key]; ok && old.Main {
		c.Main = true
	} else if _, main := s.mainLocked(); main != "" {
		c.Main = false
	}
	if c.Created.IsZero() {
		c.Created = s.now().UTC().Truncate(time.Second)
	}
	prev, had := s.clients[c.Key]
	s.clients[c.Key] = c
	if err := s.saveLocked(); err != nil {
		if had {
			s.clients[c.Key] = prev
		} else {
			delete(s.clients, c.Key)
		}
		return Client{}, err
	}
	c.Folders = slices.Clone(c.Folders)
	return c, nil
}

// Delete removes a client and saves the file.
func (s *Store) Delete(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reloadIfChangedLocked()
	prev, ok := s.clients[key]
	if !ok {
		return fmt.Errorf("unknown client key")
	}
	delete(s.clients, key)
	if err := s.saveLocked(); err != nil {
		s.clients[key] = prev
		return err
	}
	return nil
}

func normalize(c Client) (Client, error) {
	if !ValidKey(c.Key) {
		return Client{}, errors.New("a client key must be 16 to 128 letters, digits, '-' or '_'")
	}
	c.Label = strings.TrimSpace(c.Label)
	if len(c.Label) > 200 {
		return Client{}, errors.New("label is too long (200 characters at most)")
	}
	switch c.Mode {
	case ReadOnly, ReadWrite:
	case "":
		c.Mode = ReadOnly
	default:
		return Client{}, fmt.Errorf("mode must be %q or %q", ReadOnly, ReadWrite)
	}
	switch c.GitHub {
	case "", ReadOnly, ReadWrite:
	case "off":
		c.GitHub = ""
	default:
		return Client{}, fmt.Errorf("GitHub access must be off, %q or %q", ReadOnly, ReadWrite)
	}
	in := c.Folders
	if len(in) == 0 {
		in = []string{c.Folder}
	}
	var folders []string
	for _, f := range in {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		if !filepath.IsAbs(f) {
			return Client{}, fmt.Errorf("folder %q must be an absolute path, like C:\\Users\\you\\shared", f)
		}
		f = filepath.Clean(f)
		info, err := os.Stat(f)
		if err != nil {
			return Client{}, fmt.Errorf("folder %q cannot be opened: %v", f, err)
		}
		if !info.IsDir() {
			return Client{}, fmt.Errorf("%q is not a folder", f)
		}
		if !containsPath(folders, f) {
			folders = append(folders, f)
		}
	}
	if len(folders) > MaxFolders {
		return Client{}, fmt.Errorf("a client key can have %d folders at most", MaxFolders)
	}
	c.Folders, c.Folder = folders, ""
	if len(folders) > 0 {
		c.Folder = folders[0]
	}
	return c, nil
}

// containsPath reports whether list has p. Windows paths are compared
// without regard to case.
func containsPath(list []string, p string) bool {
	for _, q := range list {
		if q == p || (runtime.GOOS == "windows" && strings.EqualFold(q, p)) {
			return true
		}
	}
	return false
}

// cleanLoaded tidies the folders of a client read from the file: only
// absolute paths count (a relative path in a hand-edited file would depend
// on the server's working folder), at most MaxFolders, and Folder is the
// first of them.
func cleanLoaded(c Client) Client {
	var folders []string
	for _, f := range c.FolderList() {
		f = strings.TrimSpace(f)
		if f == "" || !filepath.IsAbs(f) {
			continue
		}
		f = filepath.Clean(f)
		if !containsPath(folders, f) && len(folders) < MaxFolders {
			folders = append(folders, f)
		}
	}
	c.Folders, c.Folder = folders, ""
	if len(folders) > 0 {
		c.Folder = folders[0]
	}
	return c
}

func (s *Store) sortedLocked() []Client {
	out := make([]Client, 0, len(s.clients))
	for _, c := range s.clients {
		c.Folders = slices.Clone(c.Folders)
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Created.Equal(out[j].Created) {
			return out[i].Created.Before(out[j].Created)
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// reloadIfChangedLocked re-reads the file if it was edited by hand. If the
// edited file is broken, the last good settings stay in use.
func (s *Store) reloadIfChangedLocked() {
	if s.now().Sub(s.lastCheck) < reloadEvery {
		return
	}
	s.lastCheck = s.now()
	info, err := os.Stat(s.path)
	if err != nil || (info.ModTime().Equal(s.modTime) && info.Size() == s.size) {
		return
	}
	_, _ = s.loadFile()
}

// loadFile reads the file. It reports whether the file had no gate yet
// (an older version's file), in which case one was made from its keys.
func (s *Store) loadFile() (bool, error) {
	data, err := os.ReadFile(s.path)
	if err != nil {
		return false, err
	}
	var f fileFormat
	if err := json.Unmarshal(data, &f); err != nil {
		return false, fmt.Errorf("%s is not valid JSON: %w", s.path, err)
	}
	clients := make(map[string]Client, len(f.Clients))
	for _, c := range f.Clients {
		if !ValidKey(c.Key) {
			return false, fmt.Errorf("%s has an invalid client key", s.path)
		}
		// A mistyped mode in a hand-edited file must not grant writes.
		if c.Mode != ReadWrite {
			c.Mode = ReadOnly
		}
		// A mistyped GitHub setting turns GitHub off.
		if c.GitHub != ReadOnly && c.GitHub != ReadWrite {
			c.GitHub = ""
		}
		clients[c.Key] = cleanLoaded(c)
	}
	migrated := f.Gate == nil
	if migrated {
		list := make([]Client, 0, len(clients))
		for _, c := range clients {
			list = append(list, c)
		}
		sort.Slice(list, func(i, j int) bool {
			if !list[i].Created.Equal(list[j].Created) {
				return list[i].Created.Before(list[j].Created)
			}
			return list[i].Key < list[j].Key
		})
		s.gate = migrateGate(list)
		if len(list) > 0 {
			c := clients[list[0].Key]
			c.Main = true
			clients[list[0].Key] = c
		}
	} else {
		s.gate = cleanGate(*f.Gate)
	}
	s.clients = clients
	if info, err := os.Stat(s.path); err == nil {
		s.modTime, s.size = info.ModTime(), info.Size()
	}
	return migrated, nil
}

// saveLocked writes the file atomically: a temporary file next to it, then
// a rename, so a crash never leaves half a file.
func (s *Store) saveLocked() error {
	data, err := json.MarshalIndent(fileFormat{Version: 2, Gate: &s.gate, Clients: s.sortedLocked()}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".sessions-*.json.tmp")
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
	if info, err := os.Stat(s.path); err == nil {
		s.modTime, s.size = info.ModTime(), info.Size()
	}
	return nil
}

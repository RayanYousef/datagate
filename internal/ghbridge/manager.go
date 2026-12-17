package ghbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Tool is one tool as github-mcp-server describes it.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// Status is what the settings page shows about GitHub.
type Status struct {
	TokenSet    bool   `json:"tokenSet"`
	Login       string `json:"login"`
	ServerPath  string `json:"serverPath"`
	ServerFound bool   `json:"serverFound"`
	Tools       int    `json:"tools"`
	Error       string `json:"error"`
}

// Manager starts github-mcp-server when needed: one process with full
// access and, only for keys with read-only GitHub access, one started with
// --read-only. Both get the token through an environment variable.
type Manager struct {
	tokens   *TokenStore
	explicit string
	stderr   io.Writer

	mu      sync.Mutex
	rw, ro  *child
	roTools map[string]bool
	login   string
	lastErr string
	tools   int
}

// NewManager makes a manager. serverPath may be "" to look for
// github-mcp-server next to this program, then on PATH.
func NewManager(tokens *TokenStore, serverPath string, stderr io.Writer) *Manager {
	if stderr == nil {
		stderr = io.Discard
	}
	return &Manager{tokens: tokens, explicit: serverPath, stderr: stderr}
}

// FindServer returns the path of github-mcp-server, or "".
func (m *Manager) FindServer() string {
	if m.explicit != "" {
		if _, err := os.Stat(m.explicit); err == nil {
			return m.explicit
		}
		return ""
	}
	names := []string{"github-mcp-server.exe", "github-mcp-server"}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		for _, sub := range []string{"", "github-mcp-server"} {
			for _, n := range names {
				p := filepath.Join(dir, sub, n)
				if info, err := os.Stat(p); err == nil && !info.IsDir() {
					return p
				}
			}
		}
	}
	if p, err := exec.LookPath("github-mcp-server"); err == nil {
		return p
	}
	return ""
}

func (m *Manager) getChildLocked(readOnly bool) (*child, error) {
	cp := &m.rw
	if readOnly {
		cp = &m.ro
	}
	if *cp != nil && !(*cp).dead() {
		return *cp, nil
	}
	*cp = nil
	tok, err := m.tokens.Get()
	if err != nil {
		return nil, err
	}
	if tok == "" {
		return nil, errors.New("GitHub is not set up: no token is saved; the owner can add one in the settings page")
	}
	path := m.FindServer()
	if path == "" {
		return nil, errors.New("github-mcp-server was not found; put github-mcp-server.exe next to DataGate.exe")
	}
	c, err := startChild(path, tok, readOnly, m.stderr)
	if err != nil {
		return nil, err
	}
	if readOnly {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		tools, err := listAll(ctx, c)
		cancel()
		if err != nil {
			c.close()
			return nil, err
		}
		m.roTools = map[string]bool{}
		for _, t := range tools {
			m.roTools[t.Name] = true
		}
	}
	*cp = c
	return c, nil
}

func listAll(ctx context.Context, c *child) ([]Tool, error) {
	var all []Tool
	cursor := ""
	for i := 0; i < 50; i++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := c.call(ctx, "tools/list", params)
		if err != nil {
			return nil, err
		}
		var res struct {
			Tools      []Tool `json:"tools"`
			NextCursor string `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			return nil, fmt.Errorf("unexpected tools/list answer: %w", err)
		}
		all = append(all, res.Tools...)
		if res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
	}
	return all, nil
}

// ListTools returns every tool of the full-access server.
func (m *Manager) ListTools(ctx context.Context) ([]Tool, error) {
	m.mu.Lock()
	c, err := m.getChildLocked(false)
	if err != nil {
		m.lastErr = err.Error()
		m.tools = 0
		m.mu.Unlock()
		return nil, err
	}
	m.mu.Unlock()
	tools, err := listAll(ctx, c)
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		m.lastErr = err.Error()
		return nil, err
	}
	m.lastErr = ""
	m.tools = len(tools)
	return tools, nil
}

// ReadOnlyTools returns the names of the tools that change nothing, or nil
// while they are not known yet (see LoadReadOnly).
func (m *Manager) ReadOnlyTools() map[string]bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.roTools == nil {
		return nil
	}
	out := make(map[string]bool, len(m.roTools))
	for k := range m.roTools {
		out[k] = true
	}
	return out
}

// LoadReadOnly starts the read-only server, if it is not running, which
// learns its tools. Errors are kept for the status and otherwise ignored.
func (m *Manager) LoadReadOnly(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.getChildLocked(true); err != nil {
		m.lastErr = err.Error()
	}
}

// ErrReadOnlyTool refuses a write tool for a read-only key.
var ErrReadOnlyTool = errors.New("access denied: this tool changes things on GitHub, and GitHub is read-only in DataGate's settings")

// Call runs one tool and returns github-mcp-server's raw result.
func (m *Manager) Call(ctx context.Context, readOnly bool, name string, args json.RawMessage) (json.RawMessage, error) {
	m.mu.Lock()
	c, err := m.getChildLocked(readOnly)
	if err == nil && readOnly && !m.roTools[name] {
		err = ErrReadOnlyTool
	}
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage("{}")
	}
	return c.call(ctx, "tools/call", map[string]any{"name": name, "arguments": args})
}

// Stop ends both child processes. They start again on the next call.
func (m *Manager) Stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopLocked()
}

func (m *Manager) stopLocked() {
	for _, c := range []*child{m.rw, m.ro} {
		if c != nil {
			c.close()
		}
	}
	m.rw, m.ro, m.roTools = nil, nil, nil
}

// SetToken checks the token with GitHub, saves it and restarts the server.
func (m *Manager) SetToken(ctx context.Context, token string) error {
	token = strings.TrimSpace(token)
	if len(token) < 20 || len(token) > 255 || strings.ContainsAny(token, " \t\r\n") {
		return errors.New("that does not look like a GitHub token")
	}
	login, err := checkToken(ctx, token)
	if err != nil {
		return err
	}
	if err := m.tokens.Set(token); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopLocked()
	m.login = login
	m.lastErr = ""
	return nil
}

// ClearToken deletes the token and stops the server.
func (m *Manager) ClearToken() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopLocked()
	m.login = ""
	m.tools = 0
	m.lastErr = ""
	return m.tokens.Clear()
}

// RefreshLogin looks up the account of the saved token, for the settings page.
func (m *Manager) RefreshLogin(ctx context.Context) {
	tok, err := m.tokens.Get()
	if err != nil || tok == "" {
		return
	}
	login, err := checkToken(ctx, tok)
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		m.lastErr = err.Error()
		return
	}
	m.login = login
}

// Status reports the state for the settings page. It never includes the token.
func (m *Manager) Status() Status {
	path := m.FindServer()
	m.mu.Lock()
	defer m.mu.Unlock()
	return Status{
		TokenSet:    m.tokens.Has(),
		Login:       m.login,
		ServerPath:  path,
		ServerFound: path != "",
		Tools:       m.tools,
		Error:       m.lastErr,
	}
}

// checkToken asks GitHub which account the token belongs to.
func checkToken(ctx context.Context, token string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/user", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "DataGate")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("cannot reach GitHub to check the token: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return "", errors.New("GitHub refused this token (wrong, expired or revoked)")
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub answered %s when checking the token", resp.Status)
	}
	var u struct {
		Login string `json:"login"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&u)
	return u.Login, nil
}

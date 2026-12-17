package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/RayanYousef/datagate/internal/clients"
	"github.com/RayanYousef/datagate/internal/ghbridge"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// GitHubToolPrefix starts the name of every GitHub tool, so they cannot
// clash with the file tools (both have a delete_file) and apps can tell
// them apart.
const GitHubToolPrefix = "github_"

// GitHub offers GitHub's tools on the gateway by passing each call to
// github-mcp-server, which runs on this computer with the owner's token.
type GitHub struct {
	store *clients.Store
	mgr   *ghbridge.Manager

	mu    sync.Mutex
	srv   *server.MCPServer
	names []string
}

// NewGitHub makes the GitHub part. NewMCPHandler attaches it to the
// gateway; call Reload after that to load the tools.
func NewGitHub(store *clients.Store, mgr *ghbridge.Manager) *GitHub {
	return &GitHub{store: store, mgr: mgr}
}

func (g *GitHub) attach(s *server.MCPServer) {
	g.mu.Lock()
	g.srv = s
	g.mu.Unlock()
}

// readOnlyNames returns the GitHub tools that change nothing, or nil while
// they are not known yet.
func (g *GitHub) readOnlyNames() map[string]bool { return g.mgr.ReadOnlyTools() }

// Reload asks github-mcp-server for its tools and offers them to clients.
// With no token it removes all GitHub tools.
func (g *GitHub) Reload(ctx context.Context) error {
	tools, err := g.mgr.ListTools(ctx)
	if err == nil {
		// Learn which tools only read, for the tool list of read-only
		// access. A failure here is not fatal: calls are checked anyway.
		g.mgr.LoadReadOnly(ctx)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.srv == nil {
		return errors.New("GitHub is not attached to the gateway")
	}
	if len(g.names) > 0 {
		g.srv.DeleteTools(g.names...)
		g.names = nil
	}
	if err != nil {
		return err
	}
	for _, t := range tools {
		schema := t.InputSchema
		if len(schema) == 0 || string(schema) == "null" {
			schema = json.RawMessage(`{"type":"object"}`)
		}
		name := GitHubToolPrefix + t.Name
		g.srv.AddTool(mcp.NewToolWithRawSchema(name, "GitHub, as the user: "+t.Description, schema), g.callFor(t.Name))
		g.names = append(g.names, name)
	}
	return nil
}

// Status is shown on the settings page. It never includes the token.
func (g *GitHub) Status() ghbridge.Status { return g.mgr.Status() }

// SetToken saves a new token, then reloads the tools in the background.
func (g *GitHub) SetToken(ctx context.Context, token string) error {
	if err := g.mgr.SetToken(ctx, token); err != nil {
		return err
	}
	go func() { _ = g.Reload(context.Background()) }()
	return nil
}

// ClearToken deletes the token and removes the GitHub tools.
func (g *GitHub) ClearToken() error {
	err := g.mgr.ClearToken()
	_ = g.Reload(context.Background())
	return err
}

// Stop ends github-mcp-server.
func (g *GitHub) Stop() { g.mgr.Stop() }

func (g *GitHub) callFor(name string) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		key := ClientKeyFromContext(ctx)
		if key == "" || !g.store.Known(key) {
			return mcp.NewToolResultError("access denied: unknown link"), nil
		}
		gate := g.store.Gate()
		if !gate.GitHubOn() {
			return mcp.NewToolResultError("access denied: GitHub is turned off in DataGate's settings"), nil
		}
		args, err := json.Marshal(req.Params.Arguments)
		if err != nil {
			return mcp.NewToolResultError("invalid arguments: " + err.Error()), nil
		}
		raw, err := g.mgr.Call(ctx, gate.GitHub != clients.ReadWrite, name, args)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		res, err := parseResult(raw)
		if err != nil {
			return mcp.NewToolResultError("could not read GitHub's answer: " + err.Error()), nil
		}
		return res, nil
	}
}

// parseResult turns github-mcp-server's raw tools/call result into a result
// for our client. Text and images are passed on; an embedded resource (like
// a file's contents) is passed on as its text.
func parseResult(raw json.RawMessage) (*mcp.CallToolResult, error) {
	var r struct {
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Data     string `json:"data"`
			MimeType string `json:"mimeType"`
			Resource *struct {
				URI      string `json:"uri"`
				MimeType string `json:"mimeType"`
				Text     string `json:"text"`
				Blob     string `json:"blob"`
			} `json:"resource"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	out := &mcp.CallToolResult{IsError: r.IsError}
	for _, c := range r.Content {
		switch c.Type {
		case "text":
			out.Content = append(out.Content, mcp.NewTextContent(c.Text))
		case "image":
			out.Content = append(out.Content, mcp.NewImageContent(c.Data, c.MimeType))
		case "resource":
			if c.Resource == nil {
				continue
			}
			if c.Resource.Text != "" {
				out.Content = append(out.Content, mcp.NewTextContent(c.Resource.Text))
			} else if c.Resource.Blob != "" {
				out.Content = append(out.Content, mcp.NewTextContent("["+c.Resource.URI+": binary content, "+c.Resource.MimeType+", base64]\n"+c.Resource.Blob))
			}
		}
	}
	if len(out.Content) == 0 && !r.IsError {
		out.Content = append(out.Content, mcp.NewTextContent(""))
	}
	return out, nil
}

// errGitHubOff is returned by the settings API when GitHub is not built in.
var errGitHubOff = errors.New("GitHub support is not enabled in this server")

package httpserver

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/RayanYousef/datagate/internal/clients"
	"github.com/RayanYousef/datagate/internal/youtrack"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// YouTrackToolPrefix starts the name of every YouTrack tool.
const YouTrackToolPrefix = "youtrack_"

// YouTrack offers the youtrack_… tools on the gateway. They talk to the
// owner's YouTrack directly over its REST API, with the saved token.
type YouTrack struct {
	store    *clients.Store
	settings *youtrack.Settings
	tools    []youtrack.Tool
	writes   map[string]bool // tool names (with the prefix) that change YouTrack
}

// NewYouTrack makes the YouTrack part. NewMCPHandler attaches it.
func NewYouTrack(store *clients.Store, settings *youtrack.Settings) *YouTrack {
	y := &YouTrack{store: store, settings: settings, tools: youtrack.Tools(), writes: map[string]bool{}}
	for _, t := range y.tools {
		if t.Writes {
			y.writes[YouTrackToolPrefix+t.Name] = true
		}
	}
	return y
}

func (y *YouTrack) attach(s *server.MCPServer) {
	for _, t := range y.tools {
		desc := "YouTrack, as the user: " + t.Description
		s.AddTool(mcp.NewToolWithRawSchema(YouTrackToolPrefix+t.Name, desc, t.Schema), y.callFor(t))
	}
}

// visible reports whether a youtrack_ tool belongs in the tool list.
func (y *YouTrack) visible(g clients.Gate, name string) bool {
	if !g.YouTrackOn() || !y.settings.Configured() {
		return false
	}
	return g.YouTrack == clients.ReadWrite || !y.writes[name]
}

// Status is shown on the settings page. It never includes the token.
func (y *YouTrack) Status() youtrack.Status { return y.settings.Status() }

// Set checks and saves the address and token.
func (y *YouTrack) Set(ctx context.Context, url, token string) (youtrack.Status, error) {
	return y.settings.Set(ctx, url, token)
}

// Clear deletes the address and token.
func (y *YouTrack) Clear() error { return y.settings.Clear() }

// Refresh checks the saved token with YouTrack, for the settings page.
func (y *YouTrack) Refresh(ctx context.Context) { y.settings.Refresh(ctx) }

func (y *YouTrack) callFor(t youtrack.Tool) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		key := ClientKeyFromContext(ctx)
		if key == "" || !y.store.Known(key) {
			return mcp.NewToolResultError("access denied: unknown link"), nil
		}
		g := y.store.Gate()
		if !g.YouTrackOn() {
			return mcp.NewToolResultError("access denied: YouTrack is turned off in DataGate's settings"), nil
		}
		if t.Writes && g.YouTrack != clients.ReadWrite {
			return mcp.NewToolResultError("access denied: YouTrack is read-only in DataGate's settings, so " + YouTrackToolPrefix + t.Name + " is not allowed"), nil
		}
		c, err := y.settings.Client()
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		args := youtrack.Args{}
		if m, ok := req.Params.Arguments.(map[string]any); ok {
			args = m
		} else if req.Params.Arguments != nil {
			raw, err := json.Marshal(req.Params.Arguments)
			if err == nil {
				err = json.Unmarshal(raw, &args)
			}
			if err != nil {
				return mcp.NewToolResultError("invalid arguments"), nil
			}
		}
		out, err := t.Run(ctx, c, args)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		data, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			return mcp.NewToolResultError("could not encode the answer: " + err.Error()), nil
		}
		return mcp.NewToolResultText(string(data)), nil
	}
}

// errYouTrackOff is returned by the settings API when YouTrack is not built in.
var errYouTrackOff = errors.New("YouTrack support is not enabled in this server")

// Package httpserver serves DataGate's one MCP endpoint over streamable
// HTTP, with the file tools, the GitHub tools and the YouTrack tools
// together, and the local settings page.
package httpserver

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"os"
	"strings"

	"github.com/RayanYousef/datagate/filesystemserver"
	"github.com/RayanYousef/datagate/filesystemserver/handler"
	"github.com/RayanYousef/datagate/internal/clients"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// MCPPathPrefix is where the link lives: MCPPathPrefix + "<key>".
const MCPPathPrefix = "/mcp/"

// GitHubPathPrefix is where older versions served GitHub on its own. Such
// links keep working and now reach the same tools as MCPPathPrefix.
const GitHubPathPrefix = "/github/"

// maxBody caps one request body (a write_file call carries the file).
const maxBody = 64 << 20

const sessionHeader = "Mcp-Session-Id"

type ctxKey struct{}

// ClientKeyFromContext returns the key of the link the request came in on.
func ClientKeyFromContext(ctx context.Context) string {
	k, _ := ctx.Value(ctxKey{}).(string)
	return k
}

// Gateway is the MCP endpoint: one MCP server with the file tools and, when
// set up, the GitHub tools (named github_…) and the YouTrack tools (named
// youtrack_…).
type Gateway struct {
	handler http.Handler
	srv     *server.MCPServer
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) { g.handler.ServeHTTP(w, r) }

// ToolsChanged tells connected apps to fetch the tool list again, after a
// switch was turned on or off. Apps that do not listen still get the right
// answer on their next call, because every call checks the switches.
func (g *Gateway) ToolsChanged() {
	g.srv.SendNotificationToAllClients(string(mcp.MethodNotificationToolsListChanged), nil)
}

// NewMCPHandler returns the endpoint for MCPPathPrefix (and the older
// GitHubPathPrefix). Access is checked on every request by the key in the
// URL, never by the session ID: the session ID is chosen by the library and
// is not a secret. What a known key may reach is decided by the gate's
// switches, read again on every call. gh and yt may be nil.
func NewMCPHandler(store *clients.Store, tracker *clients.Tracker, gh *GitHub, yt *YouTrack) *Gateway {
	hooks := &server.Hooks{}
	hooks.AddAfterInitialize(func(ctx context.Context, _ any, req *mcp.InitializeRequest, _ *mcp.InitializeResult) {
		if cs := server.ClientSessionFromContext(ctx); cs != nil {
			tracker.SetClientInfo(cs.SessionID(), ClientKeyFromContext(ctx),
				req.Params.ClientInfo.Name, req.Params.ClientInfo.Version)
		}
	})
	mcpServer := filesystemserver.NewServer(accessFor(store),
		server.WithHooks(hooks),
		server.WithToolCapabilities(true),
		server.WithInstructions(gateInstructions),
		server.WithToolFilter(toolFilter(store, gh, yt)))
	if gh != nil {
		gh.attach(mcpServer)
	}
	if yt != nil {
		yt.attach(mcpServer)
	}
	streamable := server.NewStreamableHTTPServer(mcpServer)

	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key, ok := linkKey(r.URL.Path)
		if !ok {
			http.NotFound(w, r)
			return
		}
		if !store.Known(key) {
			tracker.Reject(key, r)
			http.Error(w, "unknown link", http.StatusNotFound)
			return
		}
		if !prepareRequest(w, r) {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, key))
		sid := r.Header.Get(sessionHeader)
		tracker.Touch(sid, key, r)

		streamable.ServeHTTP(w, r)

		if sid == "" {
			// A new session: the library sets its ID on the response.
			tracker.Touch(w.Header().Get(sessionHeader), key, r)
		} else if r.Method == http.MethodDelete {
			tracker.End(sid)
		}
	})
	return &Gateway{handler: h, srv: mcpServer}
}

// linkKey returns the key of a link path, /mcp/<key> or /github/<key>.
func linkKey(p string) (string, bool) {
	for _, prefix := range []string{MCPPathPrefix, GitHubPathPrefix} {
		if strings.HasPrefix(p, prefix) {
			k := strings.TrimPrefix(p, prefix)
			return k, clients.ValidKey(k)
		}
	}
	return "", false
}

// accessFor decides the file access of each tool call from the gate. The
// folders are opened again on every call, so a switch turned in the
// settings page, or a folder that disappears, applies to the very next
// call. Every path is checked against the folders that are turned on.
func accessFor(store *clients.Store) filesystemserver.AccessFunc {
	return func(ctx context.Context) (filesystemserver.Access, error) {
		key := ClientKeyFromContext(ctx)
		if key == "" || !store.Known(key) {
			return filesystemserver.Access{}, errors.New("access denied: unknown link")
		}
		g := store.Gate()
		if !g.FilesOn() {
			return filesystemserver.Access{}, errors.New("access denied: files and folders are turned off in DataGate's settings")
		}
		folders := g.OnFolders()
		if len(folders) == 0 {
			return filesystemserver.Access{}, errors.New("access denied: no folder is turned on in DataGate's settings")
		}
		// A folder that is missing right now (an unplugged drive) is left
		// out; the others still work.
		var available []string
		for _, f := range folders {
			if info, err := os.Stat(f); err == nil && info.IsDir() {
				available = append(available, f)
			}
		}
		h, err := handler.NewFilesystemHandler(available)
		if err != nil || len(available) == 0 {
			if len(folders) == 1 {
				return filesystemserver.Access{}, errors.New("access denied: the folder that is turned on is not available")
			}
			return filesystemserver.Access{}, errors.New("access denied: none of the folders that are turned on is available")
		}
		return filesystemserver.Access{Handler: h, ReadOnly: g.Files != clients.ReadWrite}, nil
	}
}

// toolFilter leaves out of the tool list what the switches turn off: all
// file tools when files are off, the file tools that change things when
// files are read-only, and the same for GitHub and YouTrack. Calls are
// checked again by accessFor, GitHub.callFor and YouTrack.callFor, so this
// only keeps the list honest.
func toolFilter(store *clients.Store, gh *GitHub, yt *YouTrack) server.ToolFilterFunc {
	return func(ctx context.Context, tools []mcp.Tool) []mcp.Tool {
		g := store.Gate()
		var ghRead map[string]bool
		if gh != nil {
			ghRead = gh.readOnlyNames()
		}
		out := make([]mcp.Tool, 0, len(tools))
		for _, t := range tools {
			if strings.HasPrefix(t.Name, YouTrackToolPrefix) {
				if yt == nil || !yt.visible(g, t.Name) {
					continue
				}
			} else if name, ok := strings.CutPrefix(t.Name, GitHubToolPrefix); ok {
				if !g.GitHubOn() {
					continue
				}
				if g.GitHub != clients.ReadWrite && ghRead != nil && !ghRead[name] {
					continue
				}
			} else {
				if !g.FilesOn() {
					continue
				}
				if g.Files != clients.ReadWrite && filesystemserver.WriteTools[t.Name] {
					continue
				}
			}
			out = append(out, t)
		}
		return out
	}
}

// gateInstructions is sent to apps when they connect (some apps, like
// Gemini, expect it).
const gateInstructions = "DataGate connects you to the user's own data: chosen folders on the user's Windows computer, the user's GitHub account and repositories, and the user's YouTrack issue tracker. " +
	"Use it when the user asks about their files, folders, documents, code, projects, GitHub repositories, or YouTrack issues, tasks, bugs, boards and sprints. It does not search the web, email or cloud drives. " +
	"Files: only the folders the user turned on in DataGate can be reached. Always call list_allowed_directories first, then use full Windows paths inside those folders (like C:\\Projects\\app\\main.go). " +
	"Use search_files to find files by name and search_within_files to find text inside files. Paths outside those folders are refused, so don't guess other drives or folders. " +
	"GitHub: tools whose names start with github_ act on GitHub as the user. Call github_get_me to learn the user's GitHub login, and github_search_repositories with user:<login> to list their repositories. " +
	"YouTrack: tools whose names start with youtrack_ act in YouTrack as the user. Call youtrack_get_me first, then youtrack_search_issues with YouTrack query words (like 'Assignee: me #Unresolved'). " +
	"Set fields and links with youtrack_apply_command, using YouTrack command-box words. " +
	"The user can make files, GitHub or YouTrack read-only, or turn any of them off, in DataGate's settings. A tool that is missing is turned off. If a change is refused as read-only, tell the user and don't try another way."

// prepareRequest answers what the MCP library does not handle the way some
// apps expect, and smooths small differences. It returns false when it has
// answered the request itself.
//
//   - HEAD: some apps (Gemini) check the address with HEAD before they
//     connect. The library answers 404 to HEAD, which they take as a broken
//     server, so HEAD gets 200 with no body.
//   - GET without "Accept: text/event-stream": the library would open an
//     event stream that never ends. The MCP rules let a server answer 405.
//   - POST with "application/json; charset=utf-8": the library takes only
//     the exact "application/json" and answers 400 otherwise.
func prepareRequest(w http.ResponseWriter, r *http.Request) bool {
	switch r.Method {
	case http.MethodHead:
		w.Header().Set("Allow", "GET, POST, DELETE, HEAD")
		w.WriteHeader(http.StatusOK)
		return false
	case http.MethodGet:
		if !acceptsEventStream(r.Header.Values("Accept")) {
			w.Header().Set("Allow", "GET, POST, DELETE, HEAD")
			http.Error(w, "GET opens an event stream: send Accept: text/event-stream, or use POST", http.StatusMethodNotAllowed)
			return false
		}
	case http.MethodPost:
		if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err == nil && mt == "application/json" {
			r.Header.Set("Content-Type", "application/json")
		}
	}
	return true
}

func acceptsEventStream(values []string) bool {
	for _, v := range values {
		for _, part := range strings.Split(v, ",") {
			if mt, _, err := mime.ParseMediaType(strings.TrimSpace(part)); err == nil && mt == "text/event-stream" {
				return true
			}
		}
	}
	return false
}

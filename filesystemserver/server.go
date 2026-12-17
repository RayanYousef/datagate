package filesystemserver

import (
	"context"
	"errors"

	"github.com/RayanYousef/datagate/filesystemserver/handler"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

var Version = "dev"

// Access is what one request may do: the folders of its handler, and
// whether it may change files.
type Access struct {
	Handler  *handler.FilesystemHandler
	ReadOnly bool
}

// AccessFunc decides the access for a request from its context. It returns
// an error to refuse every file tool (for example, no folder is assigned).
type AccessFunc func(ctx context.Context) (Access, error)

// WriteTools are the file tools that change something. They are refused,
// and left out of the tool list, when access is read-only.
var WriteTools = map[string]bool{
	"write_file": true, "create_directory": true, "copy_file": true,
	"move_file": true, "delete_file": true, "modify_file": true,
	"download_file": true, "write_binary_file": true,
}

// ErrReadOnly is the message for a write tool called with read-only access.
var ErrReadOnly = errors.New("access denied: files are read-only; the owner can allow changes in DataGate's settings")

// NewFilesystemServer serves fixed folders with full access (stdio mode,
// as in the upstream server).
func NewFilesystemServer(allowedDirs []string) (*server.MCPServer, error) {
	h, err := handler.NewFilesystemHandler(allowedDirs)
	if err != nil {
		return nil, err
	}
	return NewServer(func(context.Context) (Access, error) {
		return Access{Handler: h}, nil
	}), nil
}

type toolMethod func(*handler.FilesystemHandler, context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error)

// NewServer registers the file tools. Each call asks access for the folder
// and mode to use, so a change to a client's settings applies to its next
// call. Write tools are refused when access is read-only.
func NewServer(access AccessFunc, opts ...server.ServerOption) *server.MCPServer {
	read := func(m toolMethod) server.ToolHandlerFunc { return toolHandler(access, m, false) }
	write := func(m toolMethod) server.ToolHandlerFunc { return toolHandler(access, m, true) }

	opts = append([]server.ServerOption{server.WithResourceCapabilities(true, true)}, opts...)
	s := server.NewMCPServer(
		"DataGate: your PC files and GitHub",
		Version,
		opts...,
	)

	// Register resource handlers
	s.AddResource(mcp.NewResource(
		"file://",
		"File System",
		mcp.WithResourceDescription("Files in the folders on the user's computer that the user turned on in DataGate"),
	), func(ctx context.Context, req mcp.ReadResourceRequest) ([]mcp.ResourceContents, error) {
		a, err := access(ctx)
		if err != nil {
			return nil, err
		}
		return a.Handler.HandleReadResource(ctx, req)
	})

	// Register tool handlers
	s.AddTool(mcp.NewTool(
		"read_file",
		mcp.WithDescription("Read one file on the user's computer. Works only inside the folders the user turned on (see list_allowed_directories)."),
		mcp.WithString("path",
			mcp.Description("Path to the file to read"),
			mcp.Required(),
		),
	), read((*handler.FilesystemHandler).HandleReadFile))

	s.AddTool(mcp.NewTool(
		"write_file",
		mcp.WithDescription("Create a file, or replace a file's whole content, on the user's computer, inside the folders the user turned on. Refused when files are read-only."),
		mcp.WithString("path",
			mcp.Description("Path where to write the file"),
			mcp.Required(),
		),
		mcp.WithString("content",
			mcp.Description("Content to write to the file"),
			mcp.Required(),
		),
	), write((*handler.FilesystemHandler).HandleWriteFile))

	s.AddTool(mcp.NewTool(
		"download_file",
		mcp.WithDescription("Download a file (like an image) from a public http or https address and save it on the user's computer, inside the folders the user turned on. Up to 50 MB. Addresses on the user's own network are refused. Refused when files are read-only."),
		mcp.WithString("url",
			mcp.Description("The http:// or https:// address of the file"),
			mcp.Required(),
		),
		mcp.WithString("path",
			mcp.Description("Where to save it, a full path inside a turned-on folder, including the file name"),
			mcp.Required(),
		),
	), write((*handler.FilesystemHandler).HandleDownloadFile))

	s.AddTool(mcp.NewTool(
		"write_binary_file",
		mcp.WithDescription("Save a binary file (like an image you made) on the user's computer, inside the folders the user turned on, from base64 content. A data URL (data:image/png;base64,...) works too. Up to 50 MB. Refused when files are read-only. For text, use write_file."),
		mcp.WithString("path",
			mcp.Description("Where to save it, a full path inside a turned-on folder, including the file name"),
			mcp.Required(),
		),
		mcp.WithString("content_base64",
			mcp.Description("The file's bytes, base64-encoded"),
			mcp.Required(),
		),
	), write((*handler.FilesystemHandler).HandleWriteBinaryFile))

	s.AddTool(mcp.NewTool(
		"list_directory",
		mcp.WithDescription("List the files and folders inside one folder on the user's computer. Start from a folder that list_allowed_directories returns."),
		mcp.WithString("path",
			mcp.Description("Path of the directory to list"),
			mcp.Required(),
		),
	), read((*handler.FilesystemHandler).HandleListDirectory))

	s.AddTool(mcp.NewTool(
		"create_directory",
		mcp.WithDescription("Create a folder on the user's computer, inside the folders the user turned on. Refused when files are read-only."),
		mcp.WithString("path",
			mcp.Description("Path of the directory to create"),
			mcp.Required(),
		),
	), write((*handler.FilesystemHandler).HandleCreateDirectory))

	s.AddTool(mcp.NewTool(
		"copy_file",
		mcp.WithDescription("Copy a file or folder on the user's computer, within the folders the user turned on. Refused when files are read-only."),
		mcp.WithString("source",
			mcp.Description("Source path of the file or directory"),
			mcp.Required(),
		),
		mcp.WithString("destination",
			mcp.Description("Destination path"),
			mcp.Required(),
		),
	), write((*handler.FilesystemHandler).HandleCopyFile))

	s.AddTool(mcp.NewTool(
		"move_file",
		mcp.WithDescription("Move or rename a file or folder on the user's computer, within the folders the user turned on. Refused when files are read-only."),
		mcp.WithString("source",
			mcp.Description("Source path of the file or directory"),
			mcp.Required(),
		),
		mcp.WithString("destination",
			mcp.Description("Destination path"),
			mcp.Required(),
		),
	), write((*handler.FilesystemHandler).HandleMoveFile))

	s.AddTool(mcp.NewTool(
		"search_files",
		mcp.WithDescription("Find files and folders by name under a folder on the user's computer. To find text inside files, use search_within_files."),
		mcp.WithString("path",
			mcp.Description("Starting path for the search"),
			mcp.Required(),
		),
		mcp.WithString("pattern",
			mcp.Description("Search pattern to match against file names"),
			mcp.Required(),
		),
	), read((*handler.FilesystemHandler).HandleSearchFiles))

	s.AddTool(mcp.NewTool(
		"get_file_info",
		mcp.WithDescription("Get the size, dates and type of a file or folder on the user's computer."),
		mcp.WithString("path",
			mcp.Description("Path to the file or directory"),
			mcp.Required(),
		),
	), read((*handler.FilesystemHandler).HandleGetFileInfo))

	s.AddTool(mcp.NewTool(
		"list_allowed_directories",
		mcp.WithDescription("Call this first. Lists the folders on the user's computer that the user turned on in DataGate; every file tool works only inside these folders."),
	), read((*handler.FilesystemHandler).HandleListAllowedDirectories))

	s.AddTool(mcp.NewTool(
		"read_multiple_files",
		mcp.WithDescription("Read several files on the user's computer at once, inside the folders the user turned on."),
		mcp.WithArray("paths",
			mcp.Description("List of file paths to read"),
			mcp.Required(),
			mcp.Items(map[string]any{"type": "string"}),
		),
	), read((*handler.FilesystemHandler).HandleReadMultipleFiles))

	s.AddTool(mcp.NewTool(
		"tree",
		mcp.WithDescription("Show the folder structure under a folder on the user's computer, as JSON."),
		mcp.WithString("path",
			mcp.Description("Path of the directory to traverse"),
			mcp.Required(),
		),
		mcp.WithNumber("depth",
			mcp.Description("Maximum depth to traverse (default: 3)"),
		),
		mcp.WithBoolean("follow_symlinks",
			mcp.Description("Whether to follow symbolic links (default: false)"),
		),
	), read((*handler.FilesystemHandler).HandleTree))

	s.AddTool(mcp.NewTool(
		"delete_file",
		mcp.WithDescription("Delete a file or folder on the user's computer, inside the folders the user turned on. Refused when files are read-only. Ask the user before deleting."),
		mcp.WithString("path",
			mcp.Description("Path to the file or directory to delete"),
			mcp.Required(),
		),
		mcp.WithBoolean("recursive",
			mcp.Description("Whether to recursively delete directories (default: false)"),
		),
	), write((*handler.FilesystemHandler).HandleDeleteFile))

	s.AddTool(mcp.NewTool(
		"modify_file",
		mcp.WithDescription("Edit a file on the user's computer by finding and replacing text (plain text or a regular expression). Refused when files are read-only."),
		mcp.WithString("path",
			mcp.Description("Path to the file to modify"),
			mcp.Required(),
		),
		mcp.WithString("find",
			mcp.Description("Text to search for (exact match or regex pattern)"),
			mcp.Required(),
		),
		mcp.WithString("replace",
			mcp.Description("Text to replace with"),
			mcp.Required(),
		),
		mcp.WithBoolean("all_occurrences",
			mcp.Description("Replace all occurrences of the matching text (default: true)"),
		),
		mcp.WithBoolean("regex",
			mcp.Description("Treat the find pattern as a regular expression (default: false)"),
		),
	), write((*handler.FilesystemHandler).HandleModifyFile))

	s.AddTool(mcp.NewTool(
		"search_within_files",
		mcp.WithDescription("Find text inside the files under a folder on the user's computer, and get the file paths and line numbers. Binary files are skipped. To find files by name, use search_files."),
		mcp.WithString("path",
			mcp.Description("Starting path for the search (must be a directory)"),
			mcp.Required(),
		),
		mcp.WithString("substring",
			mcp.Description("Text to search for within file contents"),
			mcp.Required(),
		),
		mcp.WithNumber("depth",
			mcp.Description("Maximum directory depth to search (default: unlimited)"),
		),
		mcp.WithNumber("max_results",
			mcp.Description("Maximum number of results to return (default: 1000)"),
		),
	), read((*handler.FilesystemHandler).HandleSearchWithinFiles))

	return s
}

func toolHandler(access AccessFunc, m toolMethod, writes bool) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		a, err := access(ctx)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if writes && a.ReadOnly {
			return mcp.NewToolResultError(ErrReadOnly.Error()), nil
		}
		return m(a.Handler, ctx, req)
	}
}

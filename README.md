# DataGate

DataGate gives your AI apps (Claude, Claude Duet, Gemini, ChatGPT…) one secret link to
the folders you turn on, your GitHub account and your YouTrack, with on/off switches in
a settings page on your own computer.

It is an MCP server. It runs on your Windows PC, and a tunnel (ngrok or Tailscale Funnel)
gives it a public https address, so apps that run in the cloud can reach it.

- **Folders**: read or read and write, only the folders you turn on.
- **GitHub**: GitHub's own MCP server, through the same link.
- **YouTrack**: issues, comments, boards, sprints and time, through YouTrack's REST API.
  Works with YouTrack Cloud and Server, **including versions older than 2025.3** that
  have no built-in AI connector.
- Each part has its own switch: **off**, **Read only** or **Read and write**. A switch
  that is off is enforced by the server, not only hidden.
- Tokens stay on your PC, encrypted for your Windows user.

> **Fork of [mcp-filesystem-server](https://github.com/mark3labs/mcp-filesystem-server)
> by Mark III Labs** (MIT License). DataGate adds the HTTP mode, the settings page,
> GitHub and YouTrack. Stdio mode works as upstream.

## Quick start (Windows)

You need [Go 1.23+](https://go.dev/dl/) and, for cloud apps, a free
[ngrok](https://ngrok.com) account. The full step-by-step guide, written so an AI agent
can follow it too, is in [setup-guide](setup-guide/README.md).

```powershell
git clone https://github.com/RayanYousef/datagate C:\apps\datagate
cd C:\apps\datagate
go build -o DataGate.exe .
powershell -ExecutionPolicy Bypass -File .\get-github-server.ps1   # only for GitHub tools
ngrok config add-authtoken <your-ngrok-authtoken>
Set-Content -Encoding ascii ngrok-domain.txt "<your-domain>.ngrok-free.dev"
.\start.cmd
```

`start.cmd` starts DataGate and the ngrok tunnel in the background and opens the
settings page. There: add folders, turn the switches on, save a GitHub or YouTrack token,
and copy **your link**. Add that link in Claude as a custom connector
(**Customize** > **Connectors** > **Add custom connector**). `stop.cmd` stops everything.

Read [the security rules](setup-guide/05-security-and-troubleshooting.md) first: anyone
with your link can use what you turned on.

## One link, with switches

```bash
go build -o DataGate.exe .
./DataGate.exe serve
```

| Address | What |
|---|---|
| `http://127.0.0.1:8091/` | Settings page. Listens on loopback only; any other address is refused. |
| `http://127.0.0.1:8090/mcp/<key>` | The link: file tools, GitHub tools and YouTrack tools together (streamable HTTP). |

Flags: `-addr` (MCP endpoint), `-settings-addr` (settings page, loopback only),
`-config` (default: `sessions.json` next to the program), `-public-url` (the public
https address, so the settings page shows the link as apps will use it).
`-youtrack-file` (default: `youtrack.dat` next to the settings file) keeps the YouTrack address and token.

`DataGate.exe settings` opens the settings page of the running server in its own
window (an Edge or Chrome app window, with no tabs or address bar; the default browser
if neither is installed). It shows a message if the server is not running.

**The link**

- There is one link, shown at the top of the settings page with **Copy**. Add that one
  address in every AI app. Anyone who has it gets in, so keep it private.
- **Make a new link** replaces it at once: every app using the old link, or signed in
  with it, is cut off and has to be given the new one.
- The GitHub tools come through the same link, named with a `github_` prefix
  (`github_get_file_contents`, `github_create_pull_request`, …).

**The switches**

- **Read & write files and folders**: on or off, and **Read only** or **Read and write**.
  Read only refuses `write_file`, `modify_file`, `create_directory`, `copy_file`,
  `move_file` and `delete_file`.
- **Access GitHub**: on or off, and **Read only** or **Read and write**. Read only allows
  only the tools GitHub's own server lists as read-only.
- **Folders**: a tile for each folder; click it to turn it on (colored) or off (gray).
  **+ Add folder** opens the Windows folder picker; **✕** removes a folder from the list
  (the folder itself is not touched). Up to 50 folders. Paths inside a folder that is on
  work; everything else is refused.
- A switch that is off is enforced by the server, not only hidden: the tools behind it
  are left out of the app's tool list and refused if called anyway. Apps are told when
  the tool list changes. Every change applies to the next request.
- A folder that is missing later (an unplugged drive) is skipped until it is back.

**Moving from per-key settings**

Older versions gave each AI app its own key, folders and access. On first start, DataGate
keeps those keys working as **older links** and builds the switches from them: every
folder any key had is listed and turned on, files are Read and write if any key had that,
and GitHub gets the widest access any key had. The oldest key becomes the link. When every
app uses the link, press **Turn off older links**. Hand-edited switches in `sessions.json`
are checked when read: an unknown mode counts as off and a bad path is dropped.

**How access works**

- Every request is checked by the key in its URL, not by the MCP session ID. A session ID
  changes on reconnect and is not a secret, so it grants nothing.
- An unknown key gets HTTP 404 ("unknown link").
- Settings are read on every tool call. Hand edits to `sessions.json` are picked up
  within a second.

**Path checks** (`internal/sandbox`)

- Every path is resolved to the real path the OS would open. Symlinks, Windows junctions
  and other reparse points are followed (on Windows with `GetFinalPathNameByHandle`).
  The result must be inside the real path of a folder that is on, and the server then
  uses that resolved path.
- Relative paths start at the first folder that is on. `..` that leaves the folder,
  broken links, Windows device paths (`\\.\`, `\\?\`), device names (`CON`, `NUL`),
  drive-relative (`C:foo`) and rooted (`\foo`) paths, and `:` streams are refused.
- On Windows, comparisons ignore letter case.
- Folder copies skip symlinks and junctions inside the source.
- Known limits: hard links cannot be detected, and a link created between the
  check and the file operation is not seen.

**Why the path checks were rewritten.** Upstream used `filepath.EvalSymlinks`. Since
Go 1.23 that function fails on Windows junctions, and upstream then treated the
path as a new file and checked only its parent folder. As a result, a junction
inside an allowed folder could read files outside it.

`sessions.json` holds the link's key, which works like a password. It is git-ignored,
like `oauth.json`, `github-token.dat`, `youtrack.dat`, `ngrok-domain.txt` and `logs\`.

**GitHub**

Save a fine-grained GitHub token in the settings page (under **GitHub token**). It is kept
encrypted for your Windows user in `github-token.dat` and never shown again or sent to
apps. GitHub's own server, `github-mcp-server.exe`, must sit next to `DataGate.exe`.

**YouTrack**

Save your YouTrack address and a permanent token in the settings page (under
**YouTrack address and token**). DataGate checks them with YouTrack first, then keeps
them encrypted for your Windows user in `youtrack.dat`. The YouTrack tools come through
the same link, named with a `youtrack_` prefix: `youtrack_search_issues`,
`youtrack_get_issue`, `youtrack_list_boards`, … and, with **Read and write**,
`youtrack_create_issue`, `youtrack_apply_command`, `youtrack_add_comment`,
`youtrack_add_to_sprint`, `youtrack_log_work`. They call YouTrack's REST API directly
(no extra program). Details and the full tool list: [setup-guide/06-youtrack.md](setup-guide/06-youtrack.md).

### Signing in with OAuth (Gemini app)

Some apps, like the Gemini app's custom connected apps, will not take an address with a
key in it; they sign in with OAuth instead. For them there is a key-less address:

| Address | What |
|---|---|
| `https://<public-host>/mcp` | Files, GitHub and YouTrack, for an app that signed in. (`/github` works too and is the same.) |
| `/.well-known/oauth-protected-resource[/mcp\|/github]` | Protected resource metadata (RFC 9728). |
| `/.well-known/oauth-authorization-server` (also `/.well-known/openid-configuration`) | Authorization server metadata (RFC 8414). |
| `/oauth/register` | Dynamic client registration (RFC 7591). |
| `/oauth/authorize` | The Allow page. |
| `/oauth/token` | Tokens: `authorization_code` with PKCE (S256 only) and `refresh_token`. |
| `/oauth/revoke` | Token revocation (RFC 7009). |

`<public-host>` is whichever public address reaches the server: the ngrok domain or the
Tailscale Funnel `ts.net` name. The issuer and every address in the metadata are built
from the host the request came in on, so both work at the same time. Only `localhost`
and `127.0.0.1` get `http://`; every other host is taken to be an https tunnel.

**Adding DataGate to Gemini**

1. In Gemini, add a custom MCP server with the address `https://<public-host>/mcp`.
   Leave Client ID and Client Secret empty: Gemini registers itself.
2. A page titled "Allow Gemini to use DataGate?" opens. Paste your DataGate link from the
   settings page and press **Allow**. The switches then apply to Gemini too.

If the app asks for a Client ID and Client secret (the Gemini app says "Account linking is
required" when it wants them):

1. In the app, press **Copy redirect URI**.
2. In the settings page, under "Make a client ID and secret", paste that redirect URI and
   press **Make client ID and secret**. The secret is shown only once; it is stored as a hash.
3. In the app, paste the client ID and secret in its additional settings, with the address
   above, and connect. The Allow page then asks for your link, as above.

Apps with a secret may sign in without PKCE (or with `plain` PKCE); apps without a secret
must use PKCE with S256.

Every request to the OAuth addresses, and every refused request to the key-less `/mcp` and
`/github`, is written to the server log (`logs\server.log` when started with `start.cmd`):
method, address, status, client ID, redirect host, grant type, whether PKCE was used, the
app's user agent, and what happened. Requests that carry a valid token are logged too: the
link's label, the MCP method (like `initialize` or `tools/list`), the request's content type
and MCP protocol version, the answer's status and, for an error, its reason. Keys, codes,
tokens, secrets, session IDs and `state` are never logged.

Some apps check the address with `HEAD` before they connect, and some send
`application/json; charset=utf-8`; both are accepted. A `GET` without
`Accept: text/event-stream` is answered 405, as the MCP rules allow.

The settings page lists apps that signed in, which link each one uses, and a **Revoke**
button. **Make a new link** also cuts every signed-in app off at once.

**How it is kept safe**

- Nobody can approve without the link. After 10 wrong links in 10 minutes the Allow page
  refuses all links until the 10 minutes pass.
- Apps that register themselves may only be sent back to Google's Gemini redirect hosts
  (`oauth-redirect*.googleusercontent.com`), `claude.ai`, `claude.com`, `chatgpt.com`,
  or `http://localhost` / `http://127.0.0.1`. Add more with
  `-oauth-redirect-hosts host1,host2`.
  An app made by hand on the settings page may use any https redirect address typed there.
- Access tokens last 1 hour. Refresh tokens last 90 days from their last use; as Google
  asks for Gemini, a refresh returns the same refresh token instead of a new one.
- Tokens, client secrets and the link's key are stored only as SHA-256 hashes, in
  `oauth.json` next to `sessions.json` (git-ignored). A token is checked against its link
  on every request, so a new link or a switch turned off applies at once.
- The Allow page has no `form-action` rule in its Content-Security-Policy, and it sends
  the browser back with a short page instead of a redirect. Both are there because
  Gemini's redirect address is a Google relay that redirects again, which a
  `form-action` rule or a redirect after the form post can break.

## Upstream: the file tools and stdio mode

The rest of this page comes from upstream mcp-filesystem-server and describes the file
tools and stdio mode. In stdio mode DataGate works the same way (`DataGate.exe <folder>`).

## Components

### Resources

- **file://**
  - Name: File System
  - Description: Access to files and directories on the local file system

### Tools

#### File Operations

- **read_file**
  - Read the complete contents of a file from the file system
  - Parameters: `path` (required): Path to the file to read

- **read_multiple_files**
  - Read the contents of multiple files in a single operation
  - Parameters: `paths` (required): List of file paths to read

- **write_file**
  - Create a new file or overwrite an existing file with new content
  - Parameters: `path` (required): Path where to write the file, `content` (required): Content to write to the file

- **copy_file**
  - Copy files and directories
  - Parameters: `source` (required): Source path of the file or directory, `destination` (required): Destination path

- **move_file**
  - Move or rename files and directories
  - Parameters: `source` (required): Source path of the file or directory, `destination` (required): Destination path

- **delete_file**
  - Delete a file or directory from the file system
  - Parameters: `path` (required): Path to the file or directory to delete, `recursive` (optional): Whether to recursively delete directories (default: false)

- **modify_file**
  - Update file by finding and replacing text using string matching or regex
  - Parameters: `path` (required): Path to the file to modify, `find` (required): Text to search for, `replace` (required): Text to replace with, `all_occurrences` (optional): Replace all occurrences (default: true), `regex` (optional): Treat find pattern as regex (default: false)

#### Directory Operations

- **list_directory**
  - Get a detailed listing of all files and directories in a specified path
  - Parameters: `path` (required): Path of the directory to list

- **create_directory**
  - Create a new directory or ensure a directory exists
  - Parameters: `path` (required): Path of the directory to create

- **tree**
  - Returns a hierarchical JSON representation of a directory structure
  - Parameters: `path` (required): Path of the directory to traverse, `depth` (optional): Maximum depth to traverse (default: 3), `follow_symlinks` (optional): Whether to follow symbolic links (default: false)

#### Search and Information

- **search_files**
  - Recursively search for files and directories matching a pattern
  - Parameters: `path` (required): Starting path for the search, `pattern` (required): Search pattern to match against file names

- **search_within_files**
  - Search for text within file contents across directory trees
  - Parameters: `path` (required): Starting directory for the search, `substring` (required): Text to search for within file contents, `depth` (optional): Maximum directory depth to search, `max_results` (optional): Maximum number of results to return (default: 1000)

- **get_file_info**
  - Retrieve detailed metadata about a file or directory
  - Parameters: `path` (required): Path to the file or directory

- **list_allowed_directories**
  - Returns the list of directories that this server is allowed to access
  - Parameters: None

## Features

- Secure access to specified directories
- Path validation to prevent directory traversal attacks
- Symlink resolution with security checks
- MIME type detection
- Support for text, binary, and image files
- Size limits for inline content and base64 encoding

## Getting Started

### Installation

#### Using Go Install

```bash
go install github.com/mark3labs/mcp-filesystem-server@latest
```

### Usage

#### As a standalone server

Start the MCP server with allowed directories:

```bash
mcp-filesystem-server /path/to/allowed/directory [/another/allowed/directory ...]
```

#### As a library in your Go project

```go
package main

import (
	"log"
	"os"

	"github.com/mark3labs/mcp-filesystem-server/filesystemserver"
)

func main() {
	// Create a new filesystem server with allowed directories
	allowedDirs := []string{"/path/to/allowed/directory", "/another/allowed/directory"}
	fs, err := filesystemserver.NewFilesystemServer(allowedDirs)
	if err != nil {
		log.Fatalf("Failed to create server: %v", err)
	}

	// Serve requests
	if err := fs.Serve(); err != nil {
		log.Fatalf("Server error: %v", err)
	}
}
```

### Usage with Model Context Protocol

To integrate this server with apps that support MCP:

```json
{
  "mcpServers": {
    "filesystem": {
      "command": "mcp-filesystem-server",
      "args": ["/path/to/allowed/directory", "/another/allowed/directory"]
    }
  }
}
```

### Docker

#### Running with Docker

You can run the Filesystem MCP server using Docker:

```bash
docker run -i --rm ghcr.io/mark3labs/mcp-filesystem-server:latest /path/to/allowed/directory
```

#### Docker Configuration with MCP

To integrate the Docker image with apps that support MCP:

```json
{
  "mcpServers": {
    "filesystem": {
      "command": "docker",
      "args": [
        "run",
        "-i",
        "--rm",
        "ghcr.io/mark3labs/mcp-filesystem-server:latest",
        "/path/to/allowed/directory"
      ]
    }
  }
}
```

If you need changes made inside the container to reflect on the host filesystem, you can mount a volume. This allows the container to access and modify files on the host system. Here's an example:

```json
{
  "mcpServers": {
    "filesystem": {
      "command": "docker",
      "args": [
        "run",
        "-i",
        "--rm",
        "--volume=/allowed/directory/in/host:/allowed/directory/in/container",
        "ghcr.io/mark3labs/mcp-filesystem-server:latest",
        "/allowed/directory/in/container"
      ]
    }
  }
}
```

## License

See the [LICENSE](LICENSE) file for details.

# 2. The filesystem MCP server (based on mark3labs)

Original project: https://github.com/mark3labs/mcp-filesystem-server
(Go, MIT License, by mark3labs). It gives an AI app these tools, limited to the
folders you list: `read_file`, `read_multiple_files`, `write_file`,
`copy_file`, `move_file`, `delete_file`, `modify_file`, `list_directory`,
`create_directory`, `tree`, `search_files`, `search_within_files`,
`get_file_info`, `list_allowed_directories`. Any path outside the listed
folders is refused.

Important facts about the original:

- It takes **no flags**. The only arguments are the allowed folders.
- It talks **stdio only**. That is enough for Claude Desktop and Claude Code on
  the same computer. For Claude on the web, phone or Claude Duet you need an HTTP
  layer on top (Route A or Route B below) plus a tunnel (`03-tunnel-ngrok.md`).
- It has **no read-only mode**. Write tools are always offered. (Route A adds
  a read-only switch; Route B can get read-only through Docker, see 2.4.)

---

## 2.1 Install Go (needed for every route except Docker)

1. Install Go 1.23 or newer from https://go.dev/dl/ (Windows: the `.msi` installer).
   Or in PowerShell: `winget install GoLang.Go`
2. Close and reopen the terminal, then check:
   ```powershell
   go version
   ```
   Expected: `go version go1.23...` or newer.

## 2.2 Install the original server

```powershell
go install github.com/mark3labs/mcp-filesystem-server@latest
```

The program lands in `%USERPROFILE%\go\bin\mcp-filesystem-server.exe`
(macOS/Linux: `~/go/bin/mcp-filesystem-server`). Check:

```powershell
& "$env:USERPROFILE\go\bin\mcp-filesystem-server.exe"
```

With no folder given it prints a usage line and exits. That means it installed.

Docker instead of Go (any OS):

```bash
docker run -i --rm ghcr.io/mark3labs/mcp-filesystem-server:latest /path/to/allowed/directory
```

---

## 2.3 Local use, no tunnel (Claude Desktop or Claude Code)

### Claude Desktop

1. Open Claude Desktop > **Settings** > **Developer** > **Edit Config**. This opens
   `claude_desktop_config.json` (Windows: `%APPDATA%\Claude\claude_desktop_config.json`;
   macOS: `~/Library/Application Support/Claude/claude_desktop_config.json`).
2. Add the server. In JSON every Windows backslash must be doubled:
   ```json
   {
     "mcpServers": {
       "filesystem": {
         "command": "C:\\Users\\<you>\\go\\bin\\mcp-filesystem-server.exe",
         "args": ["C:\\Projects\\my-app"]
       }
     }
   }
   ```
   If the file already has an `mcpServers` block, add `"filesystem": {...}` inside it
   instead of making a second block.
3. Fully quit Claude Desktop (also from the system tray) and open it again.
4. In a new chat, ask: "List the allowed directories." It should name your folder.

### Claude Code (terminal)

```powershell
claude mcp add filesystem -- "C:\Users\<you>\go\bin\mcp-filesystem-server.exe" "C:\Projects\my-app"
```

Then start `claude` and run `/mcp` to see it connected.

No ngrok, no secret URL, nothing public. Stop here if this is all you need.

---

## 2.4 Cloud use (web, phone, Claude Duet): serve over streamable HTTP

Pick **one** route.

### Route A (recommended on Windows): DataGate

DataGate is a local fork of mark3labs' server. On top of the original it adds:

- `DataGate.exe serve`: streamable HTTP at `http://127.0.0.1:8090/mcp/<YOUR_KEY>`.
  Anyone with the full link gets in; any other key gets HTTP 404.
- A settings page at `http://127.0.0.1:8091` (it refuses any address but the
  computer itself): copy the link, **Make a new link** (cuts off the old one at once),
  add or remove folders (up to 50, with the Windows folder picker), turn files and
  GitHub on or off, and pick **Read only** or **Read and write** for each.
- Stronger path checks than upstream (Windows junctions and symlinks are resolved
  before the check; upstream could be led outside a folder by a junction).
- GitHub tools (`github_...`) through the same link (see `01-github-in-claude.md`, 1.4).
- An OAuth sign-in address (`/mcp`) for apps that will not take a key in the URL (Gemini).
  Claude does not need it; Claude uses the link with the key.

DataGate's source is at https://github.com/RayanYousef/datagate.

**Never share or commit** your own `sessions.json` (holds the link key), `oauth.json`,
`github-token.dat`, `youtrack.dat`, `ngrok-domain.txt` or the `logs` folder.
Each person makes their own; `.gitignore` already leaves them out.

Steps (an agent can do these):

1. Get the source and build:
   ```powershell
   git clone https://github.com/RayanYousef/datagate C:\apps\datagate
   cd C:\apps\datagate
   go build -o DataGate.exe .
   ```
2. Get GitHub's server (only if you want GitHub tools):
   ```powershell
   powershell -NoProfile -ExecutionPolicy Bypass -File .\get-github-server.ps1
   ```
   Expected last line: `Installed github-mcp-server v...`
3. Make a file `ngrok-domain.txt` next to `start.cmd` with one line: **your own** ngrok
   dev domain (`<YOUR_NGROK_DOMAIN>`, like `some-words.ngrok-free.dev`). `start.cmd`
   reads it. (Set up ngrok first: `03-tunnel-ngrok.md`.)
   ```powershell
   Set-Content -Encoding ascii C:\apps\datagate\ngrok-domain.txt "<YOUR_NGROK_DOMAIN>"
   ```
4. Run `start.cmd` (double-click, or `.\start.cmd`). It:
   - stops any old copy of DataGate, GitHub's server and ngrok;
   - looks for a Tailscale address; if Tailscale is not installed it uses the ngrok domain
     (the "Tailscale Funnel did not start" message is then harmless);
   - starts `DataGate.exe serve -public-url https://<public host>` hidden, with logs in `logs\`;
   - starts `ngrok http 8090 --url https://<YOUR_NGROK_DOMAIN>` hidden;
   - opens the settings page.

   If Tailscale is installed but you are not using Funnel, `start.cmd` will put the
   Tailscale (`ts.net`) address into the link, and that link will not work. Either set up
   Funnel (`03-tunnel-ngrok.md`, 3.7), or in your copy of `start.cmd` change the line
   `if defined TSHOST (set "PUBLIC=https://%TSHOST%") else (set "PUBLIC=https://%DOMAIN%")`
   to `set "PUBLIC=https://%DOMAIN%"` so the link always uses your ngrok domain.
5. **[HUMAN]** On the settings page:
   - press **+ Add folder** and pick the folder(s) Claude may reach; make sure each tile is colored (on);
   - set **Read & write files and folders** to **Read only** to begin with;
   - turn **Access GitHub** off unless you set up a token;
   - press **Copy** next to the link at the top. It looks like
     `https://<YOUR_NGROK_DOMAIN>/mcp/<YOUR_KEY>`. This is what you give Claude.
6. Stop everything with `stop.cmd`. Rebuild after a source change with `rebuild.cmd`
   (it stops, builds, fetches GitHub's server if missing, and starts again).

Changes on the settings page apply to the next request; no restart is needed.

### Route B (any OS, public code only): original server + supergateway

`supergateway` (https://github.com/supercorp-ai/supergateway, open source) runs a
stdio MCP server and offers it as streamable HTTP. Needs Node.js LTS
(https://nodejs.org, or `winget install OpenJS.NodeJS.LTS`).

1. Make a secret (see `03-tunnel-ngrok.md`, step 3.4) and keep it as `<YOUR_SECRET>`.
2. Start the bridge (one line in PowerShell):
   ```powershell
   npx -y supergateway --stdio "$env:USERPROFILE\go\bin\mcp-filesystem-server.exe C:\Projects\my-app" --outputTransport streamableHttp --stateful --port 8090 --host 127.0.0.1 --streamableHttpPath "/<YOUR_SECRET>/mcp"
   ```
   - `--host 127.0.0.1` keeps it off your local network; only the tunnel reaches it.
     If your supergateway version does not know `--host`, remove that flag and make
     sure your firewall blocks port 8090 from outside.
   - `--streamableHttpPath "/<YOUR_SECRET>/mcp"` puts the secret in the path, so the
     address is useless without it.
   - Folder paths with spaces: put the folder in single quotes inside the double quotes,
     like `"...mcp-filesystem-server.exe 'C:\My Projects\app'"`.
   - If `--stateful` causes errors with your Claude client, try without it.
3. Your local address is `http://127.0.0.1:8090/<YOUR_SECRET>/mcp`.
   Your Claude address (after the tunnel) is `https://<YOUR_NGROK_DOMAIN>/<YOUR_SECRET>/mcp`.
4. Read-only with Route B: run the server in Docker with a read-only mount, and give
   that command to supergateway instead:
   ```powershell
   npx -y supergateway --stdio "docker run -i --rm --volume=C:\Projects\my-app:/data:ro ghcr.io/mark3labs/mcp-filesystem-server:latest /data" --outputTransport streamableHttp --stateful --port 8090 --host 127.0.0.1 --streamableHttpPath "/<YOUR_SECRET>/mcp"
   ```
   Claude will then see paths as `/data/...`, and every write fails.

supergateway also has `--apiKey` (clients must send `Authorization: Bearer <key>` or
`X-API-Key`). Use it only if your Claude account shows the **Request headers**
section when adding a custom connector (limited beta). The secret path works everywhere.

---

## 2.5 Check the server answers locally (before any tunnel)

Save this as `init.json` in any folder:

```json
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"setup-test","version":"1.0"}}}
```

Then, from the same folder (Windows has `curl.exe` built in):

```powershell
# Route A
curl.exe -s -X POST "http://127.0.0.1:8090/mcp/<YOUR_KEY>" -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" --data "@init.json"
# Route B
curl.exe -s -X POST "http://127.0.0.1:8090/<YOUR_SECRET>/mcp" -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" --data "@init.json"
```

Expected: a JSON (or `data: {...}` event) answer that contains `"serverInfo"`.

- `404` / "unknown link" on Route A: the key is wrong; copy the link again from the settings page.
- `Could not connect`: the server is not running (Route A: run `start.cmd`, check `logs\server.log`).

A friendlier check: `npx @modelcontextprotocol/inspector`, then in its page choose
transport **Streamable HTTP**, paste the local address, press **Connect**, open **Tools**
and run `list_allowed_directories`.

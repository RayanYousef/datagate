# 5. Security rules, stopping, and troubleshooting

## 5.1 Security rules (read before turning anything on)

1. **Share only chosen folders.** Never give a whole drive or your user folder
   (`C:\`, `C:\Users\<you>`). Pick project folders. Anything in an allowed folder
   can be read, and with write access changed or deleted.
2. **The URL is a password.** Anyone who has the full secret URL can use the tools.
   Do not post it in chats, documents, screenshots, git commits or issue trackers.
   If it leaks: Route A press **Make a new link** (old link stops at once);
   Route B make a new secret and restart supergateway; then update the connector.
3. **Start read-only.** Route A: set files (and GitHub) to **Read only** on the settings
   page. Route B: use the Docker `:ro` mount (`02-filesystem-server.md`, 2.4). Turn on
   write access only when you need it, and turn it off again after.
4. **Keep local ports local.** DataGate listens on `127.0.0.1` by default; its settings
   page refuses any non-local address. For supergateway use `--host 127.0.0.1`. Only the
   tunnel should be able to reach the port.
5. **Keep secret files out of git and out of shared copies.** For DataGate these are
   `sessions.json` (link key), `oauth.json` (sign-ins), `github-token.dat` (GitHub token,
   encrypted for your Windows user), `youtrack.dat` (YouTrack address and token, encrypted the same way),
   `ngrok-domain.txt` and `logs\`. Its `.gitignore` already lists them.
   The ngrok authtoken lives in your `ngrok.yml`; never share that file.
6. **GitHub least privilege.** In the Claude GitHub app pick **Only select repositories**.
   For a fine-grained token give only the repositories and permissions you need, with an
   expiry date.
7. **Approve tool calls with care.** Use **Allow once** for write, move and delete tools.
   Claude can be tricked by text inside files it reads (prompt injection), so do not
   "Always allow" destructive tools.
8. **Turn it off when not in use.** A stopped tunnel means nothing on your computer is reachable.
9. **Backups.** Keep folders that Claude can write to in git or backed up.

## 5.2 How to stop everything

Route A (DataGate, Windows): run `stop.cmd`. It stops ngrok first (outside access ends
at once), then DataGate and GitHub's server. Or by hand:

```powershell
taskkill /im ngrok.exe /f
taskkill /im DataGate.exe /t /f
taskkill /im github-mcp-server.exe /f
```

If you also use Tailscale Funnel: `tailscale funnel reset`.

Route B: press Ctrl+C in the supergateway and ngrok windows, or
`taskkill /im ngrok.exe /f` and close the Node window.

## 5.3 Start automatically after a reboot (optional)

Route A: in Windows, press Win+R, type `shell:startup`, and put a **shortcut** to
`start.cmd` in that folder. It starts hidden when you sign in. (It also opens the
settings page each time; remove the last `start ""` line from your copy of `start.cmd`
if you do not want that.)

## 5.4 Troubleshooting

| What you see | Likely cause | Fix |
|---|---|---|
| Claude says the connector failed, or you get HTTP **502** | The tunnel is up but the server behind it is not running, or the tunnel points at the wrong port. | Start the server (Route A `start.cmd`; check `logs\server.log`). Check `curl` on `127.0.0.1:8090` (2.5). |
| ngrok error page `ERR_NGROK_3200` (endpoint offline) | ngrok is not running, or the domain in the URL is not the one ngrok is using. | Start ngrok; compare the domain in the connector with `<YOUR_NGROK_DOMAIN>`. |
| ngrok `ERR_NGROK_8012` (cannot reach upstream) | ngrok runs but nothing listens on 8090. | Start the server; check what uses port 8090 with `Get-NetTCPConnection -LocalPort 8090` in PowerShell. |
| ngrok refuses the `--url` domain | The domain belongs to another account. | Put **your** dev domain in `ngrok-domain.txt`. |
| `start.cmd` says "No ngrok domain" | `ngrok-domain.txt` is missing or empty. | Make it next to `start.cmd`, one line: your dev domain. |
| HTTP **404** "unknown link" (Route A) | Wrong or old key; a new link was made. | Copy the link again from the settings page and update the connector. |
| HTTP **404** (Route B) | Path does not match `--streamableHttpPath`. | Use `https://<YOUR_NGROK_DOMAIN>/<YOUR_SECRET>/mcp` exactly. |
| Connector connects but shows **no tools** | Route A: files and GitHub both switched off, or no folder turned on. | Turn on the switches and at least one folder tile. |
| "Access denied" / path refused | Path is outside the allowed folders, or the folder tile is off, or a junction leads outside. | Use a path inside an allowed folder; add the folder on the settings page. |
| Write refused as read-only | Read only is on. | Switch to **Read and write** on the settings page (Route A), or drop `:ro` (Route B). |
| GitHub tools missing (Route A) | No token saved, **Access GitHub** off, or `github-mcp-server.exe` missing. | Save a token, turn it on, run `get-github-server.ps1`. |
| GitHub plugin in Claude shows no repositories | Claude GitHub app not installed on those repositories. | `01-github-in-claude.md`, step 1.2. |
| `go build` fails | Go older than 1.23, or missing source folders. | Update Go; make sure `filesystemserver` and `internal` were copied. |
| Works for a while, then stops for the month | ngrok free-plan request or bandwidth limit. | Use Tailscale Funnel or Cloudflare Tunnel (`03-tunnel-ngrok.md`, 3.7). |
| Settings page will not open | DataGate is not running. | Run `start.cmd`; or `DataGate.exe settings` shows a message if the server is down. |

Logs (Route A): `logs\server.log` (DataGate; never contains keys, codes, tokens or
secrets) and `logs\ngrok.log`. Do not share log files without reading them first.

# 3. Give the local server a public https address (ngrok)

Only needed for Claude on the web, the phone app or Claude Duet. Skip this file
for Claude Desktop or Claude Code on the same computer.

What the tunnel does: ngrok runs a small program on your computer that keeps an
outgoing connection to ngrok's servers. Requests to
`https://<YOUR_NGROK_DOMAIN>/...` are passed down that connection to
`http://127.0.0.1:8090` on your computer. No router or firewall changes are needed.

This is how DataGate's own `start.cmd` runs it: DataGate listens on `127.0.0.1:8090`, and
`start.cmd` starts `ngrok http 8090 --url https://<YOUR_NGROK_DOMAIN> --inspect=false --log <logs\ngrok.log>`
in a hidden window. `stop.cmd` stops ngrok first (which cuts outside access at once),
then DataGate.

## 3.1 Create an ngrok account [HUMAN]

1. Sign up (free) at https://dashboard.ngrok.com/signup
2. Copy your **authtoken** from https://dashboard.ngrok.com/get-started/your-authtoken
   Treat it like a password.
3. Find your free **dev domain**: in the ngrok dashboard open **Domains** (under
   Universal Gateway in newer dashboards). Free accounts get one domain that ngrok
   picks for you and that never changes, ending in `.ngrok-free.dev` (older accounts:
   `.ngrok-free.app`). The setup page in the dashboard also shows a ready-made
   command that contains it. Write it down as `<YOUR_NGROK_DOMAIN>`.

## 3.2 Install ngrok

Windows, pick one:

- Microsoft Store: search **ngrok** (ngrok's own download page recommends this).
- PowerShell: `winget install ngrok -s msstore`
- Zip: download the Windows 64-bit zip from https://ngrok.com/download, unzip
  `ngrok.exe` into a folder on your PATH (for example `C:\apps\ngrok`, then add that
  folder to PATH).

macOS: `brew install ngrok`. Linux: see https://ngrok.com/download.

Check (new terminal):

```powershell
ngrok version
```

## 3.3 Save the authtoken (once per computer)

```powershell
ngrok config add-authtoken <YOUR_AUTHTOKEN>
```

Expected: `Authtoken saved to configuration file: ...ngrok.yml`.
(Or set the environment variable `NGROK_AUTHTOKEN` instead.)

## 3.4 Make a secret

Route A (DataGate) makes its own key; skip this step.
Route B (supergateway) needs a long random string in the path. Make one:

Windows PowerShell:

```powershell
$b = New-Object byte[] 24; [Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($b); ($b | ForEach-Object { $_.ToString('x2') }) -join ''
```

macOS/Linux: `openssl rand -hex 24`

That prints 48 random letters and digits: your `<YOUR_SECRET>`. Keep it private.

## 3.5 Start the tunnel

Start your server first (`02-filesystem-server.md`), then:

```powershell
ngrok http 8090 --url https://<YOUR_NGROK_DOMAIN>
```

ngrok shows a status screen with `Forwarding https://<YOUR_NGROK_DOMAIN> -> http://localhost:8090`.
Leave it running. Closing that window closes the tunnel.

To run it hidden in the background, like DataGate's `start.cmd`:

```powershell
Start-Process -FilePath ngrok -ArgumentList 'http','8090','--url','https://<YOUR_NGROK_DOMAIN>','--inspect=false','--log','C:\apps\datagate\logs\ngrok.log' -WindowStyle Hidden
```

Stop it with `taskkill /im ngrok.exe /f`.

Route A users: `start.cmd` already does all of 3.5, after you put your domain into
`ngrok-domain.txt` next to it.

## 3.6 Check the public address

Use the same `init.json` test as in `02-filesystem-server.md` (2.5), with the public address:

```powershell
# Route A
curl.exe -s -X POST "https://<YOUR_NGROK_DOMAIN>/mcp/<YOUR_KEY>" -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" --data "@init.json"
# Route B
curl.exe -s -X POST "https://<YOUR_NGROK_DOMAIN>/<YOUR_SECRET>/mcp" -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" --data "@init.json"
```

Expected: the same `"serverInfo"` answer as locally.

Also check that the address **without** the secret is refused:

```powershell
curl.exe -s -o NUL -w "%{http_code}" -X POST "https://<YOUR_NGROK_DOMAIN>/mcp/wrong" -H "Content-Type: application/json" --data "@init.json"
```

Expected: `404` (Route A). For Route B, any path other than your secret path should also give 404.

Notes on the free plan (from ngrok's docs, late 2026):

- Opening the address in a **web browser** shows an ngrok warning page first. That is
  normal. It is shown only to browsers doing GET requests; Claude's servers send MCP
  requests as POST from a non-browser client, so they are not affected.
- Limits: about 20,000 HTTP requests and 1 GB of traffic per month, 3 endpoints.
  Every tool call is at least one request. Heavy daily use can hit the limit; then
  use Tailscale Funnel or Cloudflare Tunnel below, or a paid ngrok plan.
- If ngrok says `ERR_NGROK_...` about the domain, you are using a domain that is not
  yours (for example one copied from someone else's `ngrok-domain.txt`).

## 3.7 Alternatives to ngrok

All of these forward a public https address to `127.0.0.1:8090`. Use **one**.

### Tailscale Funnel (free, fixed address, no request limit)

1. Install Tailscale from https://tailscale.com/download and sign in **[HUMAN]**.
2. In the Tailscale admin console, turn on **HTTPS certificates** (DNS page) and allow
   **Funnel** for your device. The first `tailscale funnel` command prints a link to do
   this if it is not on yet.
3. Run:
   ```powershell
   tailscale funnel --bg 8090
   ```
   Your public address is `https://<computer-name>.<tailnet-name>.ts.net`
   (shown by `tailscale funnel status`).
4. Stop it: `tailscale funnel reset`.

DataGate's `start.cmd` already starts Funnel on 8090 if Tailscale is installed, and then
uses the `ts.net` address in the link shown on DataGate's settings page.

### Cloudflare Tunnel

- Quick test, no account: `cloudflared tunnel --url http://localhost:8090`
  (install: `winget install Cloudflare.cloudflared`). It prints a random
  `https://<words>.trycloudflare.com` address that **changes every time** cloudflared
  restarts, so you would have to edit the connector's address in Claude each time.
- Fixed address: needs a Cloudflare account and your own domain on Cloudflare; create
  a named tunnel in the Cloudflare Zero Trust dashboard (Networks > Tunnels) that points
  a hostname at `http://localhost:8090`.

## 3.8 If the address changes

The URL Claude uses = public address + path (`/mcp/<YOUR_KEY>` or `/<YOUR_SECRET>/mcp`).
If the public address changes (new tunnel, new domain) or you make a new key, update
the connector in Claude (`04-add-to-claude.md`, section 4.4).
Route A: also start DataGate with the new `-public-url` (edit `start.cmd`) so the
settings page shows the right link.

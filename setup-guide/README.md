# Setup guide: let Claude reach your folders, your GitHub and your YouTrack

This folder is a step-by-step guide for a teammate (or an AI agent working for
that teammate) who wants Claude to:

1. work with their **GitHub** repositories,
2. read and edit files in **chosen folders on their own computer**, and
3. read and update their **YouTrack** issues (Route A only, see `06-youtrack.md`).

It is written so that an AI agent can follow it from top to bottom without
asking questions. Every step says what to run, what you should see, and how
to check it worked. Steps that only a human can do (signing in, approving a
GitHub app, pasting a secret) are marked **[HUMAN]**.

## Credit

The folder-access part is based on **mcp-filesystem-server by mark3labs**
(https://github.com/mark3labs/mcp-filesystem-server, MIT License,
Copyright (c) 2024 Mark III Labs, LLC). **DataGate**
(https://github.com/RayanYousef/datagate) is a
local fork of that project that adds an HTTP mode, a settings page, one secret
link, on/off switches and GitHub tools. Keep the MIT license notice in any copy
you make.

## Files in this guide (read in this order)

| File | What it covers |
|---|---|
| `README.md` | This page: which route to pick, the defaults, the agent checklist. |
| `01-github-in-claude.md` | Connecting GitHub to Claude (the GitHub plugin and the Claude GitHub app). |
| `02-filesystem-server.md` | The mark3labs filesystem MCP server: install, run, and the two ways to serve it over HTTP. |
| `03-tunnel-ngrok.md` | Making the local server reachable from Claude with ngrok (and the Tailscale Funnel / Cloudflare Tunnel alternatives). |
| `04-add-to-claude.md` | Adding the server to Claude as a custom connector, and testing it. |
| `05-security-and-troubleshooting.md` | Safety rules, how to stop everything, and fixes for common errors. |
| `06-youtrack.md` | Connecting YouTrack (Cloud or Server, any version) through DataGate. |

## Do I need a tunnel (ngrok)? Pick your route

The original mark3labs server talks **stdio only** (its `main.go` calls
`server.ServeStdio`). Stdio means "the app starts the server as a program on
the same computer and talks to it through its input and output". So:

| Where you use Claude | What you need | Tunnel? |
|---|---|---|
| **Claude Desktop** on the same computer as the folders | The original server, registered in `claude_desktop_config.json` (stdio). | **No.** |
| **Claude Code** (terminal) on the same computer | The original server, added with `claude mcp add` (stdio). | **No.** |
| **Claude on the web, the phone app, or Claude Duet** (Claude runs in Anthropic's cloud) | A **remote** MCP server: the files must be served over **streamable HTTP** at a public **https://** address. | **Yes**, or another way to get a public https address. |

Why the cloud case needs a tunnel: when you add a custom connector, Claude's
servers (not your computer) call the address you give. `localhost` or
`127.0.0.1` means nothing to them, and your home router blocks incoming
connections. A tunnel (ngrok, Tailscale Funnel or Cloudflare Tunnel) gives your
local port a public https address.

For the cloud case there are two ways to turn the stdio server into an HTTP
server. Both are described in `02-filesystem-server.md`:

- **Route A (recommended, Windows): DataGate**, a fork with more features. It has streamable
  HTTP built in at `http://127.0.0.1:8090/mcp/<key>`, a settings page at
  `http://127.0.0.1:8091`, folder switches, read-only mode and GitHub tools.
  Get it from https://github.com/RayanYousef/datagate.
- **Route B (any OS, only public code): the original mark3labs server plus
  `supergateway`**, a small open-source bridge that turns a stdio MCP server
  into a streamable HTTP endpoint.

## Defaults this guide uses (change them if you need to)

These were picked so the guide can be followed without questions:

- Operating system: **Windows 10/11**, PowerShell. (macOS/Linux commands are given where they differ.)
- Local MCP port: **8090**. Settings page (Route A only): **8091**, local only.
- Tunnel: **ngrok free plan** with its one free **dev domain** (a fixed address that does not change between runs).
- The secret: a **long random string in the URL path**. Claude's support for
  sending custom request headers is in limited beta, so a secret in the path is
  the method that works for everyone today.
- Access: start with **one folder** and **read-only**; widen only when needed.
- Install folder for your copy: `C:\apps\datagate` (Route A) or `C:\apps\mcp-fs` (Route B).

Placeholders used in every file (never write real values into shared documents):

| Placeholder | Meaning |
|---|---|
| `<YOUR_NGROK_DOMAIN>` | Your ngrok dev domain, for example `something-random.ngrok-free.dev` (yours will differ). |
| `<YOUR_SECRET>` | A long random string you generate (see `03-tunnel-ngrok.md`). |
| `<YOUR_KEY>` | The key inside DataGate's link (shown on its settings page). |
| `<YOUR_AUTHTOKEN>` | Your ngrok authtoken. |
| `<FOLDER>` | The full path of a folder you want Claude to reach, like `C:\Projects\my-app`. |

## Checklist for an AI agent doing this setup

Do the steps in order. Stop and ask the human only at **[HUMAN]** steps.

1. Ask which Claude surface the human uses (Desktop, Claude Code, web/phone/Duet).
   If the human is not reachable, assume **web/phone** (the cloud case) because it covers the others.
2. GitHub: follow `01-github-in-claude.md`. **[HUMAN]** signs in and picks repositories.
3. If Desktop or Claude Code only: follow the stdio part of `02-filesystem-server.md`, then skip to step 7.
4. Cloud case: install the server, Route A or B, from `02-filesystem-server.md`.
   Check that `http://127.0.0.1:8090/...` answers locally before going on.
5. Tunnel: follow `03-tunnel-ngrok.md`. **[HUMAN]** creates the ngrok account and gives the authtoken.
   Check the public address answers (the checks are in that file).
6. Add the connector: `04-add-to-claude.md`. **[HUMAN]** pastes the secret URL into Claude
   (the agent should hand the URL over privately, not post it in a shared chat).
7. Test: ask Claude to "list allowed directories" and "read a file in <FOLDER>".
8. YouTrack (optional, Route A): follow `06-youtrack.md`. **[HUMAN]** makes the token and saves it on the settings page.
9. Read `05-security-and-troubleshooting.md` and confirm with the human which folders are on and whether write access is wanted.

Never commit, post or paste these anywhere shared: the ngrok authtoken, the
secret URL, DataGate's `sessions.json`, `oauth.json`, `github-token.dat`,
or anything in the `logs` folder.

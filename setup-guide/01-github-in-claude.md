# 1. Connect GitHub to Claude

There are two separate pieces. You need both:

- **The GitHub plugin (connector)** in Claude: links your Claude account to your
  GitHub account, so Claude can act as you.
- **The Claude GitHub app** on GitHub: decides **which repositories** Claude may
  reach. Without it, Claude can see your account but not your repositories.

All steps here are **[HUMAN]** steps (they need your own sign-in). An AI agent
can read them out and wait.

## 1.1 Turn on the GitHub plugin in Claude

In the **Claude Duet** app (phone, tablet, Mac, or web):

1. Open **Settings**.
2. Open **Plugins**. (On some versions this page is called **Connections**.)
3. Search for **GitHub**.
4. Press **Connect**.
5. A GitHub page opens. Sign in to GitHub if asked, then press **Authorize** (or
   **Continue**) to let Claude use your GitHub account.
6. You are sent back to Claude. GitHub should now show as connected.

On **claude.ai** in a web browser the same list is under
**Customize > Connectors** (older versions: **Settings > Connectors**).
Connecting in one place connects it for the same Claude account everywhere.

## 1.2 Choose which repositories Claude may use

1. Open https://github.com/apps/claude/installations/select_target
2. Pick your personal account (or the organization that owns the repositories).
   For an organization you must be an owner of it, or ask an owner to do this step.
3. Choose **Only select repositories** and tick the repositories Claude should
   use. (Choose **All repositories** only if you really want that.)
4. Press **Install** (or **Save** if the app is already installed).

To change the list later, open the same link and pick the account again; it
opens the app's settings for that account.

## 1.3 Check it works

Ask Claude, in a new chat:

> List my GitHub repositories that you can access.

You should see the repositories you picked in step 1.2. If you see none:

- Check step 1.2 again: the repository must be ticked in the Claude GitHub app.
- In Claude, disconnect GitHub (Settings > Plugins > GitHub > Disconnect) and connect again.

## 1.4 GitHub through DataGate (optional, Route A only)

DataGate (see `02-filesystem-server.md`) can also give Claude GitHub tools,
named with a `github_` prefix, through the same link as your folders. This is
useful when the GitHub plugin is not available or does not work in your
environment. It uses a GitHub **fine-grained personal access token**:

1. **[HUMAN]** On GitHub: your profile picture > **Settings** > **Developer settings** >
   **Personal access tokens** > **Fine-grained tokens** > **Generate new token**.
2. Name it (for example `datagate`), set an expiration (for example 90 days).
3. **Repository access**: choose **Only select repositories** and pick the ones you want
   (fewer is safer).
4. **Permissions** (Repository permissions). For read and write work, use:
   - **Contents**: Read and write
   - **Pull requests**: Read and write
   - **Administration**: Read and write (only if you want Claude to create repositories; leave it off otherwise)
   - **Metadata**: Read-only (added automatically)
   For read-only use, set Contents and Pull requests to **Read-only** and leave Administration off.
5. Press **Generate token** and copy it once.
6. Open DataGate's settings page (`http://127.0.0.1:8091`), paste the token under
   **GitHub token**, and save. DataGate stores it encrypted for your Windows user in
   `github-token.dat` and never shows it again.
7. Turn on **Access GitHub** on the settings page and pick **Read only** or **Read and write**.

DataGate runs GitHub's own official server program (`github-mcp-server.exe`,
from https://github.com/github/github-mcp-server releases) next to
`DataGate.exe`. The script `get-github-server.ps1` in the DataGate folder downloads it.

Never paste the token into a chat, a document, or a git commit.

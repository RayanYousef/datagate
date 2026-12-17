# 4. Add your server to Claude as a custom connector

Only for the cloud case (web, phone, Claude Duet). You need the full secret URL from
the earlier steps:

- Route A (DataGate): `https://<YOUR_NGROK_DOMAIN>/mcp/<YOUR_KEY>` (copy it from the settings page).
- Route B (supergateway): `https://<YOUR_NGROK_DOMAIN>/<YOUR_SECRET>/mcp`.

Claude's servers call this address, so the tunnel and the server must be running
whenever you want Claude to use your files.

## 4.1 Add the connector [HUMAN]

In the **Claude Duet** app:

1. **Settings** > **Plugins** (or **Connections** on some versions).
2. Look for **Add custom connector** (sometimes behind a **+** or an "Add" button).
3. Fill in:
   - **Name**: something clear, for example `My PC files`.
   - **URL** (or "Remote MCP server URL"): paste the full secret URL.
   - **Authentication**: choose **No sign-in** if the dialog asks. Leave OAuth
     Client ID and Client Secret **empty** (the secret is in the URL).
4. Press **Add** (or **Continue**, then **Add**).

If the app has no **Add custom connector**, do it on **claude.ai** in a web browser:
**Customize** > **Connectors** > **Add custom connector** (older versions:
**Settings** > **Connectors**). A connector added there works in every Claude app
signed in to the same account.

Team or Enterprise plans: only an owner can add custom connectors
(**Organization settings** > **Connectors** > **Add** > **Custom**), and an
organization connector is shared with the organization. Do **not** put your personal
secret URL in an organization connector; ask the owner how they want personal
connectors handled.

## 4.2 Turn it on in a chat

- In a chat, press **+** > **Connectors** and make sure your connector is switched on.
- The first time Claude uses a tool, Claude asks for permission. Choose **Allow once**
  while testing. Use **Always allow** only for tools you are comfortable with (for
  example the read tools), never blindly for `write_file`, `delete_file` or `move_file`.
- You can block single tools: **Customize** > **Connectors** > your connector >
  set a tool to **Blocked**.

## 4.3 Test it

Ask Claude, in a new chat with the connector on:

1. "Call list_allowed_directories." Expected: your folder(s).
2. "List the files in <FOLDER>." Expected: the real contents.
3. "Read <a small file in FOLDER>." Expected: the file's text.
4. Only if you turned on write access: "Create a file test-from-claude.txt in <FOLDER>
   with the text hello." Then check the file on your computer and delete it.
5. A path outside your folders, for example "Read C:\Windows\win.ini", must be **refused**.

Route A with GitHub on: "Call github_get_me" should return your GitHub login.

## 4.4 Change or remove the connector

- New address or new key: **Customize** > **Connectors** > your connector > **...** menu >
  edit the URL. If editing is not offered, **Remove** it and add it again.
- To cut Claude off quickly: run `stop.cmd` (Route A) or close ngrok/supergateway
  (Route B). To cut it off for good: Route A **Make a new link** on the settings page;
  Route B pick a new secret; then remove the connector.

## 4.5 Other AI apps (optional)

The same URL works in other apps that accept a remote MCP server over streamable HTTP.
DataGate (Route A) also has an OAuth sign-in address, `https://<public host>/mcp`, for
apps that refuse a key in the URL, such as the Gemini app; its README explains those steps.

# 6. Connect YouTrack (Route A, DataGate)

DataGate can give Claude your YouTrack issues through the same link as your folders:
tools named `youtrack_...`, with their own on/off switch and **Read only** or
**Read and write**. It talks to YouTrack's REST API directly, so it works with
**YouTrack Cloud and YouTrack Server, including versions older than 2025.3**, which
have no built-in AI connector.

Nothing extra is installed: no Node.js, Python or Docker. You need DataGate running
(`02-filesystem-server.md`, Route A) and, for Claude on the web, phone or Claude Duet,
the tunnel (`03-tunnel-ngrok.md`).

## 6.1 Ask first

YouTrack holds your team's work. Claude will act in it as you. Ask your YouTrack admin
or manager before you connect it, and start with **Read only**.

## 6.2 Make a YouTrack permanent token [HUMAN]

1. In YouTrack, click your avatar > **Profile** > **Account Security**.
2. Under **Tokens**, press **New token**. Name it `datagate`, choose the **YouTrack**
   scope, and create it.
3. Copy the token now (it starts with `perm-`). YouTrack shows it only once.

Claude can see and do what your YouTrack account can. A separate account with fewer
rights is safer.

## 6.3 Save it in DataGate [HUMAN]

1. Open the settings page (`http://127.0.0.1:8091`, or run `DataGate.exe settings`).
2. Open **YouTrack address and token**.
3. **YouTrack address**: your site, like `https://youtrack.example.com` or
   `https://example.youtrack.cloud`. No `/api` and no slash at the end are needed.
4. **Permanent token**: paste it, then press **Save**.

DataGate asks YouTrack who the token belongs to before it saves anything. A wrong
address or token is refused with YouTrack's own error. On success the card says
**Signed in as `<your login>`**. The token is stored only on this computer in
`youtrack.dat`, encrypted for your Windows user, and is never shown again or sent to apps.

5. Turn on **Access YouTrack** and leave it on **Read only** to begin with.

Changes apply to the next request. Apps that are already connected are told that the
tool list changed.

## 6.4 The tools

| Tool | What it does | Needs Read and write |
| --- | --- | --- |
| `youtrack_get_me` | Who the token belongs to | No |
| `youtrack_list_projects` | Projects and their short names | No |
| `youtrack_search_issues` | Search with YouTrack query words, like `project: ABC #Unresolved` or `Assignee: me State: {In Progress}` | No |
| `youtrack_get_issue` | One issue: fields, description, parent, subtasks, links, attachments | No |
| `youtrack_get_comments` | An issue's comments | No |
| `youtrack_get_work_items` | Time logged on an issue | No |
| `youtrack_list_boards` | Agile boards, their current sprint and latest sprints | No |
| `youtrack_create_issue` | Create an issue, optionally set fields with command words and put it on a sprint | Yes |
| `youtrack_update_issue` | Change the title or description | Yes |
| `youtrack_apply_command` | Apply command-box words to issues: `Assignee jdoe`, `State Done`, `subtask of ABC-10`, `Estimation 6h` | Yes |
| `youtrack_add_comment` | Add a comment | Yes |
| `youtrack_add_to_sprint` | Put an issue on a board's sprint, then check the board shows it | Yes |
| `youtrack_log_work` | Log spent time | Yes |

With **Read only**, the last six are left out of the tool list and refused if called anyway.

How the writes work, and why:

- Fields and links use YouTrack's **commands API**, the same words as the command box.
  It needs no field ids, and `subtask of <PARENT>` cannot get the link direction wrong.
- Sprints are not a custom field. `youtrack_add_to_sprint` uses the board's sprint
  endpoint with the issue's internal id, then checks the issue the way the board sees it.
  It refuses an archived sprint, because the board would hide the issue.
- `youtrack_create_issue` reports which steps failed (for example an unknown assignee)
  and says the issue **was** created, so nothing is left half-done without notice.
- Issue ids are checked before they are put into a YouTrack address, so a tool cannot
  be led to another part of the API.

DataGate does not create or edit sprints, boards, fields or projects.

## 6.5 Test it

In a new Claude chat with the connector on:

1. "Call youtrack_get_me." Expected: your YouTrack login.
2. "List my YouTrack projects."
3. "Search YouTrack for unresolved issues assigned to me."
4. "Show me issue ABC-123" (a real id).
5. With **Read only** on: "Add a comment to ABC-123." Expected: refused as read-only.

## 6.6 Troubleshooting

| What you see | Cause | Fix |
| --- | --- | --- |
| Save says HTTP 401, token is wrong | Token mistyped, expired or revoked | Make a new token (6.2) |
| Save says "an HTML page instead of JSON" | The address is not the YouTrack site | Use the address you open YouTrack with |
| No `youtrack_` tools in Claude | Switch off, or nothing saved | Turn on **Access YouTrack**; check the card says Signed in |
| A write is refused as read-only | **Read only** is on | Switch to **Read and write** |
| `apply_command` answers HTTP 400 | A value is not in that project, or the user cannot be assigned there | Read YouTrack's message; send one command word at a time to find it |
| Issue not on the board after `add_to_sprint` | Wrong board, or the sprint is not the board's current one | Call `youtrack_list_boards` and use the current sprint |

Remove the address and token: settings page > **YouTrack address and token** > **Remove**.
Also revoke the token in YouTrack if it may have leaked.

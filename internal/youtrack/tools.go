package youtrack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Tool is one youtrack_… tool. Writes marks the tools that change
// something in YouTrack; read-only access leaves them out.
type Tool struct {
	Name        string
	Description string
	Schema      json.RawMessage
	Writes      bool
	Run         func(ctx context.Context, c *Client, a Args) (any, error)
}

// Args are a tool call's arguments.
type Args map[string]any

func (a Args) str(name string) string {
	switch v := a[name].(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

// text returns a string argument as sent, keeping spaces and line breaks.
func (a Args) text(name string) string {
	s, _ := a[name].(string)
	return s
}

func (a Args) need(name string) (string, error) {
	if s := a.str(name); s != "" {
		return s, nil
	}
	return "", fmt.Errorf("missing %s", name)
}

func (a Args) num(name string, def int) (int, error) {
	switch v := a[name].(type) {
	case nil:
		return def, nil
	case float64:
		return int(v), nil
	case string:
		if strings.TrimSpace(v) == "" {
			return def, nil
		}
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return 0, fmt.Errorf("%s must be a whole number", name)
		}
		return n, nil
	}
	return 0, fmt.Errorf("%s must be a whole number", name)
}

func (a Args) flag(name string, def bool) bool {
	switch v := a[name].(type) {
	case bool:
		return v
	case string:
		return v == "true"
	}
	return def
}

// list accepts a list of strings or one comma-separated string.
func (a Args) list(name string) []string {
	var out []string
	add := func(s string) {
		for _, p := range strings.Split(s, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
	}
	switch v := a[name].(type) {
	case string:
		add(v)
	case []any:
		for _, x := range v {
			if s, ok := x.(string); ok {
				add(s)
			}
		}
	}
	return out
}

const issueFields = "id,idReadable,summary,resolved,created,updated,project(shortName,name),reporter(login,fullName)," +
	"customFields(name,value(name,login,fullName,presentation,minutes,text))"

type rawIssue struct {
	ID         string `json:"id"`
	IDReadable string `json:"idReadable"`
	Summary    string `json:"summary"`
	Resolved   *int64 `json:"resolved"`
	Created    int64  `json:"created"`
	Updated    int64  `json:"updated"`
	Project    *struct {
		ShortName string `json:"shortName"`
		Name      string `json:"name"`
	} `json:"project"`
	Reporter     *User `json:"reporter"`
	CustomFields []struct {
		Name  string          `json:"name"`
		Value json.RawMessage `json:"value"`
	} `json:"customFields"`
	Description *string `json:"description"`
	Parent      *struct {
		Issues []rawRef `json:"issues"`
	} `json:"parent"`
	Subtasks *struct {
		Issues []rawRef `json:"issues"`
	} `json:"subtasks"`
	Links []struct {
		Direction string `json:"direction"`
		LinkType  struct {
			Name string `json:"name"`
		} `json:"linkType"`
		Issues []rawRef `json:"issues"`
	} `json:"links"`
	Attachments []struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
	} `json:"attachments"`
}

type rawRef struct {
	IDReadable string `json:"idReadable"`
	Summary    string `json:"summary"`
}

// Issue is an issue as the tools return it.
type Issue struct {
	ID          string         `json:"id"`
	Summary     string         `json:"summary"`
	URL         string         `json:"url"`
	Project     string         `json:"project,omitempty"`
	Resolved    bool           `json:"resolved"`
	Created     string         `json:"created,omitempty"`
	Updated     string         `json:"updated,omitempty"`
	Reporter    string         `json:"reporter,omitempty"`
	Fields      map[string]any `json:"fields,omitempty"`
	Description *string        `json:"description,omitempty"`
	Parent      []string       `json:"parent,omitempty"`
	Subtasks    []string       `json:"subtasks,omitempty"`
	Links       []string       `json:"links,omitempty"`
	Attachments []string       `json:"attachments,omitempty"`
}

func when(ms int64) string {
	if ms == 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339)
}

// fieldValue turns a custom field's value into something short: a name, a
// login, a list of names, or the value itself.
func fieldValue(raw json.RawMessage) any {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	type obj struct {
		Name         string `json:"name"`
		Login        string `json:"login"`
		Presentation string `json:"presentation"`
		Minutes      *int   `json:"minutes"`
		Text         string `json:"text"`
	}
	pick := func(o obj) any {
		switch {
		case o.Login != "":
			return o.Login
		case o.Name != "":
			return o.Name
		case o.Presentation != "":
			return o.Presentation
		case o.Minutes != nil:
			return fmt.Sprintf("%d minutes", *o.Minutes)
		case o.Text != "":
			return o.Text
		}
		return nil
	}
	switch raw[0] {
	case '[':
		var list []obj
		if json.Unmarshal(raw, &list) != nil {
			return nil
		}
		var out []any
		for _, o := range list {
			if v := pick(o); v != nil {
				out = append(out, v)
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	case '{':
		var o obj
		if json.Unmarshal(raw, &o) != nil {
			return nil
		}
		return pick(o)
	}
	var v any
	_ = json.Unmarshal(raw, &v)
	return v
}

func (c *Client) toIssue(r rawIssue) Issue {
	out := Issue{
		ID: r.IDReadable, Summary: r.Summary, URL: c.IssueURL(r.IDReadable),
		Resolved: r.Resolved != nil, Created: when(r.Created), Updated: when(r.Updated),
		Description: r.Description,
	}
	if r.Project != nil {
		out.Project = r.Project.ShortName
	}
	if r.Reporter != nil {
		out.Reporter = r.Reporter.Login
	}
	for _, f := range r.CustomFields {
		if v := fieldValue(f.Value); v != nil {
			if out.Fields == nil {
				out.Fields = map[string]any{}
			}
			out.Fields[f.Name] = v
		}
	}
	if r.Parent != nil {
		for _, i := range r.Parent.Issues {
			out.Parent = append(out.Parent, strings.TrimSpace(i.IDReadable+" "+i.Summary))
		}
	}
	if r.Subtasks != nil {
		for _, i := range r.Subtasks.Issues {
			out.Subtasks = append(out.Subtasks, i.IDReadable)
		}
	}
	for _, l := range r.Links {
		if len(l.Issues) == 0 || l.LinkType.Name == "Subtask" {
			continue
		}
		var ids []string
		for _, i := range l.Issues {
			ids = append(ids, i.IDReadable)
		}
		out.Links = append(out.Links, fmt.Sprintf("%s (%s): %s", l.LinkType.Name, strings.ToLower(l.Direction), strings.Join(ids, ", ")))
	}
	for _, a := range r.Attachments {
		out.Attachments = append(out.Attachments, fmt.Sprintf("%s (%d bytes)", a.Name, a.Size))
	}
	return out
}

// getIssue reads one issue, with its description, parent, subtasks, links
// and attachments when full is true.
func (c *Client) getIssue(ctx context.Context, id string, full bool) (Issue, rawIssue, error) {
	id, err := checkIssueID(id)
	if err != nil {
		return Issue{}, rawIssue{}, err
	}
	fields := issueFields
	if full {
		fields += ",description,parent(issues(idReadable,summary)),subtasks(issues(idReadable)),links(direction,linkType(name),issues(idReadable)),attachments(name,size)"
	}
	var r rawIssue
	if err := c.do(ctx, http.MethodGet, "/api/issues/"+id, url.Values{"fields": {fields}}, nil, &r); err != nil {
		return Issue{}, r, err
	}
	return c.toIssue(r), r, nil
}

type project struct {
	ID        string `json:"id"`
	ShortName string `json:"shortName"`
	Name      string `json:"name"`
	Archived  bool   `json:"archived"`
}

func (c *Client) projects(ctx context.Context) ([]project, error) {
	var ps []project
	err := c.do(ctx, http.MethodGet, "/api/admin/projects", url.Values{"fields": {"id,shortName,name,archived"}, "$top": {"1000"}}, nil, &ps)
	return ps, err
}

func (c *Client) resolveProject(ctx context.Context, name string) (project, error) {
	ps, err := c.projects(ctx)
	if err != nil {
		return project{}, err
	}
	for _, p := range ps {
		if strings.EqualFold(p.ShortName, name) || strings.EqualFold(p.Name, name) {
			return p, nil
		}
	}
	return project{}, fmt.Errorf("project %q not found; call youtrack_list_projects for the short names", name)
}

type sprint struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Archived bool   `json:"archived"`
	Start    int64  `json:"start"`
	Finish   int64  `json:"finish"`
}

type board struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Projects []struct {
		ShortName string `json:"shortName"`
	} `json:"projects"`
	CurrentSprint *struct {
		Name string `json:"name"`
	} `json:"currentSprint"`
	Sprints []sprint `json:"sprints"`
}

func (c *Client) boards(ctx context.Context) ([]board, error) {
	var bs []board
	err := c.do(ctx, http.MethodGet, "/api/agiles", url.Values{
		"fields": {"id,name,projects(shortName),currentSprint(name),sprints(id,name,archived,start,finish)"},
		"$top":   {"500"},
	}, nil, &bs)
	return bs, err
}

func findBoard(bs []board, name string) (board, error) {
	var names []string
	for _, b := range bs {
		if strings.EqualFold(b.Name, name) {
			return b, nil
		}
		names = append(names, b.Name)
	}
	return board{}, fmt.Errorf("board %q not found; boards: %s", name, strings.Join(names, ", "))
}

func findSprint(b board, name string) (sprint, error) {
	for _, s := range b.Sprints {
		if strings.EqualFold(s.Name, name) {
			return s, nil
		}
	}
	return sprint{}, fmt.Errorf("sprint %q is not on board %q; call youtrack_list_boards for its sprints", name, b.Name)
}

// runCommand applies YouTrack command-box words to issues.
func (c *Client) runCommand(ctx context.Context, ids []string, command, comment string) error {
	var issues []map[string]string
	for _, id := range ids {
		id, err := checkIssueID(id)
		if err != nil {
			return err
		}
		issues = append(issues, map[string]string{"idReadable": id})
	}
	body := map[string]any{"query": command, "issues": issues}
	if comment != "" {
		body["comment"] = comment
	}
	return c.do(ctx, http.MethodPost, "/api/commands", nil, body, nil)
}

// attachSprint puts an issue on a board's sprint and checks it the way the
// board sees it. Sprints are not a custom field: they take the internal id.
func (c *Client) attachSprint(ctx context.Context, idReadable, internalID, boardName, sprintName string) (map[string]any, error) {
	bs, err := c.boards(ctx)
	if err != nil {
		return nil, err
	}
	b, err := findBoard(bs, boardName)
	if err != nil {
		return nil, err
	}
	s, err := findSprint(b, sprintName)
	if err != nil {
		return nil, err
	}
	if s.Archived {
		return nil, fmt.Errorf("sprint %q is archived, so the board would hide the issue; un-archive it in YouTrack first", s.Name)
	}
	if err := c.do(ctx, http.MethodPost, "/api/agiles/"+url.PathEscape(b.ID)+"/sprints/"+url.PathEscape(s.ID)+"/issues", nil, map[string]string{"id": internalID}, nil); err != nil {
		return nil, err
	}
	out := map[string]any{"board": b.Name, "sprint": s.Name}
	q := fmt.Sprintf("issue id: %s Board %s: {%s}", idReadable, b.Name, s.Name)
	var hit []rawRef
	if err := c.do(ctx, http.MethodGet, "/api/issues", url.Values{"query": {q}, "fields": {"idReadable"}}, nil, &hit); err == nil {
		out["onBoard"] = len(hit) == 1 && hit[0].IDReadable == idReadable
	}
	if s.Finish != 0 && s.Finish < time.Now().UnixMilli() {
		out["warning"] = "this sprint already ended on " + time.UnixMilli(s.Finish).UTC().Format("2006-01-02")
	}
	return out, nil
}

func obj(props string, required ...string) json.RawMessage {
	req := "[]"
	if len(required) > 0 {
		b, _ := json.Marshal(required)
		req = string(b)
	}
	return json.RawMessage(`{"type":"object","properties":{` + props + `},"required":` + req + `}`)
}

const (
	pID      = `"id":{"type":"string","description":"Issue id, like ABC-123"}`
	pProject = `"project":{"type":"string","description":"Project short name (like ABC) or full name"}`
	pBoard   = `"board":{"type":"string","description":"Agile board name, as youtrack_list_boards shows it"}`
	pSprint  = `"sprint":{"type":"string","description":"Sprint name on that board"}`
)

// Tools returns every youtrack_… tool, without the prefix in Name.
func Tools() []Tool {
	return []Tool{
		{
			Name:        "get_me",
			Description: "Who the YouTrack token belongs to (login, name). Call it first to learn the user's login for queries like 'Assignee: me'.",
			Schema:      obj(``),
			Run: func(ctx context.Context, c *Client, a Args) (any, error) {
				u, err := c.Me(ctx)
				if err != nil {
					return nil, err
				}
				return map[string]any{"login": u.Login, "name": u.FullName, "email": u.Email, "site": c.Base()}, nil
			},
		},
		{
			Name:        "list_projects",
			Description: "List the YouTrack projects the user can see, with their short names (used in issue ids and queries).",
			Schema:      obj(`"include_archived":{"type":"boolean","description":"Also list archived projects"}`),
			Run: func(ctx context.Context, c *Client, a Args) (any, error) {
				ps, err := c.projects(ctx)
				if err != nil {
					return nil, err
				}
				out := []map[string]any{}
				for _, p := range ps {
					if p.Archived && !a.flag("include_archived", false) {
						continue
					}
					out = append(out, map[string]any{"shortName": p.ShortName, "name": p.Name, "archived": p.Archived})
				}
				return out, nil
			},
		},
		{
			Name: "search_issues",
			Description: "Search issues with a YouTrack query, the same words as YouTrack's search box. Examples: 'project: ABC #Unresolved', " +
				"'Assignee: me State: {In Progress}', 'project: ABC login page sort by: updated desc'. Returns id, summary, state, assignee and other fields.",
			Schema: obj(`"query":{"type":"string","description":"YouTrack query"},`+
				`"top":{"type":"integer","description":"Most issues to return, 1-200 (default 50)"},`+
				`"skip":{"type":"integer","description":"Issues to skip, for the next page"}`, "query"),
			Run: func(ctx context.Context, c *Client, a Args) (any, error) {
				q, err := a.need("query")
				if err != nil {
					return nil, err
				}
				top, err := a.num("top", 50)
				if err != nil {
					return nil, err
				}
				skip, err := a.num("skip", 0)
				if err != nil {
					return nil, err
				}
				top = max(1, min(top, 200))
				var rs []rawIssue
				if err := c.do(ctx, http.MethodGet, "/api/issues", url.Values{
					"query": {q}, "fields": {issueFields}, "$top": {strconv.Itoa(top)}, "$skip": {strconv.Itoa(max(skip, 0))},
				}, nil, &rs); err != nil {
					return nil, err
				}
				out := []Issue{}
				for _, r := range rs {
					out = append(out, c.toIssue(r))
				}
				return map[string]any{"query": q, "count": len(out), "issues": out}, nil
			},
		},
		{
			Name:        "get_issue",
			Description: "Read one issue: summary, fields (state, assignee, type, estimation, sprints…), description, parent, subtasks, links and attachments.",
			Schema:      obj(pID+`,"include_description":{"type":"boolean","description":"Include the description (default true)"}`, "id"),
			Run: func(ctx context.Context, c *Client, a Args) (any, error) {
				id, err := a.need("id")
				if err != nil {
					return nil, err
				}
				is, _, err := c.getIssue(ctx, id, true)
				if err != nil {
					return nil, err
				}
				if !a.flag("include_description", true) {
					is.Description = nil
				}
				return is, nil
			},
		},
		{
			Name:        "get_comments",
			Description: "Read the comments of an issue, oldest first.",
			Schema:      obj(pID, "id"),
			Run: func(ctx context.Context, c *Client, a Args) (any, error) {
				id, err := a.need("id")
				if err == nil {
					id, err = checkIssueID(id)
				}
				if err != nil {
					return nil, err
				}
				var cs []struct {
					Text    string `json:"text"`
					Created int64  `json:"created"`
					Author  *User  `json:"author"`
				}
				if err := c.do(ctx, http.MethodGet, "/api/issues/"+id+"/comments", url.Values{"fields": {"text,created,author(login,fullName)"}, "$top": {"500"}}, nil, &cs); err != nil {
					return nil, err
				}
				out := []map[string]any{}
				for _, x := range cs {
					m := map[string]any{"created": when(x.Created), "text": x.Text}
					if x.Author != nil {
						m["author"] = x.Author.Login
					}
					out = append(out, m)
				}
				return out, nil
			},
		},
		{
			Name:        "get_work_items",
			Description: "Read the time logged on an issue (spent time entries).",
			Schema:      obj(pID, "id"),
			Run: func(ctx context.Context, c *Client, a Args) (any, error) {
				id, err := a.need("id")
				if err == nil {
					id, err = checkIssueID(id)
				}
				if err != nil {
					return nil, err
				}
				var ws []struct {
					Date     int64 `json:"date"`
					Duration struct {
						Minutes      int    `json:"minutes"`
						Presentation string `json:"presentation"`
					} `json:"duration"`
					Text   string `json:"text"`
					Author *User  `json:"author"`
				}
				if err := c.do(ctx, http.MethodGet, "/api/issues/"+id+"/timeTracking/workItems", url.Values{"fields": {"date,duration(minutes,presentation),text,author(login)"}, "$top": {"500"}}, nil, &ws); err != nil {
					return nil, err
				}
				out := []map[string]any{}
				total := 0
				for _, w := range ws {
					m := map[string]any{"date": time.UnixMilli(w.Date).UTC().Format("2006-01-02"), "minutes": w.Duration.Minutes, "duration": w.Duration.Presentation, "text": w.Text}
					if w.Author != nil {
						m["author"] = w.Author.Login
					}
					total += w.Duration.Minutes
					out = append(out, m)
				}
				return map[string]any{"totalMinutes": total, "items": out}, nil
			},
		},
		{
			Name:        "list_boards",
			Description: "List agile boards with their projects, current sprint and latest sprints (names and dates).",
			Schema:      obj(`"sprints":{"type":"integer","description":"How many of the latest sprints to show per board (default 5)"}`),
			Run: func(ctx context.Context, c *Client, a Args) (any, error) {
				n, err := a.num("sprints", 5)
				if err != nil {
					return nil, err
				}
				bs, err := c.boards(ctx)
				if err != nil {
					return nil, err
				}
				out := []map[string]any{}
				for _, b := range bs {
					ss := b.Sprints
					sort.SliceStable(ss, func(i, j int) bool { return ss[i].Start < ss[j].Start })
					if n >= 0 && len(ss) > n {
						ss = ss[len(ss)-n:]
					}
					var sprints []map[string]any
					for _, s := range ss {
						m := map[string]any{"name": s.Name, "archived": s.Archived}
						if s.Start != 0 {
							m["start"] = time.UnixMilli(s.Start).UTC().Format("2006-01-02")
						}
						if s.Finish != 0 {
							m["finish"] = time.UnixMilli(s.Finish).UTC().Format("2006-01-02")
						}
						sprints = append(sprints, m)
					}
					var projects []string
					for _, p := range b.Projects {
						projects = append(projects, p.ShortName)
					}
					m := map[string]any{"name": b.Name, "projects": projects, "sprints": sprints}
					if b.CurrentSprint != nil {
						m["currentSprint"] = b.CurrentSprint.Name
					}
					out = append(out, m)
				}
				return out, nil
			},
		},

		// ---- tools that change YouTrack

		{
			Name: "create_issue",
			Description: "Create an issue. Optionally set fields and links with YouTrack command words (like 'Assignee jdoe State Open Type Task subtask of ABC-10') " +
				"and put it on a board's sprint (an issue on no sprint may not show on the board). Returns the new issue as YouTrack stored it.",
			Schema: obj(pProject+`,"summary":{"type":"string","description":"Title"},`+
				`"description":{"type":"string","description":"Description, Markdown"},`+
				`"command":{"type":"string","description":"Optional YouTrack command words applied after creating"},`+
				pBoard+`,`+pSprint, "project", "summary"),
			Writes: true,
			Run: func(ctx context.Context, c *Client, a Args) (any, error) {
				pname, err := a.need("project")
				if err != nil {
					return nil, err
				}
				summary, err := a.need("summary")
				if err != nil {
					return nil, err
				}
				boardName, sprintName := a.str("board"), a.str("sprint")
				if (boardName == "") != (sprintName == "") {
					return nil, errors.New("give both board and sprint, or neither")
				}
				p, err := c.resolveProject(ctx, pname)
				if err != nil {
					return nil, err
				}
				body := map[string]any{"project": map[string]string{"id": p.ID}, "summary": summary}
				if d := a.text("description"); strings.TrimSpace(d) != "" {
					body["description"], body["usesMarkdown"] = d, true
				}
				var created rawIssue
				if err := c.do(ctx, http.MethodPost, "/api/issues", url.Values{"fields": {"id,idReadable"}}, body, &created); err != nil {
					return nil, err
				}
				out := map[string]any{"created": created.IDReadable, "url": c.IssueURL(created.IDReadable)}
				var problems []string
				if cmd := a.str("command"); cmd != "" {
					if err := c.runCommand(ctx, []string{created.IDReadable}, cmd, ""); err != nil {
						problems = append(problems, "the command failed: "+err.Error())
					}
				}
				if sprintName != "" {
					res, err := c.attachSprint(ctx, created.IDReadable, created.ID, boardName, sprintName)
					if err != nil {
						problems = append(problems, "putting it on the sprint failed: "+err.Error())
					} else {
						out["sprint"] = res
					}
				}
				if is, _, err := c.getIssue(ctx, created.IDReadable, true); err == nil {
					out["issue"] = is
				}
				if len(problems) > 0 {
					out["problems"] = problems
					out["note"] = "The issue WAS created; only the steps listed in problems failed."
				}
				return out, nil
			},
		},
		{
			Name:        "update_issue",
			Description: "Change an issue's title and/or description. For fields (state, assignee, type…) use youtrack_apply_command.",
			Schema:      obj(pID+`,"summary":{"type":"string","description":"New title"},"description":{"type":"string","description":"New description, Markdown (replaces the old one)"}`, "id"),
			Writes:      true,
			Run: func(ctx context.Context, c *Client, a Args) (any, error) {
				id, err := a.need("id")
				if err == nil {
					id, err = checkIssueID(id)
				}
				if err != nil {
					return nil, err
				}
				body := map[string]any{}
				if s := a.str("summary"); s != "" {
					body["summary"] = s
				}
				if _, ok := a["description"]; ok {
					body["description"], body["usesMarkdown"] = a.text("description"), true
				}
				if len(body) == 0 {
					return nil, errors.New("give a summary or a description to change")
				}
				if err := c.do(ctx, http.MethodPost, "/api/issues/"+id, url.Values{"fields": {"idReadable"}}, body, nil); err != nil {
					return nil, err
				}
				is, _, err := c.getIssue(ctx, id, true)
				return is, err
			},
		},
		{
			Name: "apply_command",
			Description: "Apply YouTrack command words to one or more issues, exactly like YouTrack's command box. Examples: 'Assignee jdoe', 'State In Progress', " +
				"'Type Bug', 'Priority Critical', 'subtask of ABC-10' (takes the PARENT id), 'depends on ABC-12', 'relates to ABC-13', 'Estimation 6h', 'tag urgent'. " +
				"Returns each issue as it stands afterwards.",
			Schema: obj(`"issues":{"type":"array","items":{"type":"string"},"description":"Issue ids, like [\"ABC-1\",\"ABC-2\"]"},`+
				`"command":{"type":"string","description":"Command words"},`+
				`"comment":{"type":"string","description":"Optional comment to add with the command"}`, "issues", "command"),
			Writes: true,
			Run: func(ctx context.Context, c *Client, a Args) (any, error) {
				ids := a.list("issues")
				if len(ids) == 0 {
					return nil, errors.New("missing issues")
				}
				if len(ids) > 50 {
					return nil, errors.New("at most 50 issues in one command")
				}
				cmd, err := a.need("command")
				if err != nil {
					return nil, err
				}
				if err := c.runCommand(ctx, ids, cmd, a.text("comment")); err != nil {
					return nil, err
				}
				var after []Issue
				for _, id := range ids {
					if is, _, err := c.getIssue(ctx, id, false); err == nil {
						after = append(after, is)
					}
				}
				return map[string]any{"applied": cmd, "issues": after}, nil
			},
		},
		{
			Name:        "add_comment",
			Description: "Add a comment to an issue (Markdown).",
			Schema:      obj(pID+`,"text":{"type":"string","description":"Comment text"}`, "id", "text"),
			Writes:      true,
			Run: func(ctx context.Context, c *Client, a Args) (any, error) {
				id, err := a.need("id")
				if err == nil {
					id, err = checkIssueID(id)
				}
				if err != nil {
					return nil, err
				}
				text := a.text("text")
				if strings.TrimSpace(text) == "" {
					return nil, errors.New("missing text")
				}
				var r struct {
					ID string `json:"id"`
				}
				if err := c.do(ctx, http.MethodPost, "/api/issues/"+id+"/comments", url.Values{"fields": {"id"}}, map[string]any{"text": text, "usesMarkdown": true}, &r); err != nil {
					return nil, err
				}
				return map[string]any{"added": true, "issue": id, "commentId": r.ID, "url": c.IssueURL(id) + "#focus=Comments-" + r.ID}, nil
			},
		},
		{
			Name:        "add_to_sprint",
			Description: "Put an issue on a sprint of an agile board, then check the board shows it.",
			Schema:      obj(pID+`,`+pBoard+`,`+pSprint, "id", "board", "sprint"),
			Writes:      true,
			Run: func(ctx context.Context, c *Client, a Args) (any, error) {
				id, err := a.need("id")
				if err != nil {
					return nil, err
				}
				b, err := a.need("board")
				if err != nil {
					return nil, err
				}
				s, err := a.need("sprint")
				if err != nil {
					return nil, err
				}
				_, raw, err := c.getIssue(ctx, id, false)
				if err != nil {
					return nil, err
				}
				res, err := c.attachSprint(ctx, raw.IDReadable, raw.ID, b, s)
				if err != nil {
					return nil, err
				}
				res["issue"] = raw.IDReadable
				return res, nil
			},
		},
		{
			Name:        "log_work",
			Description: "Log spent time on an issue.",
			Schema: obj(pID+`,"minutes":{"type":"integer","description":"Time spent, in minutes"},`+
				`"date":{"type":"string","description":"Day of the work, YYYY-MM-DD (default today, UTC)"},`+
				`"text":{"type":"string","description":"What was done"}`, "id", "minutes"),
			Writes: true,
			Run: func(ctx context.Context, c *Client, a Args) (any, error) {
				id, err := a.need("id")
				if err == nil {
					id, err = checkIssueID(id)
				}
				if err != nil {
					return nil, err
				}
				minutes, err := a.num("minutes", 0)
				if err != nil {
					return nil, err
				}
				if minutes <= 0 || minutes > 24*60 {
					return nil, errors.New("minutes must be between 1 and 1440")
				}
				day := time.Now().UTC()
				if d := a.str("date"); d != "" {
					if day, err = time.Parse("2006-01-02", d); err != nil {
						return nil, errors.New("date must be YYYY-MM-DD")
					}
				}
				day = time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
				body := map[string]any{"duration": map[string]int{"minutes": minutes}, "date": day.UnixMilli()}
				if t := a.text("text"); t != "" {
					body["text"] = t
				}
				var r struct {
					Duration struct {
						Presentation string `json:"presentation"`
					} `json:"duration"`
				}
				if err := c.do(ctx, http.MethodPost, "/api/issues/"+id+"/timeTracking/workItems", url.Values{"fields": {"id,duration(presentation)"}}, body, &r); err != nil {
					return nil, err
				}
				return map[string]any{"logged": r.Duration.Presentation, "minutes": minutes, "date": day.Format("2006-01-02"), "issue": id}, nil
			},
		},
	}
}

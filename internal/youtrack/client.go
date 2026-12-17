// Package youtrack talks to a YouTrack site (Cloud or Server, any version
// with the REST API) with a permanent token, and offers DataGate's
// youtrack_… tools. It uses the same calls as a script that has been used
// against a live YouTrack Server 2024.3: the commands API for fields and
// links, and the agile endpoint (with the internal issue id) for sprints.
package youtrack

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Client is one YouTrack site and token.
type Client struct {
	base  string // like https://youtrack.example.com, no slash at the end
	token string
	http  *http.Client
}

// NormalizeURL checks a YouTrack address and returns it without a slash or
// /api at the end. A YouTrack Server under a path (like /youtrack) keeps it.
func NormalizeURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", errors.New("the YouTrack address must start with https://, like https://youtrack.example.com")
	}
	if u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return "", errors.New("the YouTrack address must be just the site, like https://youtrack.example.com")
	}
	p := strings.TrimRight(u.Path, "/")
	p = strings.TrimSuffix(p, "/api")
	p = strings.TrimRight(p, "/")
	return u.Scheme + "://" + u.Host + p, nil
}

// NewClient makes a client. base must come from NormalizeURL.
func NewClient(base, token string) *Client {
	return &Client{base: base, token: strings.TrimSpace(token), http: &http.Client{Timeout: 60 * time.Second}}
}

// Base returns the site address.
func (c *Client) Base() string { return c.base }

// IssueURL returns the web address of an issue.
func (c *Client) IssueURL(id string) string { return c.base + "/issue/" + id }

// APIError is an answer from YouTrack that is not a success.
type APIError struct {
	Status int
	Method string
	Path   string
	Msg    string
}

func (e *APIError) Error() string {
	msg := e.Msg
	if msg == "" {
		msg = http.StatusText(e.Status)
	}
	switch e.Status {
	case http.StatusUnauthorized:
		msg += " (the YouTrack token is wrong, expired or revoked)"
	case http.StatusForbidden:
		msg += " (the YouTrack account has no permission for this)"
	}
	return fmt.Sprintf("YouTrack answered HTTP %d to %s %s: %s", e.Status, e.Method, e.Path, msg)
}

// do sends one request. path starts with /api/. q may be nil; body, when
// not nil, is sent as JSON; out, when not nil, receives the JSON answer.
func (c *Client) do(ctx context.Context, method, path string, q url.Values, body, out any) error {
	full := c.base + path
	if len(q) > 0 {
		full += "?" + q.Encode()
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, full, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		// The error text may hold the address, never the token.
		return fmt.Errorf("cannot reach YouTrack: %v", err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return err
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return &APIError{Status: res.StatusCode, Method: method, Path: path, Msg: errorText(data)}
	}
	if out == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if !json.Valid(data) {
		return fmt.Errorf("YouTrack sent something that is not JSON to %s %s; is the address right?", method, path)
	}
	return json.Unmarshal(data, out)
}

// errorText takes the message out of a YouTrack error answer.
func errorText(data []byte) string {
	var e struct {
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	if json.Unmarshal(data, &e) == nil && (e.Error != "" || e.Description != "") {
		if e.Description != "" {
			return e.Description
		}
		return e.Error
	}
	s := strings.TrimSpace(string(data))
	if strings.HasPrefix(s, "<") {
		return "an HTML page instead of JSON; is the address right?"
	}
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}

var issueIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.]*-[0-9]+$|^[0-9]+-[0-9]+$`)

// checkIssueID refuses anything that is not an issue id (like ABC-123, or
// an internal 2-12345), so it can be put in a URL path safely.
func checkIssueID(id string) (string, error) {
	id = strings.TrimSpace(id)
	if !issueIDPattern.MatchString(id) {
		return "", fmt.Errorf("%q is not an issue id; use one like ABC-123", id)
	}
	return id, nil
}

// User is a YouTrack user.
type User struct {
	Login    string `json:"login"`
	FullName string `json:"fullName,omitempty"`
	Email    string `json:"email,omitempty"`
}

// Me returns the user the token belongs to.
func (c *Client) Me(ctx context.Context) (User, error) {
	var u User
	err := c.do(ctx, http.MethodGet, "/api/users/me", url.Values{"fields": {"login,fullName,email"}}, nil, &u)
	if err == nil && u.Login == "" {
		err = errors.New("YouTrack did not say who the token belongs to; is the address right?")
	}
	return u, err
}

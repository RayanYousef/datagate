// Package ghbridge runs GitHub's own MCP server (github-mcp-server) as a
// child process over stdio, with the owner's GitHub token, and passes tool
// calls to it. The token is kept on this computer only, in a
// secretstore.Store (encrypted with Windows DPAPI on Windows).
package ghbridge

import "github.com/RayanYousef/datagate/internal/secretstore"

// TokenStore keeps the GitHub token in one file.
type TokenStore = secretstore.Store

// NewTokenStore returns a store for the token file at path.
func NewTokenStore(path string) *TokenStore { return secretstore.New(path, "GitHub token") }

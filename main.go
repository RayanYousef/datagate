package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/RayanYousef/datagate/filesystemserver"
	"github.com/RayanYousef/datagate/internal/clients"
	"github.com/RayanYousef/datagate/internal/ghbridge"
	"github.com/RayanYousef/datagate/internal/httpserver"
	"github.com/RayanYousef/datagate/internal/oauth"
	"github.com/RayanYousef/datagate/internal/youtrack"
	"github.com/mark3labs/mcp-go/server"
)

const usage = `DataGate: one secret link that gives your AI apps the folders you turn
on, your GitHub account and your YouTrack, with switches in a settings page.

Usage:
  %[1]s <allowed-directory> [additional-directories...]
      Serve the folders over stdio, with full access (as upstream).

  %[1]s serve [flags]
      Serve over streamable HTTP, on one link with the file tools, the
      GitHub tools and the YouTrack tools. What it may reach is set in the settings page. Flags
      (see below).

  %[1]s settings [-settings-addr 127.0.0.1:8091]
      Open the settings page of the running server in its own window
      (Edge or Chrome app window; the default browser if neither is found).

Flags of serve:
`

func main() {
	if len(os.Args) >= 2 && os.Args[1] == "settings" {
		if err := openSettings(os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) >= 2 && os.Args[1] == "serve" {
		if err := serve(os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) < 2 || os.Args[1] == "-h" || os.Args[1] == "--help" {
		fmt.Fprintf(os.Stderr, usage, filepath.Base(os.Args[0]))
		serveFlags(nil).PrintDefaults()
		os.Exit(1)
	}

	fss, err := filesystemserver.NewFilesystemServer(os.Args[1:])
	if err != nil {
		log.Fatalf("Failed to create server: %v", err)
	}
	if err := server.ServeStdio(fss); err != nil {
		log.Fatalf("Server error: %v", err)
	}
}

type serveConfig struct {
	addr, settingsAddr, config, publicURL string
	githubServer, githubToken             string
	youtrackFile                          string
	oauthRedirectHosts                    string
}

func serveFlags(cfg *serveConfig) *flag.FlagSet {
	if cfg == nil {
		cfg = &serveConfig{}
	}
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.StringVar(&cfg.addr, "addr", "127.0.0.1:8090", "address for the MCP endpoint (apps use /mcp/<key>)")
	fs.StringVar(&cfg.settingsAddr, "settings-addr", "127.0.0.1:8091", "address for the settings page; must be a loopback address")
	fs.StringVar(&cfg.config, "config", defaultConfigPath(), "file that stores the link and the switches")
	fs.StringVar(&cfg.publicURL, "public-url", "", "public HTTPS address of the MCP endpoint, like https://name.ngrok-free.app; the settings page shows the link with it")
	fs.StringVar(&cfg.githubServer, "github-server", "", "path of github-mcp-server(.exe); empty looks next to this program, then on PATH")
	fs.StringVar(&cfg.githubToken, "github-token-file", "", "file that keeps the GitHub token (encrypted on Windows); empty means github-token.dat next to the settings file")
	fs.StringVar(&cfg.youtrackFile, "youtrack-file", "", "file that keeps the YouTrack address and token (encrypted on Windows); empty means youtrack.dat next to the settings file")
	fs.StringVar(&cfg.oauthRedirectHosts, "oauth-redirect-hosts", "", "extra https hosts, comma-separated, that apps signing in with OAuth may be sent back to (Gemini, Claude and ChatGPT are allowed already)")
	return fs
}

func defaultConfigPath() string {
	exe, err := os.Executable()
	if err != nil {
		return "sessions.json"
	}
	return filepath.Join(filepath.Dir(exe), "sessions.json")
}

func serve(args []string) error {
	var cfg serveConfig
	if err := serveFlags(&cfg).Parse(args); err != nil {
		return err
	}
	if err := httpserver.RequireLoopback(cfg.settingsAddr); err != nil {
		return err
	}

	store, err := clients.Open(cfg.config)
	if err != nil {
		return fmt.Errorf("cannot open %s: %w", cfg.config, err)
	}
	tracker := clients.NewTracker()
	oauthSrv, err := oauth.Open(filepath.Join(filepath.Dir(store.Path()), "oauth.json"), store, splitList(cfg.oauthRedirectHosts))
	if err != nil {
		return fmt.Errorf("cannot open the OAuth sign-ins: %w", err)
	}

	mcpLn, err := net.Listen("tcp", cfg.addr)
	if err != nil {
		return fmt.Errorf("MCP endpoint: %w", err)
	}
	settingsLn, err := net.Listen("tcp", cfg.settingsAddr)
	if err != nil {
		mcpLn.Close()
		return fmt.Errorf("settings page: %w", err)
	}

	// The MCP handler is served directly, without a ServeMux: a mux would
	// answer some keyless paths (like /mcp/../x) with a redirect instead of
	// a plain 404. Served paths: /mcp/<known-key> (and /github/<known-key>,
	// the GitHub links of older versions, which now reach the same tools);
	// the key-less /mcp and /github for apps that sign in with OAuth (a
	// token is required); and the OAuth endpoints. Anything else is a 404.
	tokenPath := cfg.githubToken
	if tokenPath == "" {
		tokenPath = filepath.Join(filepath.Dir(store.Path()), "github-token.dat")
	}
	ghMgr := ghbridge.NewManager(ghbridge.NewTokenStore(tokenPath), cfg.githubServer, os.Stderr)
	gh := httpserver.NewGitHub(store, ghMgr)
	defer gh.Stop()
	ytPath := cfg.youtrackFile
	if ytPath == "" {
		ytPath = filepath.Join(filepath.Dir(store.Path()), "youtrack.dat")
	}
	yt := httpserver.NewYouTrack(store, youtrack.NewSettings(ytPath))
	gateway := httpserver.NewMCPHandler(store, tracker, gh, yt)
	go yt.Refresh(context.Background())
	go func() {
		ghMgr.RefreshLogin(context.Background())
		if err := gh.Reload(context.Background()); err != nil {
			log.Printf("GitHub: %v", err)
		}
	}()

	viaOAuth := oauthSrv.Protect(httpserver.OAuthMCPPath, httpserver.MCPPathPrefix, gateway)
	viaOAuthOld := oauthSrv.Protect(httpserver.OAuthGitHubPath, httpserver.MCPPathPrefix, gateway)
	mcpHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case p == httpserver.OAuthMCPPath || p == httpserver.MCPPathPrefix:
			viaOAuth.ServeHTTP(w, r)
		case p == httpserver.OAuthGitHubPath || p == httpserver.GitHubPathPrefix:
			viaOAuthOld.ServeHTTP(w, r)
		case oauth.Handles(p):
			oauthSrv.ServeHTTP(w, r)
		default:
			gateway.ServeHTTP(w, r)
		}
	})
	mcpSrv := &http.Server{Handler: mcpHandler, ReadHeaderTimeout: 10 * time.Second}

	mcpBase := "http://" + mcpLn.Addr().String()
	if cfg.publicURL != "" {
		u, err := url.Parse(cfg.publicURL)
		if err != nil || u.Scheme != "https" || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" {
			return fmt.Errorf("-public-url must be an https:// address with no path, like https://name.ngrok-free.app")
		}
		mcpBase = "https://" + u.Host
	}
	settingsSrv := &http.Server{
		Handler:           httpserver.NewSettingsHandler(store, tracker, httpserver.SettingsOptions{MCPBaseURL: mcpBase, GitHub: gh, YouTrack: yt, OAuth: oauthSrv, Changed: gateway.ToolsChanged}),
		ReadHeaderTimeout: 10 * time.Second,
	}

	log.Printf("DataGate")
	log.Printf("settings file:  %s", store.Path())
	log.Printf("settings page:  http://%s/", settingsLn.Addr())
	log.Printf("link:           %s%s<key> (files, GitHub and YouTrack; the settings page shows the whole link)", mcpBase, httpserver.MCPPathPrefix)
	log.Printf("GitHub token file: %s", tokenPath)
	log.Printf("YouTrack settings file: %s", ytPath)
	log.Printf("OAuth sign-in (Gemini): %s%s (sign-ins: %s)", mcpBase, httpserver.OAuthMCPPath, oauthSrv.Path())
	if host, _, _ := net.SplitHostPort(cfg.addr); httpserver.RequireLoopback(cfg.addr) != nil {
		log.Printf("note: the MCP endpoint listens on %q, which other computers may reach", host)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	errc := make(chan error, 2)
	go func() { errc <- mcpSrv.Serve(mcpLn) }()
	go func() { errc <- settingsSrv.Serve(settingsLn) }()

	select {
	case <-ctx.Done():
		log.Print("shutting down")
	case err = <-errc:
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = mcpSrv.Shutdown(shutdownCtx)
	_ = settingsSrv.Shutdown(shutdownCtx)
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// splitList splits a comma-separated flag value, dropping empty items.
func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

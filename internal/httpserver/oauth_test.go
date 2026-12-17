package httpserver

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RayanYousef/datagate/internal/clients"
	"github.com/RayanYousef/datagate/internal/oauth"
)

func TestSettingsMakeAndRemoveOAuthApp(t *testing.T) {
	dir := t.TempDir()
	store, err := clients.Open(filepath.Join(dir, "sessions.json"))
	if err != nil {
		t.Fatal(err)
	}
	o, err := oauth.Open(filepath.Join(dir, "oauth.json"), store, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := NewSettingsHandler(store, clients.NewTracker(), SettingsOptions{MCPBaseURL: "https://pc.example.ts.net", OAuth: o})

	if rec := do(h, http.MethodPost, "/api/oauth/apps", `{"name":"x","redirectUris":["javascript:alert(1)"]}`, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad redirect: %d %s", rec.Code, rec.Body)
	}
	// Another site's page cannot make one.
	if rec := do(h, http.MethodPost, "/api/oauth/apps", `{"name":"x","redirectUris":["https://a.example/cb"]}`, func(r *http.Request) {
		r.Header.Set("Origin", "https://evil.example")
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("other origin: %d", rec.Code)
	}

	rec := do(h, http.MethodPost, "/api/oauth/apps", `{"name":"Gemini","redirectUris":["https://oauth-redirect.googleusercontent.com/r/x"]}`, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	var made struct{ ClientID, ClientSecret string }
	json.Unmarshal(rec.Body.Bytes(), &made)
	if !strings.HasPrefix(made.ClientID, "sfm-app-") || !strings.HasPrefix(made.ClientSecret, "sfm_cs_") {
		t.Fatalf("made = %s", rec.Body)
	}

	rec = do(h, http.MethodGet, "/api/state", "", nil)
	if strings.Contains(rec.Body.String(), made.ClientSecret) || !strings.Contains(rec.Body.String(), made.ClientID) {
		t.Fatalf("state: %s", rec.Body)
	}
	if rec := do(h, http.MethodDelete, "/api/oauth/apps/"+made.ClientID, "", nil); rec.Code != http.StatusNoContent {
		t.Fatalf("remove: %d %s", rec.Code, rec.Body)
	}
	if len(o.Overview()) != 0 {
		t.Fatal("app still listed")
	}
}

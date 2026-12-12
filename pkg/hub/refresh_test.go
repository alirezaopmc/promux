package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alirezaopmc/promux/pkg/auth"
)

func TestRefreshProfilesAllSyncsHubActiveAndFlagsRevokedProfiles(t *testing.T) {
	mockOAuth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("refresh_token") == "ref-beta" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "alpha-new", "expires_in": 3600, "token_type": "Bearer"})
	}))
	defer mockOAuth.Close()
	t.Setenv("PROMUX_OAUTH_TOKEN_URL", mockOAuth.URL)
	t.Setenv("PROMUX_OAUTH_CLIENT_ID", "test-client-id")
	t.Setenv("PROMUX_OAUTH_CLIENT_SECRET", "test-client-secret")

	store, _, hubTokenPath, _ := setupHubTestEnv(t)
	future := time.Now().UTC().Add(time.Hour)

	alphaEmail := "alpha@example.com"
	if _, err := store.SaveProfileFromTokenBytes("alpha",
		makeTestTokenJSON(t, "alpha-old", "ref-alpha", alphaEmail, future, ""),
		&alphaEmail, nil, "PRO", false, true); err != nil {
		t.Fatalf("save alpha failed: %v", err)
	}
	betaEmail := "beta@example.com"
	if _, err := store.SaveProfileFromTokenBytes("beta",
		makeTestTokenJSON(t, "beta-old", "ref-beta", betaEmail, future, ""),
		&betaEmail, nil, "STANDARD", false, false); err != nil {
		t.Fatalf("save beta failed: %v", err)
	}

	// Hub live token holds alpha with the same refresh token but an earlier expiry, so it does not
	// overwrite the vault copy; writer_id must survive the Hub refresh.
	if err := os.MkdirAll(filepath.Dir(hubTokenPath), 0755); err != nil {
		t.Fatal(err)
	}
	live := makeTestTokenJSON(t, "alpha-old", "ref-alpha", alphaEmail, time.Now().UTC().Add(30*time.Minute), "w-9")
	if err := os.WriteFile(hubTokenPath, live, 0600); err != nil {
		t.Fatal(err)
	}

	results, err := RefreshProfiles(context.Background(), store, nil)
	if err == nil || !strings.Contains(err.Error(), "promux hub save beta") {
		t.Fatalf("expected joined error mentioning 'promux hub save beta', got %v", err)
	}
	if len(results) != 2 || results[0].Profile != "alpha" || results[1].Profile != "beta" {
		t.Fatalf("unexpected results ordering: %+v", results)
	}
	if !results[0].Refreshed || results[0].Error != "" || results[0].Revoked {
		t.Fatalf("expected alpha refreshed cleanly, got %+v", results[0])
	}
	if results[1].Refreshed || !results[1].Revoked || results[1].Error == "" {
		t.Fatalf("expected beta revoked, got %+v", results[1])
	}
	if !errors.Is(err, auth.ErrTokenRevoked) {
		t.Fatalf("expected joined error to wrap ErrTokenRevoked, got %v", err)
	}

	hubData, err := auth.ReadTokenData(hubTokenPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := auth.ExtractAccessToken(hubData); got != "alpha-new" {
		t.Fatalf("expected hub live token synced with refreshed alpha access token, got %q", got)
	}
	if got, _ := hubData["writer_id"].(string); got != "w-9" {
		t.Fatalf("expected writer_id w-9 preserved, got %q", got)
	}

	// Named refresh of only the revoked profile still reports the revocation.
	named, err := RefreshProfiles(context.Background(), store, []string{"beta"})
	if err == nil || len(named) != 1 || !named[0].Revoked {
		t.Fatalf("expected named beta refresh to report revocation, got %+v err=%v", named, err)
	}

	st, err := Status(store)
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if len(st.Profiles) != 2 {
		t.Fatalf("expected 2 profiles in status, got %+v", st.Profiles)
	}
	byName := map[string]int{}
	for i, p := range st.Profiles {
		byName[p.Name] = i
	}
	alpha := st.Profiles[byName["alpha"]]
	beta := st.Profiles[byName["beta"]]
	if !alpha.HubActive || alpha.RefreshRevokedAt != nil || alpha.AccessExpired || alpha.Email != alphaEmail {
		t.Fatalf("unexpected alpha status: %+v", alpha)
	}
	if beta.HubActive || beta.RefreshRevokedAt == nil {
		t.Fatalf("expected beta flagged as revoked and not hub active: %+v", beta)
	}
}

func TestStatusProfilesReportExpiredAndMissingTokens(t *testing.T) {
	store, _, _, _ := setupHubTestEnv(t)
	expired := time.Now().UTC().Add(-time.Hour)
	if _, err := store.SaveProfileFromTokenBytes("stale",
		makeTestTokenJSON(t, "acc", "ref", "stale@example.com", expired, ""),
		nil, nil, "STANDARD", false, false); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveProfileFromTokenBytes("gone",
		makeTestTokenJSON(t, "acc", "ref", "", expired, ""),
		nil, nil, "STANDARD", false, false); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(store.TokenPath("gone")); err != nil {
		t.Fatal(err)
	}

	st, err := Status(store)
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	flags := map[string]struct{ expired, missing bool }{}
	for _, p := range st.Profiles {
		flags[p.Name] = struct{ expired, missing bool }{p.AccessExpired, p.TokenMissing}
	}
	if !flags["stale"].expired || flags["stale"].missing {
		t.Fatalf("expected stale profile expired, got %+v", flags["stale"])
	}
	if !flags["gone"].missing {
		t.Fatalf("expected gone profile token missing, got %+v", flags["gone"])
	}
}

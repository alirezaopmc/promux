package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alirezaopmc/promux/pkg/hub"
)

func setupHubRefreshCLI(t *testing.T) {
	t.Helper()
	mockOAuth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("refresh_token") == "ref-dead" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "renewed-acc", "expires_in": 3600, "token_type": "Bearer"})
	}))
	t.Cleanup(mockOAuth.Close)
	t.Setenv("PROMUX_OAUTH_TOKEN_URL", mockOAuth.URL)
	t.Setenv("PROMUX_OAUTH_CLIENT_ID", "id")
	t.Setenv("PROMUX_OAUTH_CLIENT_SECRET", "secret")
	// Keep the headless agy fallback from running a real binary during tests.
	t.Setenv("PATH", t.TempDir())

	setupHubCLITestEnv(t)
	store := GetStorage()
	future := time.Now().UTC().Add(time.Hour)
	okEmail := "ok@example.com"
	if _, err := store.SaveProfileFromTokenBytes("ok-profile", makeHubTestTokenJSON(t, "ok-old", "ref-ok", okEmail, future, ""), &okEmail, nil, "PRO", false, false); err != nil {
		t.Fatal(err)
	}
	deadEmail := "dead@example.com"
	if _, err := store.SaveProfileFromTokenBytes("dead-profile", makeHubTestTokenJSON(t, "dead-old", "ref-dead", deadEmail, future, ""), &deadEmail, nil, "STANDARD", false, false); err != nil {
		t.Fatal(err)
	}
}

func TestCLIHubRefreshArgumentValidation(t *testing.T) {
	setupHubRefreshCLI(t)

	if _, _, err := executeCommandStreams("hub", "refresh"); err == nil || !strings.Contains(err.Error(), "--all") {
		t.Fatalf("expected error asking for a name or --all, got %v", err)
	}
	if _, _, err := executeCommandStreams("hub", "refresh", "ok-profile", "--all"); err == nil {
		t.Fatal("expected error when both a name and --all are given")
	}
}

func TestCLIHubRefreshNamedAndAllHumanOutput(t *testing.T) {
	setupHubRefreshCLI(t)

	out, _, err := executeCommandStreams("hub", "refresh", "ok-profile")
	if err != nil {
		t.Fatalf("hub refresh ok-profile failed: %v (out: %q)", err, out)
	}
	if !strings.Contains(out, "✓ Refreshed 'ok-profile'") {
		t.Fatalf("unexpected output: %q", out)
	}

	out, _, err = executeCommandStreams("hub", "refresh", "--all")
	if err == nil || !strings.Contains(err.Error(), "1 of 2 profile(s) failed to refresh") {
		t.Fatalf("expected summary error for one failed profile, got %v", err)
	}
	if !strings.Contains(out, "✓ Refreshed 'ok-profile'") || !strings.Contains(out, "✗ dead-profile") {
		t.Fatalf("unexpected --all output: %q", out)
	}
}

func TestCLIHubRefreshAllJSONAndStatusFlagsRevoked(t *testing.T) {
	setupHubRefreshCLI(t)

	out, _, err := executeCommandStreams("hub", "refresh", "--all", "--json")
	if err == nil {
		t.Fatal("expected non-nil error when a profile is revoked")
	}
	var results []hub.ProfileRefreshResult
	if jerr := json.Unmarshal([]byte(out), &results); jerr != nil {
		t.Fatalf("unmarshal refresh JSON failed: %v (raw: %q)", jerr, out)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %+v", results)
	}
	revoked := false
	for _, r := range results {
		if r.Profile == "dead-profile" && r.Revoked {
			revoked = true
		}
	}
	if !revoked {
		t.Fatalf("expected dead-profile revoked in JSON, got %+v", results)
	}

	statusOut, _, err := executeCommandStreams("hub", "status")
	if err != nil {
		t.Fatalf("hub status failed: %v", err)
	}
	if !strings.Contains(statusOut, "Saved Profiles:") || !strings.Contains(statusOut, "re-login needed") {
		t.Fatalf("expected status to flag re-login for dead-profile, got:\n%s", statusOut)
	}

	jsonOut, _, err := executeCommandStreams("hub", "status", "--json")
	if err != nil {
		t.Fatalf("hub status --json failed: %v", err)
	}
	var st hub.StatusResult
	if err := json.Unmarshal([]byte(jsonOut), &st); err != nil {
		t.Fatalf("unmarshal status JSON failed: %v", err)
	}
	for _, p := range st.Profiles {
		if p.Name == "dead-profile" && p.RefreshRevokedAt == nil {
			t.Fatalf("expected refresh_revoked_at in status JSON for dead-profile: %+v", p)
		}
	}
}

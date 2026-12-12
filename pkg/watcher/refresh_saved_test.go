package watcher

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alirezaopmc/promux/pkg/auth"
	"github.com/alirezaopmc/promux/pkg/models"
	"github.com/alirezaopmc/promux/pkg/storage"
)

func TestRefreshSavedTokensRenewsExpiredStandbyProfiles(t *testing.T) {
	var calls atomic.Int32
	mockOAuth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_ = r.ParseForm()
		if r.Form.Get("refresh_token") != "ref-stale" {
			http.Error(w, "unexpected refresh token", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "stale-new", "expires_in": 3600, "token_type": "Bearer"})
	}))
	defer mockOAuth.Close()
	t.Setenv("PROMUX_OAUTH_TOKEN_URL", mockOAuth.URL)
	t.Setenv("PROMUX_OAUTH_CLIENT_ID", "id")
	t.Setenv("PROMUX_OAUTH_CLIENT_SECRET", "secret")

	store := storage.New(t.TempDir(), t.TempDir())
	future := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	past := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)

	freshJSON := []byte(`{"token": {"access_token": "fresh-acc", "refresh_token": "ref-fresh", "expiry": "` + future + `"}}`)
	staleJSON := []byte(`{"token": {"access_token": "old", "refresh_token": "ref-stale", "expiry": "` + past + `"}}`)
	if _, err := store.SaveProfileFromTokenBytes("fresh", freshJSON, nil, nil, "STANDARD", false, false); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveProfileFromTokenBytes("stale", staleJSON, nil, nil, "STANDARD", false, false); err != nil {
		t.Fatal(err)
	}
	// A profile already flagged as revoked must not be retried on every tick.
	revokedJSON := []byte(`{"token": {"access_token": "old", "refresh_token": "ref-revoked", "expiry": "` + past + `"}}`)
	if _, err := store.SaveProfileFromTokenBytes("revoked", revokedJSON, nil, nil, "STANDARD", false, false); err != nil {
		t.Fatal(err)
	}
	revokedAt := time.Now().UTC().Add(-time.Hour)
	if err := store.Transaction(context.Background(), func(state *models.State) error {
		state.Accounts["revoked"].RefreshRevokedAt = &revokedAt
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	w := NewLogWatcher(store, nil, t.TempDir())
	w.refreshSavedTokens(context.Background())

	if got := calls.Load(); got != 1 {
		t.Fatalf("expected exactly one OAuth refresh (expired profile only), got %d", got)
	}
	staleData, err := auth.ReadTokenData(store.TokenPath("stale"))
	if err != nil {
		t.Fatal(err)
	}
	if got := auth.ExtractAccessToken(staleData); got != "stale-new" {
		t.Fatalf("expected stale profile renewed, got %q", got)
	}
	freshData, err := auth.ReadTokenData(store.TokenPath("fresh"))
	if err != nil {
		t.Fatal(err)
	}
	if got := auth.ExtractAccessToken(freshData); got != "fresh-acc" {
		t.Fatalf("expected fresh profile untouched, got %q", got)
	}
}

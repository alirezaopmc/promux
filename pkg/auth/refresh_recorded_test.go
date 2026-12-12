package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/alirezaopmc/promux/pkg/models"
	"github.com/alirezaopmc/promux/pkg/storage"
)

func TestRefreshAccountTokenRecordedMarksRevokedAndClearsOnSuccess(t *testing.T) {
	mockOAuth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("refresh_token") == "ref-dead" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "acc-new", "expires_in": 3600, "token_type": "Bearer"})
	}))
	defer mockOAuth.Close()
	t.Setenv("PROMUX_OAUTH_TOKEN_URL", mockOAuth.URL)
	t.Setenv("PROMUX_OAUTH_CLIENT_ID", "id")
	t.Setenv("PROMUX_OAUTH_CLIENT_SECRET", "secret")

	promuxDir := t.TempDir()
	geminiDir := t.TempDir()
	store := storage.New(promuxDir, geminiDir)
	expired := `{"token": {"access_token": "old", "refresh_token": "ref-dead", "expiry": "2020-01-01T00:00:00Z"}}`
	if _, err := store.SaveProfileFromTokenBytes("alpha", []byte(expired), nil, nil, "STANDARD", false, false); err != nil {
		t.Fatal(err)
	}

	_, err := RefreshAccountTokenRecorded(context.Background(), store, "alpha", true)
	if !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("expected ErrTokenRevoked, got %v", err)
	}
	state, err := store.LoadState()
	if err != nil {
		t.Fatal(err)
	}
	if state.Accounts["alpha"].RefreshRevokedAt == nil {
		t.Fatal("expected RefreshRevokedAt to be recorded after invalid_grant")
	}

	// A fresh, valid refresh token clears the recorded revocation.
	valid := `{"token": {"access_token": "old", "refresh_token": "ref-ok", "expiry": "2020-01-01T00:00:00Z"}}`
	if err := os.WriteFile(store.TokenPath("alpha"), []byte(valid), 0600); err != nil {
		t.Fatal(err)
	}
	refreshed, err := RefreshAccountTokenRecorded(context.Background(), store, "alpha", true)
	if err != nil || !refreshed {
		t.Fatalf("expected successful refresh, got refreshed=%v err=%v", refreshed, err)
	}
	state, err = store.LoadState()
	if err != nil {
		t.Fatal(err)
	}
	if state.Accounts["alpha"].RefreshRevokedAt != nil {
		t.Fatalf("expected RefreshRevokedAt cleared after successful refresh, got %v", state.Accounts["alpha"].RefreshRevokedAt)
	}
}

func TestRefreshAccountTokenRecordedDoesNotClearWhenTokenStillValid(t *testing.T) {
	promuxDir := t.TempDir()
	geminiDir := t.TempDir()
	store := storage.New(promuxDir, geminiDir)
	future := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	valid := `{"token": {"access_token": "still-good", "refresh_token": "ref-x", "expiry": "` + future + `"}}`
	if _, err := store.SaveProfileFromTokenBytes("alpha", []byte(valid), nil, nil, "STANDARD", false, false); err != nil {
		t.Fatal(err)
	}
	revokedAt := time.Now().UTC().Add(-time.Minute)
	if err := store.Transaction(context.Background(), func(state *models.State) error {
		state.Accounts["alpha"].RefreshRevokedAt = &revokedAt
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	refreshed, err := RefreshAccountTokenRecorded(context.Background(), store, "alpha", false)
	if err != nil || refreshed {
		t.Fatalf("expected no-op for valid token, got refreshed=%v err=%v", refreshed, err)
	}
	state, err := store.LoadState()
	if err != nil {
		t.Fatal(err)
	}
	if state.Accounts["alpha"].RefreshRevokedAt == nil {
		t.Fatal("a no-op check must not clear a previously recorded revocation")
	}
}

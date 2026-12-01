package storage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/alirezaopmc/promux/pkg/models"
)

func setupTestStorage(t *testing.T) (*StorageEngine, string, string) {
	promuxDir := t.TempDir()
	geminiDir := t.TempDir()

	liveToken := filepath.Join(geminiDir, "antigravity-oauth-token")
	if err := os.WriteFile(liveToken, []byte(`{"access_token": "token-initial"}`), 0600); err != nil {
		t.Fatalf("failed to write live token: %v", err)
	}

	storage := New(promuxDir, geminiDir)
	return storage, promuxDir, geminiDir
}

func TestStorageSaveAndSwitchProfile(t *testing.T) {
	storage, _, geminiDir := setupTestStorage(t)

	email1 := "user1@example.com"
	proj1 := "proj-1"
	acct1, err := storage.SaveProfile("alpha", &email1, &proj1, "STANDARD")
	if err != nil {
		t.Fatalf("failed to save profile alpha: %v", err)
	}
	if acct1.Name != "alpha" {
		t.Fatalf("expected name alpha, got %s", acct1.Name)
	}

	state, err := storage.LoadState()
	if err != nil {
		t.Fatalf("failed to load state: %v", err)
	}
	if state.Active == nil || *state.Active != "alpha" {
		t.Fatalf("expected active profile 'alpha', got %v", state.Active)
	}

	// Update live token to pretend another login occurred
	liveToken := filepath.Join(geminiDir, "antigravity-oauth-token")
	if err := os.WriteFile(liveToken, []byte(`{"access_token": "token-beta"}`), 0600); err != nil {
		t.Fatalf("failed to overwrite live token: %v", err)
	}

	email2 := "user2@example.com"
	_, err = storage.SaveProfile("beta", &email2, nil, "PRO")
	if err != nil {
		t.Fatalf("failed to save profile beta: %v", err)
	}

	// Switch back to alpha
	if err := storage.SwitchProfile("alpha"); err != nil {
		t.Fatalf("failed to switch to alpha: %v", err)
	}

	// Check that live token was restored to token-initial
	content, err := os.ReadFile(liveToken)
	if err != nil {
		t.Fatalf("failed to read live token: %v", err)
	}
	if string(content) != `{"access_token": "token-initial"}` {
		t.Fatalf("unexpected token content after switch: %s", string(content))
	}

	active, err := storage.GetActiveProfile()
	if err != nil || active == nil || active.Name != "alpha" {
		t.Fatalf("expected active profile alpha, got %v", active)
	}
}

func TestStorageRemoveProfile(t *testing.T) {
	storage, _, _ := setupTestStorage(t)

	_, err := storage.SaveProfile("gamma", nil, nil, "STANDARD")
	if err != nil {
		t.Fatalf("failed to save gamma: %v", err)
	}

	if err := storage.RemoveProfile("gamma"); err != nil {
		t.Fatalf("failed to remove gamma: %v", err)
	}

	state, err := storage.LoadState()
	if err != nil {
		t.Fatalf("failed to load state: %v", err)
	}
	if _, ok := state.Accounts["gamma"]; ok {
		t.Fatalf("gamma was not removed from state")
	}
	if state.Active != nil {
		t.Fatalf("expected nil active profile, got %v", state.Active)
	}
}

func TestStorageTransactionRollback(t *testing.T) {
	storage, _, _ := setupTestStorage(t)

	_, _ = storage.SaveProfile("delta", nil, nil, "STANDARD")

	boomErr := errors.New("something went wrong")
	err := storage.Transaction(context.Background(), func(state *models.State) error {
		delete(state.Accounts, "delta")
		return boomErr
	})

	if !errors.Is(err, boomErr) {
		t.Fatalf("expected boomErr, got %v", err)
	}

	// State on disk should still contain delta
	state, err := storage.LoadState()
	if err != nil {
		t.Fatalf("failed to load state: %v", err)
	}
	if _, ok := state.Accounts["delta"]; !ok {
		t.Fatalf("transaction was not rolled back!")
	}
}

func TestStorageConcurrentTransactions(t *testing.T) {
	storage, _, _ := setupTestStorage(t)

	var wg sync.WaitGroup
	workers := 8
	iterations := 10

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				_ = storage.Transaction(context.Background(), func(state *models.State) error {
					name := "worker-account"
					acct, ok := state.Accounts[name]
					if !ok {
						acct = &models.AccountMeta{Name: name, Enabled: true}
						state.Accounts[name] = acct
					}
					acct.PlanType = "UPDATED"
					return nil
				})
			}
		}(i)
	}

	wg.Wait()
	state, err := storage.LoadState()
	if err != nil {
		t.Fatalf("failed to load state: %v", err)
	}
	if _, ok := state.Accounts["worker-account"]; !ok {
		t.Fatalf("worker-account missing from state")
	}
}

func TestStorageHubActiveAndRemoveClearsHubActive(t *testing.T) {
	storage, _, _ := setupTestStorage(t)

	email := "hub@example.com"
	acct, err := storage.SaveProfileFromTokenBytes(
		"hub-acct",
		[]byte(`{"token":{"access_token":"a","refresh_token":"r"}}`),
		&email,
		nil,
		"STANDARD",
		false,
		true,
	)
	if err != nil {
		t.Fatalf("SaveProfileFromTokenBytes failed: %v", err)
	}
	if acct.Name != "hub-acct" {
		t.Fatalf("unexpected name: %s", acct.Name)
	}

	state, _ := storage.LoadState()
	if state.Active != nil {
		t.Fatalf("expected CLI Active nil when setCLIActive=false, got %v", *state.Active)
	}
	if state.HubActive == nil || *state.HubActive != "hub-acct" {
		t.Fatalf("expected HubActive 'hub-acct', got %v", state.HubActive)
	}

	hubActive, err := storage.GetHubActiveProfile()
	if err != nil || hubActive == nil || hubActive.Name != "hub-acct" {
		t.Fatalf("GetHubActiveProfile failed: %v %v", hubActive, err)
	}

	// RemoveProfile must clear HubActive as well as Active
	if err := storage.RemoveProfile("hub-acct"); err != nil {
		t.Fatalf("RemoveProfile failed: %v", err)
	}
	state, _ = storage.LoadState()
	if state.HubActive != nil {
		t.Fatalf("expected HubActive nil after removal, got %v", *state.HubActive)
	}
}

func TestStorageGetHubActiveAndTokenByteEdgeCases(t *testing.T) {
	storage, _, _ := setupTestStorage(t)

	// Nil HubActive returns nil, nil
	hubActive, err := storage.GetHubActiveProfile()
	if err != nil || hubActive != nil {
		t.Fatalf("expected nil, nil when HubActive unset, got %v, %v", hubActive, err)
	}

	// Save with setCLIActive=true, setHubActive=false, empty planType defaults to STANDARD
	email := "first@example.com"
	proj := "proj-123"
	firstAcct, err := storage.SaveProfileFromTokenBytes(
		"acct-1",
		[]byte(`{"token":{"access_token":"t1"}}`),
		&email,
		&proj,
		"",
		true,
		false,
	)
	if err != nil {
		t.Fatalf("SaveProfileFromTokenBytes failed: %v", err)
	}
	if firstAcct.PlanType != "STANDARD" {
		t.Fatalf("expected default planType STANDARD, got %s", firstAcct.PlanType)
	}

	// Verify token file permissions are 0600 (Unix only)
	tokenPath := filepath.Join(storage.AccountsDir, "acct-1", "antigravity-oauth-token")
	info, err := os.Stat(tokenPath)
	if err != nil {
		t.Fatalf("stat token file failed: %v", err)
	}
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != 0600 {
			t.Fatalf("expected token file mode 0600, got %o", perm)
		}
	}

	// Re-save with nil email/projectID preserves existing metadata and SavedAt
	reSaved, err := storage.SaveProfileFromTokenBytes(
		"acct-1",
		[]byte(`{"token":{"access_token":"t2"}}`),
		nil,
		nil,
		"PRO",
		true,
		false,
	)
	if err != nil {
		t.Fatalf("re-save failed: %v", err)
	}
	if reSaved.Email == nil || *reSaved.Email != email {
		t.Fatalf("expected preserved email %s, got %v", email, reSaved.Email)
	}
	if reSaved.ProjectID == nil || *reSaved.ProjectID != proj {
		t.Fatalf("expected preserved projectID %s, got %v", proj, reSaved.ProjectID)
	}
	if reSaved.SavedAt == nil || !reSaved.SavedAt.Equal(*firstAcct.SavedAt) {
		t.Fatalf("expected preserved SavedAt %v, got %v", firstAcct.SavedAt, reSaved.SavedAt)
	}

	// SaveProfileFromTokenBytes with setHubActive=true updates HubActive without altering CLI Active
	if _, err := storage.SaveProfileFromTokenBytes(
		"acct-1",
		[]byte(`{"token":{"access_token":"t3"}}`),
		nil,
		nil,
		"PRO",
		false,
		true,
	); err != nil {
		t.Fatalf("SaveProfileFromTokenBytes(setHubActive=true) failed: %v", err)
	}
	state, err := storage.LoadState()
	if err != nil {
		t.Fatalf("LoadState failed: %v", err)
	}
	if state.Active == nil || *state.Active != "acct-1" {
		t.Fatalf("expected Active 'acct-1', got %v", state.Active)
	}
	if state.HubActive == nil || *state.HubActive != "acct-1" {
		t.Fatalf("expected HubActive 'acct-1', got %v", state.HubActive)
	}
}

func TestStorageValidateProfileNameRejectedAcrossOperations(t *testing.T) {
	store, _, _ := setupTestStorage(t)

	invalidNames := []string{"", ".", "..", "../escape", "a/b", `a\b`, "-flag", ".hidden", "bad name", "bad\nname"}
	for _, bad := range invalidNames {
		if err := ValidateProfileName(bad); !errors.Is(err, ErrInvalidProfileName) {
			t.Errorf("ValidateProfileName(%q) = %v, want ErrInvalidProfileName", bad, err)
		}
		if _, err := store.SaveProfile(bad, nil, nil, "STANDARD"); !errors.Is(err, ErrInvalidProfileName) {
			t.Errorf("SaveProfile(%q) = %v, want ErrInvalidProfileName", bad, err)
		}
		if err := store.SwitchProfile(bad); !errors.Is(err, ErrInvalidProfileName) {
			t.Errorf("SwitchProfile(%q) = %v, want ErrInvalidProfileName", bad, err)
		}
		if err := store.RemoveProfile(bad); !errors.Is(err, ErrInvalidProfileName) {
			t.Errorf("RemoveProfile(%q) = %v, want ErrInvalidProfileName", bad, err)
		}
		if _, err := store.SaveProfileFromTokenBytes(bad, []byte(`{}`), nil, nil, "", false, false); !errors.Is(err, ErrInvalidProfileName) {
			t.Errorf("SaveProfileFromTokenBytes(%q) = %v, want ErrInvalidProfileName", bad, err)
		}
		if _, err := store.GetProfile(bad); !errors.Is(err, ErrInvalidProfileName) {
			t.Errorf("GetProfile(%q) = %v, want ErrInvalidProfileName", bad, err)
		}
	}

	// Valid profile names including email-style and underscores/hyphens must succeed
	for _, good := range []string{"alpha", "my-profile_1", "user@example.com"} {
		if err := ValidateProfileName(good); err != nil {
			t.Errorf("ValidateProfileName(%q) unexpected error: %v", good, err)
		}
	}
}

func TestStorageLoadStateDoesNotSwallowCorruptJSON(t *testing.T) {
	store, promuxDir, _ := setupTestStorage(t)
	if err := os.MkdirAll(promuxDir, 0700); err != nil {
		t.Fatal(err)
	}
	corrupt := []byte(`{"active": "alpha", "accounts": {BROKEN`)
	if err := os.WriteFile(store.StateFile, corrupt, 0600); err != nil {
		t.Fatal(err)
	}

	if _, err := store.LoadState(); err == nil {
		t.Fatal("expected LoadState to fail on corrupt JSON, got nil")
	}

	// Transaction must fail rather than overwriting corrupt state.json with empty state
	err := store.Transaction(context.Background(), func(state *models.State) error {
		return nil
	})
	if err == nil {
		t.Fatal("expected Transaction to fail when state.json is corrupt")
	}
	after, _ := os.ReadFile(store.StateFile)
	if string(after) != string(corrupt) {
		t.Fatalf("corrupt state.json was modified/wiped: %q", string(after))
	}
}

func TestStorageDirectoryPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix permissions check")
	}
	root := t.TempDir()
	promuxDir := filepath.Join(root, "promux")
	geminiDir := filepath.Join(root, "gemini")
	if err := os.MkdirAll(geminiDir, 0700); err != nil {
		t.Fatal(err)
	}
	liveToken := filepath.Join(geminiDir, "antigravity-oauth-token")
	if err := os.WriteFile(liveToken, []byte(`{"access_token": "token-perm"}`), 0600); err != nil {
		t.Fatal(err)
	}
	store := New(promuxDir, geminiDir)

	if _, err := store.SaveProfile("perm-check", nil, nil, "STANDARD"); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{promuxDir, store.AccountsDir, filepath.Join(store.AccountsDir, "perm-check")} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0700 {
			t.Errorf("expected dir %s mode 0700, got %o", dir, perm)
		}
	}
}

func TestStorageHandlesNilAccountMetaEntries(t *testing.T) {
	store, promuxDir, _ := setupTestStorage(t)
	if err := os.MkdirAll(promuxDir, 0700); err != nil {
		t.Fatal(err)
	}
	rawState := []byte(`{"active":"ghost","hub_active":"ghost","accounts":{"ghost":null}}`)
	if err := os.WriteFile(store.StateFile, rawState, 0600); err != nil {
		t.Fatal(err)
	}

	active, err := store.GetActiveProfile()
	if err != nil || active != nil {
		t.Fatalf("expected nil, nil from GetActiveProfile on nil entry, got %v, %v", active, err)
	}
	hubActive, err := store.GetHubActiveProfile()
	if err != nil || hubActive != nil {
		t.Fatalf("expected nil, nil from GetHubActiveProfile on nil entry, got %v, %v", hubActive, err)
	}
	if _, err := store.GetProfile("ghost"); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("expected ErrAccountNotFound from GetProfile on nil entry, got %v", err)
	}
	if err := store.SwitchProfile("ghost"); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("expected ErrAccountNotFound from SwitchProfile on nil entry, got %v", err)
	}

	saved, err := store.SaveProfileFromTokenBytes("ghost", []byte(`{"access_token":"x"}`), nil, nil, "", false, false)
	if err != nil {
		t.Fatalf("SaveProfileFromTokenBytes over nil entry failed: %v", err)
	}
	if saved == nil || saved.Name != "ghost" {
		t.Fatalf("unexpected saved account: %+v", saved)
	}
}

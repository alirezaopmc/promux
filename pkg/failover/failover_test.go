package failover

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alirezaopmc/promux/pkg/models"
	"github.com/alirezaopmc/promux/pkg/storage"
)

func setupTestFailover(t *testing.T) (*FailoverEngine, *storage.StorageEngine) {
	promuxDir := t.TempDir()
	geminiDir := t.TempDir()

	liveToken := filepath.Join(geminiDir, "antigravity-oauth-token")
	_ = os.WriteFile(liveToken, []byte(`{"access_token": "token-1"}`), 0600)

	store := storage.New(promuxDir, geminiDir)
	return New(store), store
}

func TestFailoverRotateNext(t *testing.T) {
	engine, store := setupTestFailover(t)

	// Save accounts
	_, _ = store.SaveProfile("acct-1", nil, nil, "STANDARD")

	liveToken := store.LiveToken
	_ = os.WriteFile(liveToken, []byte(`{"access_token": "token-2"}`), 0600)
	_, _ = store.SaveProfile("acct-2", nil, nil, "STANDARD")

	_ = os.WriteFile(liveToken, []byte(`{"access_token": "token-3"}`), 0600)
	_, _ = store.SaveProfile("acct-3", nil, nil, "STANDARD")

	// Set active to acct-1
	_ = store.SwitchProfile("acct-1")

	// RotateNext should rotate from acct-1 to acct-2 (LRU)
	res, err := engine.RotateNext("quota exhausted", 60)
	if err != nil {
		t.Fatalf("RotateNext failed: %v", err)
	}
	if !res.Success {
		t.Fatalf("expected success, got failure: %s", res.Reason)
	}
	if *res.FromAccount != "acct-1" || *res.ToAccount != "acct-2" {
		t.Fatalf("expected acct-1 -> acct-2, got %s -> %s", *res.FromAccount, *res.ToAccount)
	}

	// Verify acct-1 is in cooldown
	state, _ := store.LoadState()
	acct1 := state.Accounts["acct-1"]
	if acct1.State(time.Now().UTC()) != models.StateCooldown {
		t.Fatalf("expected acct-1 in cooldown, got %s", acct1.State(time.Now().UTC()))
	}

	// Active is now acct-2
	if *state.Active != "acct-2" {
		t.Fatalf("expected active acct-2, got %s", *state.Active)
	}
}

func TestFailoverNoEligibleStandby(t *testing.T) {
	engine, store := setupTestFailover(t)

	_, _ = store.SaveProfile("only-acct", nil, nil, "STANDARD")

	res, err := engine.RotateNext("test", 60)
	if err != nil {
		t.Fatalf("RotateNext returned error: %v", err)
	}
	if res.Success {
		t.Fatalf("expected Success=false when no standby accounts available")
	}
}

func TestSelectStandbyCandidatesTieBreakAndDisabledCooldown(t *testing.T) {
	now := time.Now().UTC()
	future := now.Add(1 * time.Hour)
	past := now.Add(-1 * time.Hour)
	t1 := now.Add(-2 * time.Hour)

	state := &models.State{
		Accounts: map[string]*models.AccountMeta{
			"active":   {Name: "active", Enabled: true, LastUsedAt: nil},
			"disabled": {Name: "disabled", Enabled: false, LastUsedAt: nil},
			"cooldown": {Name: "cooldown", Enabled: true, CooldownUntil: &future, LastUsedAt: nil},
			"zeta":     {Name: "zeta", Enabled: true, LastUsedAt: nil},
			"aardvark": {Name: "aardvark", Enabled: true, LastUsedAt: nil},
			"equal-b":  {Name: "equal-b", Enabled: true, CooldownUntil: &past, LastUsedAt: &t1},
			"equal-a":  {Name: "equal-a", Enabled: true, LastUsedAt: &t1},
		},
	}

	got := SelectStandbyCandidates(state, "active", now)
	want := []string{"aardvark", "zeta", "equal-a", "equal-b"}
	if len(got) != len(want) {
		t.Fatalf("expected %d candidates, got %d (%+v)", len(want), len(got), got)
	}
	for i, w := range want {
		if got[i].Name != w {
			t.Errorf("candidate[%d] = %q, want %q", i, got[i].Name, w)
		}
	}
}

func TestRotateNextRollsBackCooldownIfSwitchFails(t *testing.T) {
	engine, store := setupTestFailover(t)
	_, _ = store.SaveProfile("acct-1", nil, nil, "STANDARD")
	_ = os.WriteFile(store.LiveToken, []byte(`{"access_token": "token-2"}`), 0600)
	_, _ = store.SaveProfile("acct-2", nil, nil, "STANDARD")
	_ = store.SwitchProfile("acct-1")

	// Remove acct-2's vault token so SwitchProfileWithContext fails
	_ = os.Remove(store.TokenPath("acct-2"))

	if _, err := engine.RotateNext("quota", 30); err == nil {
		t.Fatal("expected RotateNext to fail when target vault token is missing")
	}

	state, err := store.LoadState()
	if err != nil {
		t.Fatal(err)
	}
	if state.Active == nil || *state.Active != "acct-1" {
		t.Fatalf("expected active to remain acct-1, got %v", state.Active)
	}
	if state.Accounts["acct-1"].CooldownUntil != nil {
		t.Fatalf("expected acct-1 cooldown rolled back on switch failure, got %v", state.Accounts["acct-1"].CooldownUntil)
	}
}

func TestRotateNextHandlesNilAccountMetaEntries(t *testing.T) {
	engine, store := setupTestFailover(t)
	_, _ = store.SaveProfile("acct-1", nil, nil, "STANDARD")
	_ = os.WriteFile(store.LiveToken, []byte(`{"access_token": "token-2"}`), 0600)
	_, _ = store.SaveProfile("acct-2", nil, nil, "STANDARD")

	// Inject a nil AccountMeta for active and for a ghost account; both must not panic.
	if err := store.Transaction(context.Background(), func(state *models.State) error {
		state.Accounts["ghost"] = nil
		state.Accounts["acct-1"] = nil
		active := "acct-1"
		state.Active = &active
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	res, err := engine.RotateNext("quota", 30)
	if err != nil {
		t.Fatalf("RotateNext failed on nil active AccountMeta: %v", err)
	}
	if !res.Success || res.ToAccount == nil || *res.ToAccount != "acct-2" {
		t.Fatalf("expected rotation to acct-2, got %+v", res)
	}

	// Also verify no-standby path with nil active AccountMeta does not panic.
	if err := store.Transaction(context.Background(), func(state *models.State) error {
		state.Accounts["acct-2"] = nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	res, err = engine.RotateNext("quota", 30)
	if err != nil {
		t.Fatalf("RotateNext (no standby) failed on nil active AccountMeta: %v", err)
	}
	if res.Success {
		t.Fatalf("expected Success=false when no standby exists, got %+v", res)
	}
}

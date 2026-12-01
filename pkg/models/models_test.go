package models

import (
	"encoding/json"
	"testing"
	"time"
)

func TestAccountState(t *testing.T) {
	now := time.Now().UTC()
	future := now.Add(1 * time.Hour)
	past := now.Add(-1 * time.Hour)

	// Disabled
	acctDisabled := &AccountMeta{Name: "test", Enabled: false}
	if got := acctDisabled.State(now); got != StateDisabled {
		t.Fatalf("expected disabled, got %s", got)
	}

	// Standby
	acctStandby := &AccountMeta{Name: "test", Enabled: true}
	if got := acctStandby.State(now); got != StateStandby {
		t.Fatalf("expected standby, got %s", got)
	}

	// Cooldown active
	acctCooldown := &AccountMeta{Name: "test", Enabled: true, CooldownUntil: &future}
	if got := acctCooldown.State(now); got != StateCooldown {
		t.Fatalf("expected cooldown, got %s", got)
	}

	// Cooldown expired -> standby
	acctExpired := &AccountMeta{Name: "test", Enabled: true, CooldownUntil: &past}
	if got := acctExpired.State(now); got != StateStandby {
		t.Fatalf("expected standby, got %s", got)
	}

	// Nil AccountMeta -> disabled (never panics)
	var nilAcct *AccountMeta
	if got := nilAcct.State(now); got != StateDisabled {
		t.Fatalf("expected disabled for nil AccountMeta, got %s", got)
	}
}

func TestJSONStateUnmarshal(t *testing.T) {
	sampleJSON := `{
		"active": "alpha",
		"accounts": {
			"alpha": {
				"name": "alpha",
				"enabled": true,
				"cooldown_until": "2026-10-16T02:00:00+00:00",
				"saved_at": "2026-10-15T12:00:00.123456",
				"last_used_at": "2026-10-15T12:30:00Z",
				"email": "user@example.com",
				"project_id": "proj-123"
			}
		}
	}`

	var s State
	if err := json.Unmarshal([]byte(sampleJSON), &s); err != nil {
		t.Fatalf("failed to unmarshal state json: %v", err)
	}

	if s.Active == nil || *s.Active != "alpha" {
		t.Fatalf("expected active 'alpha', got %v", s.Active)
	}
	alpha, ok := s.Accounts["alpha"]
	if !ok {
		t.Fatalf("expected account 'alpha'")
	}
	if alpha.Name != "alpha" || !alpha.Enabled || alpha.PlanType != "STANDARD" {
		t.Fatalf("unexpected account details: %+v", alpha)
	}
	if alpha.Email == nil || *alpha.Email != "user@example.com" {
		t.Fatalf("expected email user@example.com, got %v", alpha.Email)
	}
	if alpha.ProjectID == nil || *alpha.ProjectID != "proj-123" {
		t.Fatalf("expected project_id proj-123, got %v", alpha.ProjectID)
	}
	if alpha.CooldownUntil == nil || alpha.SavedAt == nil || alpha.LastUsedAt == nil {
		t.Fatalf("expected timestamps parsed: %+v", alpha)
	}
}

func TestQuotaSummaryDefaults(t *testing.T) {
	q := NewQuotaSummary()
	if q.Gemini5hRemaining != 1.0 || q.GeminiWeeklyRemaining != 1.0 {
		t.Fatalf("expected 1.0 defaults, got %+v", q)
	}
}

func TestStateHubActiveJSONCompatibility(t *testing.T) {
	// Legacy state.json without hub_active unmarshals with HubActive == nil
	legacy := []byte(`{"active":"alpha","accounts":{}}`)
	var st State
	if err := json.Unmarshal(legacy, &st); err != nil {
		t.Fatalf("unmarshal legacy state failed: %v", err)
	}
	if st.Active == nil || *st.Active != "alpha" {
		t.Fatalf("expected active alpha, got %v", st.Active)
	}
	if st.HubActive != nil {
		t.Fatalf("expected nil HubActive for legacy state, got %v", *st.HubActive)
	}

	// State with hub_active round-trips cleanly
	hub := "beta"
	st.HubActive = &hub
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	var decoded State
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("re-unmarshal failed: %v", err)
	}
	if decoded.HubActive == nil || *decoded.HubActive != "beta" {
		t.Fatalf("expected HubActive beta, got %v", decoded.HubActive)
	}
}

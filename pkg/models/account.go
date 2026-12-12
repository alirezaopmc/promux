package models

import (
	"encoding/json"
	"time"

	"github.com/alirezaopmc/promux/internal/timeutil"
)

type AccountState string

const (
	StateStandby  AccountState = "standby"
	StateActive   AccountState = "active"
	StateCooldown AccountState = "cooldown"
	StateDisabled AccountState = "disabled"
)

type AccountMeta struct {
	Name          string     `json:"name"`
	Enabled       bool       `json:"enabled"`
	CooldownUntil *time.Time `json:"cooldown_until"`
	SavedAt       *time.Time `json:"saved_at"`
	LastUsedAt    *time.Time `json:"last_used_at"`
	Email         *string    `json:"email"`
	ProjectID     *string    `json:"project_id"`
	PlanType      string     `json:"plan_type"`
	// RefreshRevokedAt is set when the last refresh attempt was rejected with invalid_grant,
	// meaning the profile needs a fresh login and `promux hub save`. Cleared on a successful refresh.
	RefreshRevokedAt *time.Time `json:"refresh_revoked_at,omitempty"`
}

func (a *AccountMeta) State(now time.Time) AccountState {
	if a == nil || !a.Enabled {
		return StateDisabled
	}
	if a.CooldownUntil != nil && a.CooldownUntil.After(now) {
		return StateCooldown
	}
	return StateStandby
}

type State struct {
	Active    *string                 `json:"active"`
	HubActive *string                 `json:"hub_active,omitempty"`
	Accounts  map[string]*AccountMeta `json:"accounts"`
}

func NewState() *State {
	return &State{
		Active:   nil,
		Accounts: make(map[string]*AccountMeta),
	}
}

type RotationResult struct {
	Success       bool       `json:"success"`
	FromAccount   *string    `json:"from_account"`
	ToAccount     *string    `json:"to_account"`
	Reason        string     `json:"reason"`
	CooldownUntil *time.Time `json:"cooldown_until"`
}

// UnmarshalJSON custom unmarshaler for AccountMeta to handle various ISO datetime formats.
func (a *AccountMeta) UnmarshalJSON(data []byte) error {
	type Alias AccountMeta
	aux := &struct {
		CooldownUntil    *string `json:"cooldown_until"`
		SavedAt          *string `json:"saved_at"`
		LastUsedAt       *string `json:"last_used_at"`
		RefreshRevokedAt *string `json:"refresh_revoked_at"`
		*Alias
	}{
		Alias: (*Alias)(a),
	}
	if err := json.Unmarshal(data, aux); err != nil {
		return err
	}
	if a.PlanType == "" {
		a.PlanType = "STANDARD"
	}
	parseTime := func(s *string) *time.Time {
		if s == nil || *s == "" {
			return nil
		}
		if t, ok := timeutil.ParseISO(*s); ok {
			return &t
		}
		return nil
	}
	a.CooldownUntil = parseTime(aux.CooldownUntil)
	a.SavedAt = parseTime(aux.SavedAt)
	a.LastUsedAt = parseTime(aux.LastUsedAt)
	a.RefreshRevokedAt = parseTime(aux.RefreshRevokedAt)
	return nil
}

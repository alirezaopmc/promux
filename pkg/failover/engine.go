package failover

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/alirezaopmc/promux/pkg/config"
	"github.com/alirezaopmc/promux/pkg/models"
	"github.com/alirezaopmc/promux/pkg/storage"
)

type FailoverEngine struct {
	Storage *storage.StorageEngine
}

func New(storage *storage.StorageEngine) *FailoverEngine {
	return &FailoverEngine{Storage: storage}
}

// SelectStandbyCandidates returns enabled standby accounts in state (excluding exclude),
// ordered least-recently-used first (nil LastUsedAt first, tie-broken alphabetically by Name).
func SelectStandbyCandidates(state *models.State, exclude string, now time.Time) []*models.AccountMeta {
	if state == nil {
		return nil
	}
	var candidates []*models.AccountMeta
	for name, acct := range state.Accounts {
		if name == exclude || acct == nil {
			continue
		}
		if acct.State(now) == models.StateStandby {
			candidates = append(candidates, acct)
		}
	}
	SortStandbyLRU(candidates)
	return candidates
}

// SortStandbyLRU sorts candidates least-recently-used first (nil LastUsedAt first, tie-broken by Name).
func SortStandbyLRU(candidates []*models.AccountMeta) {
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i] == nil && candidates[j] == nil {
			return false
		}
		if candidates[i] == nil {
			return false
		}
		if candidates[j] == nil {
			return true
		}
		ti := candidates[i].LastUsedAt
		tj := candidates[j].LastUsedAt
		if ti == nil && tj != nil {
			return true
		}
		if ti != nil && tj == nil {
			return false
		}
		if ti == nil && tj == nil {
			return candidates[i].Name < candidates[j].Name
		}
		if ti.Equal(*tj) {
			return candidates[i].Name < candidates[j].Name
		}
		return ti.Before(*tj)
	})
}

func (f *FailoverEngine) RotateNext(reason string, cooldownMinutes int) (*models.RotationResult, error) {
	if cooldownMinutes <= 0 {
		cooldownMinutes = config.DefaultCooldownMinutes
	}

	var res *models.RotationResult

	err := f.Storage.TransactionWithContext(context.Background(), func(txCtx context.Context, state *models.State) error {
		var activeName string
		var fromPtr *string
		if state.Active != nil && *state.Active != "" {
			activeName = *state.Active
			prev := activeName
			fromPtr = &prev
		}

		now := time.Now().UTC()
		candidates := SelectStandbyCandidates(state, activeName, now)
		if len(candidates) == 0 {
			var cdUntil *time.Time
			if activeName != "" {
				if acct, ok := state.Accounts[activeName]; ok && acct != nil {
					until := now.Add(time.Duration(cooldownMinutes) * time.Minute)
					cdUntil = &until
					acct.CooldownUntil = &until
				}
			}
			res = &models.RotationResult{
				Success:       false,
				FromAccount:   fromPtr,
				ToAccount:     nil,
				Reason:        fmt.Sprintf("No eligible standby accounts (%s)", reason),
				CooldownUntil: cdUntil,
			}
			return nil
		}

		nextTarget := candidates[0].Name
		if err := f.Storage.SwitchProfileWithContext(txCtx, nextTarget); err != nil {
			return fmt.Errorf("failed to switch profile to %s: %w", nextTarget, err)
		}

		var cdUntil *time.Time
		if activeName != "" {
			until := now.Add(time.Duration(cooldownMinutes) * time.Minute)
			cdUntil = &until
			if acct, ok := state.Accounts[activeName]; ok && acct != nil {
				acct.CooldownUntil = &until
			}
		}

		res = &models.RotationResult{
			Success:       true,
			FromAccount:   fromPtr,
			ToAccount:     &nextTarget,
			Reason:        reason,
			CooldownUntil: cdUntil,
		}
		return nil
	})

	return res, err
}

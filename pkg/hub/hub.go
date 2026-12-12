package hub

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"time"

	"github.com/alirezaopmc/promux/internal/fsutil"
	"github.com/alirezaopmc/promux/pkg/auth"
	"github.com/alirezaopmc/promux/pkg/config"
	"github.com/alirezaopmc/promux/pkg/failover"
	"github.com/alirezaopmc/promux/pkg/lock"
	"github.com/alirezaopmc/promux/pkg/models"
	"github.com/alirezaopmc/promux/pkg/storage"
)

// SwitchResult reports the outcome of switching the Hub active profile.
type SwitchResult struct {
	Profile      string         `json:"profile"`
	HubTokenPath string         `json:"hub_token_path"`
	WriterID     string         `json:"writer_id"`
	Refreshed    bool           `json:"refreshed"`
	Restart      *RestartResult `json:"restart,omitempty"`
}

// RotateResult reports the outcome of rotating the Hub active profile.
type RotateResult struct {
	Success       bool           `json:"success"`
	FromAccount   *string        `json:"from_account"`
	ToAccount     *string        `json:"to_account"`
	Reason        string         `json:"reason"`
	CooldownUntil *time.Time     `json:"cooldown_until"`
	Refreshed     bool           `json:"refreshed"`
	Restart       *RestartResult `json:"restart,omitempty"`
}

// RotateBothResult reports the outcome of rotating both the CLI active and Hub active profiles.
type RotateBothResult struct {
	*models.RotationResult
	Hub *SwitchResult `json:"hub,omitempty"`
}

// ProfileStatus describes one saved profile's local token health. It is computed from the vault
// and state only; no network request is made.
type ProfileStatus struct {
	Name             string     `json:"name"`
	Email            string     `json:"email,omitempty"`
	PlanType         string     `json:"plan_type,omitempty"`
	HubActive        bool       `json:"hub_active"`
	AccessExpiry     string     `json:"access_expiry,omitempty"`
	AccessExpired    bool       `json:"access_expired"`
	RefreshRevokedAt *time.Time `json:"refresh_revoked_at,omitempty"`
	TokenMissing     bool       `json:"token_missing,omitempty"`
}

// StatusResult reports the current Hub active profile, live token sync status, running daemons,
// and the token health of every saved profile.
type StatusResult struct {
	HubActive    *string           `json:"hub_active"`
	Email        string            `json:"email,omitempty"`
	PlanType     string            `json:"plan_type,omitempty"`
	Sync         *auth.HubSyncInfo `json:"sync"`
	Daemons      []DaemonInfo      `json:"daemons"`
	HubTokenPath string            `json:"hub_token_path"`
	Profiles     []ProfileStatus   `json:"profiles"`
}

func profileStatuses(store *storage.StorageEngine, state *models.State) []ProfileStatus {
	names := make([]string, 0, len(state.Accounts))
	for name := range state.Accounts {
		names = append(names, name)
	}
	sort.Strings(names)

	out := make([]ProfileStatus, 0, len(names))
	for _, name := range names {
		acct := state.Accounts[name]
		if acct == nil {
			continue
		}
		ps := ProfileStatus{
			Name:             name,
			PlanType:         acct.PlanType,
			HubActive:        state.HubActive != nil && *state.HubActive == name,
			RefreshRevokedAt: acct.RefreshRevokedAt,
		}
		if acct.Email != nil {
			ps.Email = *acct.Email
		}
		tokenData, err := auth.ReadTokenData(store.TokenPath(name))
		if err != nil {
			ps.TokenMissing = true
		} else {
			ps.AccessExpiry = auth.ExtractExpiry(tokenData)
			ps.AccessExpired = auth.ExtractAccessToken(tokenData) == "" || auth.IsTokenExpired(tokenData, 0)
		}
		out = append(out, ps)
	}
	return out
}

// EnsureVaultTokenFresh checks the vaulted OAuth token for name and refreshes it if expired
// or missing an access token. Callers must NOT hold store.LockFile when calling this helper.
func EnsureVaultTokenFresh(store *storage.StorageEngine, name string) (string, bool, error) {
	return EnsureVaultTokenFreshWithContext(context.Background(), store, name)
}

// EnsureVaultTokenFreshWithContext checks the vaulted OAuth token for name and refreshes it
// if expired or missing an access token, honoring ctx. Callers must NOT hold store.LockFile.
func EnsureVaultTokenFreshWithContext(ctx context.Context, store *storage.StorageEngine, name string) (string, bool, error) {
	if store == nil {
		return "", false, errors.New("storage engine is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	if _, err := store.GetProfile(name); err != nil {
		return "", false, err
	}

	vaultToken := store.TokenPath(name)
	tokenData, err := auth.ReadTokenData(vaultToken)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, fmt.Errorf("%w at %s", storage.ErrSrcTokenNotFound, vaultToken)
		}
		return "", false, fmt.Errorf("failed to read vault token for %s: %w", name, err)
	}

	if auth.ExtractAccessToken(tokenData) != "" && !auth.IsTokenExpired(tokenData, config.DefaultTokenExpiryBufferSeconds) {
		return vaultToken, false, nil
	}

	refreshed, err := auth.RefreshAccountTokenWithContext(ctx, store, name, false)
	if err != nil {
		return "", false, fmt.Errorf("failed to refresh token for %s: %w", name, err)
	}
	return vaultToken, refreshed, nil
}

func rollbackLiveToken(liveTokenPath string, prevLiveBytes []byte, hadPrevLive bool) {
	if hadPrevLive {
		if err := fsutil.WriteBytesAtomic(liveTokenPath, prevLiveBytes, fsutil.PrivateFilePerm); err != nil {
			fmt.Fprintf(os.Stderr, "warning: failed to rollback live token %s: %v\n", liveTokenPath, err)
		}
		return
	}
	if err := os.Remove(liveTokenPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(os.Stderr, "warning: failed to remove staged live token %s during rollback: %v\n", liveTokenPath, err)
	}
}

func maybeRestartDaemons(ctx context.Context, opts RestartOptions) (*RestartResult, error) {
	if opts.NoRestart {
		return nil, nil
	}
	return RestartDaemons(ctx, config.HubDaemonDir(""), opts)
}

func applyHubSwitch(state *models.State, name, vaultToken, hubTokenPath string, now time.Time) (string, error) {
	if state == nil || state.Accounts == nil {
		return "", fmt.Errorf("%w: %s", storage.ErrAccountNotFound, name)
	}
	acct, ok := state.Accounts[name]
	if !ok || acct == nil {
		return "", fmt.Errorf("%w: %s", storage.ErrAccountNotFound, name)
	}
	wid, err := auth.SyncVaultToHubToken(vaultToken, hubTokenPath)
	if err != nil {
		return "", err
	}
	acct.LastUsedAt = &now
	target := name
	state.HubActive = &target
	return wid, nil
}

// Switch sets the Hub active profile to name, refreshing expired vaulted tokens beforehand,
// atomically syncing the Hub live token while preserving writer_id, and restarting Hub
// language_server daemons unless opts.NoRestart is true.
func Switch(ctx context.Context, store *storage.StorageEngine, name string, opts RestartOptions) (*SwitchResult, error) {
	return switchProfile(ctx, store, name, false, opts)
}

// SwitchBoth atomically switches both the CLI active profile and the Hub active profile to name
// in a single vault transaction and single token freshness check, restoring the CLI live token
// if the Hub token sync fails.
func SwitchBoth(ctx context.Context, store *storage.StorageEngine, name string, opts RestartOptions) (*SwitchResult, error) {
	return switchProfile(ctx, store, name, true, opts)
}

func switchProfile(ctx context.Context, store *storage.StorageEngine, name string, alsoCLI bool, opts RestartOptions) (*SwitchResult, error) {
	if store == nil {
		return nil, errors.New("storage engine is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// Validate and refresh before acquiring manager.lock or touching live tokens/state.
	vaultToken, refreshed, err := EnsureVaultTokenFreshWithContext(ctx, store, name)
	if err != nil {
		return nil, err
	}

	hubTokenPath := config.HubLiveTokenFile("")
	var writerID string

	err = store.TransactionWithContext(ctx, func(txCtx context.Context, state *models.State) error {
		var prevLiveBytes []byte
		var hadPrevLive bool
		if alsoCLI {
			if b, readErr := os.ReadFile(store.LiveToken); readErr == nil {
				prevLiveBytes = b
				hadPrevLive = true
			} else if !errors.Is(readErr, os.ErrNotExist) {
				return fmt.Errorf("failed to read existing live token: %w", readErr)
			}

			if err := store.SwitchProfileWithContext(txCtx, name); err != nil {
				return err
			}
		}

		wid, txErr := applyHubSwitch(state, name, vaultToken, hubTokenPath, time.Now().UTC())
		if txErr != nil {
			if alsoCLI {
				rollbackLiveToken(store.LiveToken, prevLiveBytes, hadPrevLive)
			}
			return txErr
		}
		writerID = wid
		return nil
	})
	if err != nil {
		return nil, err
	}

	res := &SwitchResult{
		Profile:      name,
		HubTokenPath: hubTokenPath,
		WriterID:     writerID,
		Refreshed:    refreshed,
	}

	restartRes, restartErr := maybeRestartDaemons(ctx, opts)
	res.Restart = restartRes
	if restartErr != nil {
		return res, fmt.Errorf("switched hub profile to %s, but failed to restart hub daemon: %w", name, restartErr)
	}
	return res, nil
}

// RotateNext rotates the Hub active profile to the least-recently-used standby account,
// placing the previous Hub active profile on cooldown for cooldownMinutes (defaulting to
// config.DefaultCooldownMinutes when <= 0), refreshing the target token if expired, and
// restarting Hub language_server daemons unless opts.NoRestart is true.
func RotateNext(ctx context.Context, store *storage.StorageEngine, reason string, cooldownMinutes int, opts RestartOptions) (*RotateResult, error) {
	if store == nil {
		return nil, errors.New("storage engine is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cooldownMinutes <= 0 {
		cooldownMinutes = config.DefaultCooldownMinutes
	}

	var fromName string
	var target string
	var noStandbyCooldown *time.Time

	if err := lock.WithLock(ctx, store.LockFile, config.DefaultLockTimeout, func() error {
		state, err := store.LoadState()
		if err != nil {
			return err
		}
		if state.HubActive != nil {
			fromName = *state.HubActive
		}

		now := time.Now().UTC()
		candidates := failover.SelectStandbyCandidates(state, fromName, now)
		if len(candidates) == 0 {
			if fromName != "" {
				if acct, ok := state.Accounts[fromName]; ok && acct != nil {
					until := now.Add(time.Duration(cooldownMinutes) * time.Minute)
					noStandbyCooldown = &until
					acct.CooldownUntil = &until
					if err := fsutil.WriteJSONAtomic(store.StateFile, state); err != nil {
						return err
					}
				}
			}
			return nil
		}
		target = candidates[0].Name
		return nil
	}); err != nil {
		return nil, err
	}

	if target == "" {
		var fromPtr *string
		if fromName != "" {
			prev := fromName
			fromPtr = &prev
		}
		noCandidateReason := "No eligible standby accounts"
		if reason != "" {
			noCandidateReason = fmt.Sprintf("No eligible standby accounts (%s)", reason)
		}
		return &RotateResult{
			Success:       false,
			FromAccount:   fromPtr,
			ToAccount:     nil,
			Reason:        noCandidateReason,
			CooldownUntil: noStandbyCooldown,
		}, nil
	}

	// Ensure candidate token freshness outside manager.lock before mutating state or Hub token.
	vaultToken, refreshed, err := EnsureVaultTokenFreshWithContext(ctx, store, target)
	if err != nil {
		return nil, err
	}

	hubTokenPath := config.HubLiveTokenFile("")
	var fromPtr *string
	var cdUntil *time.Time

	err = store.Transaction(ctx, func(state *models.State) error {
		acct, ok := state.Accounts[target]
		if !ok || acct == nil {
			return fmt.Errorf("%w: %s", storage.ErrAccountNotFound, target)
		}
		now := time.Now().UTC()
		if st := acct.State(now); st != models.StateStandby {
			return fmt.Errorf("candidate profile %s is no longer standby (%s)", target, st)
		}

		var prevActive string
		if state.HubActive != nil {
			prevActive = *state.HubActive
		}

		if _, txErr := applyHubSwitch(state, target, vaultToken, hubTokenPath, now); txErr != nil {
			return txErr
		}

		if prevActive != "" && prevActive != target {
			fromPtr = &prevActive
			until := now.Add(time.Duration(cooldownMinutes) * time.Minute)
			cdUntil = &until
			if prevAcct, ok := state.Accounts[prevActive]; ok && prevAcct != nil {
				prevAcct.CooldownUntil = &until
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	toCopy := target
	res := &RotateResult{
		Success:       true,
		FromAccount:   fromPtr,
		ToAccount:     &toCopy,
		Reason:        reason,
		CooldownUntil: cdUntil,
		Refreshed:     refreshed,
	}

	restartRes, restartErr := maybeRestartDaemons(ctx, opts)
	res.Restart = restartRes
	if restartErr != nil {
		return res, fmt.Errorf("rotated hub profile to %s, but failed to restart hub daemon: %w", target, restartErr)
	}
	return res, nil
}

// RotateBoth atomically rotates both the CLI active profile and the Hub active profile
// to the least-recently-used standby account, pre-flight refreshing the candidate token
// outside the vault lock, rolling back the CLI live token if the Hub switch fails,
// placing the previous active profile (falling back to HubActive on Hub-only vaults) on
// cooldown, and restarting Hub language_server daemons unless opts.NoRestart is true.
func RotateBoth(ctx context.Context, store *storage.StorageEngine, reason string, cooldownMinutes int, opts RestartOptions) (*RotateBothResult, error) {
	if store == nil {
		return nil, errors.New("storage engine is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cooldownMinutes <= 0 {
		cooldownMinutes = config.DefaultCooldownMinutes
	}

	var fromName string
	var target string
	var noStandbyCooldown *time.Time

	if err := lock.WithLock(ctx, store.LockFile, config.DefaultLockTimeout, func() error {
		state, err := store.LoadState()
		if err != nil {
			return err
		}
		if state.Active != nil && *state.Active != "" {
			fromName = *state.Active
		} else if state.HubActive != nil && *state.HubActive != "" {
			fromName = *state.HubActive
		}

		now := time.Now().UTC()
		candidates := failover.SelectStandbyCandidates(state, fromName, now)
		if len(candidates) == 0 {
			if fromName != "" {
				if acct, ok := state.Accounts[fromName]; ok && acct != nil {
					until := now.Add(time.Duration(cooldownMinutes) * time.Minute)
					noStandbyCooldown = &until
					acct.CooldownUntil = &until
					if err := fsutil.WriteJSONAtomic(store.StateFile, state); err != nil {
						return err
					}
				}
			}
			return nil
		}
		target = candidates[0].Name
		return nil
	}); err != nil {
		return nil, err
	}

	if target == "" {
		var fromPtr *string
		if fromName != "" {
			prev := fromName
			fromPtr = &prev
		}
		noCandidateReason := "No eligible standby accounts"
		if reason != "" {
			noCandidateReason = fmt.Sprintf("No eligible standby accounts (%s)", reason)
		}
		return &RotateBothResult{
			RotationResult: &models.RotationResult{
				Success:       false,
				FromAccount:   fromPtr,
				ToAccount:     nil,
				Reason:        noCandidateReason,
				CooldownUntil: noStandbyCooldown,
			},
		}, nil
	}

	// Pre-flight validate and refresh candidate outside manager.lock.
	vaultToken, refreshed, err := EnsureVaultTokenFreshWithContext(ctx, store, target)
	if err != nil {
		return nil, err
	}

	hubTokenPath := config.HubLiveTokenFile("")
	var writerID string
	var fromPtr *string
	var cdUntil *time.Time

	err = store.TransactionWithContext(ctx, func(txCtx context.Context, state *models.State) error {
		acct, ok := state.Accounts[target]
		if !ok || acct == nil {
			return fmt.Errorf("%w: %s", storage.ErrAccountNotFound, target)
		}
		now := time.Now().UTC()
		if st := acct.State(now); st != models.StateStandby {
			return fmt.Errorf("candidate profile %s is no longer standby (%s)", target, st)
		}

		var prevLiveBytes []byte
		var hadPrevLive bool
		if b, readErr := os.ReadFile(store.LiveToken); readErr == nil {
			prevLiveBytes = b
			hadPrevLive = true
		} else if !errors.Is(readErr, os.ErrNotExist) {
			return fmt.Errorf("failed to read existing live token: %w", readErr)
		}

		var prevActive string
		if state.Active != nil && *state.Active != "" {
			prevActive = *state.Active
		} else if state.HubActive != nil && *state.HubActive != "" {
			prevActive = *state.HubActive
		}

		if err := store.SwitchProfileWithContext(txCtx, target); err != nil {
			return err
		}

		wid, txErr := applyHubSwitch(state, target, vaultToken, hubTokenPath, now)
		if txErr != nil {
			rollbackLiveToken(store.LiveToken, prevLiveBytes, hadPrevLive)
			return txErr
		}
		writerID = wid

		if prevActive != "" && prevActive != target {
			prevCopy := prevActive
			fromPtr = &prevCopy
			until := now.Add(time.Duration(cooldownMinutes) * time.Minute)
			cdUntil = &until
			if prevAcct, ok := state.Accounts[prevActive]; ok && prevAcct != nil {
				prevAcct.CooldownUntil = &until
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	toCopy := target
	res := &RotateBothResult{
		RotationResult: &models.RotationResult{
			Success:       true,
			FromAccount:   fromPtr,
			ToAccount:     &toCopy,
			Reason:        reason,
			CooldownUntil: cdUntil,
		},
		Hub: &SwitchResult{
			Profile:      target,
			HubTokenPath: hubTokenPath,
			WriterID:     writerID,
			Refreshed:    refreshed,
		},
	}

	restartRes, restartErr := maybeRestartDaemons(ctx, opts)
	res.Hub.Restart = restartRes
	if restartErr != nil {
		return res, fmt.Errorf("rotated profile to %s, but failed to restart hub daemon: %w", target, restartErr)
	}
	return res, nil
}

// Save imports the current Hub live OAuth token into the vault under name (stripping writer_id,
// inferring email from id_token_email when email is nil/empty) and marks name as HubActive
// without altering the CLI active profile.
func Save(store *storage.StorageEngine, name string, email, projectID *string, planType string) (*models.AccountMeta, error) {
	if store == nil {
		return nil, errors.New("storage engine is required")
	}
	if err := storage.ValidateProfileName(name); err != nil {
		return nil, err
	}

	hubTokenPath := config.HubLiveTokenFile("")
	_, emailFromTok, cleanBytes, err := auth.ReadHubTokenForVault(hubTokenPath)
	if err != nil {
		return nil, err
	}

	if (email == nil || *email == "") && emailFromTok != "" {
		extracted := emailFromTok
		email = &extracted
	}

	return store.SaveProfileFromTokenBytes(name, cleanBytes, email, projectID, planType, false, true)
}

// Status returns the current Hub active profile metadata, live token sync status, and live
// Hub language_server daemons.
func Status(store *storage.StorageEngine) (*StatusResult, error) {
	if store == nil {
		return nil, errors.New("storage engine is required")
	}

	hubTokenPath := config.HubLiveTokenFile("")
	daemonDir := config.HubDaemonDir("")

	state, err := store.LoadState()
	if err != nil {
		return nil, fmt.Errorf("failed to load state: %w", err)
	}

	var hubActive *string
	var email, planType string
	if state.HubActive != nil && *state.HubActive != "" {
		activeCopy := *state.HubActive
		hubActive = &activeCopy
		if acct, ok := state.Accounts[activeCopy]; ok && acct != nil {
			if acct.Email != nil {
				email = *acct.Email
			}
			planType = acct.PlanType
		}
	}

	syncInfo, err := auth.CheckHubSyncStatus(store, hubTokenPath)
	if err != nil {
		return nil, fmt.Errorf("failed to check hub sync status: %w", err)
	}

	daemons, err := DiscoverDaemons(daemonDir)
	if err != nil {
		return nil, fmt.Errorf("failed to discover hub daemons: %w", err)
	}
	if daemons == nil {
		daemons = []DaemonInfo{}
	}

	return &StatusResult{
		HubActive:    hubActive,
		Email:        email,
		PlanType:     planType,
		Sync:         syncInfo,
		Daemons:      daemons,
		HubTokenPath: hubTokenPath,
		Profiles:     profileStatuses(store, state),
	}, nil
}

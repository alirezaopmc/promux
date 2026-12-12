package quota

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/alirezaopmc/promux/internal/fsutil"
	"github.com/alirezaopmc/promux/internal/procutil"
	"github.com/alirezaopmc/promux/pkg/auth"
	"github.com/alirezaopmc/promux/pkg/config"
	"github.com/alirezaopmc/promux/pkg/lock"
	"github.com/alirezaopmc/promux/pkg/models"
	"github.com/alirezaopmc/promux/pkg/storage"
)

type PrimeResult struct {
	Account  string  `json:"account"`
	Primed   bool    `json:"primed"`
	Reason   string  `json:"reason"`
	NewReset *string `json:"new_reset,omitempty"`
	Error    string  `json:"error,omitempty"`
}

var runAgyPrime = func(ctx context.Context) error {
	agyPath, err := exec.LookPath("agy")
	if err != nil {
		return fmt.Errorf("agy CLI not found in PATH: %w", err)
	}

	cmd := procutil.HeadlessCommandContext(ctx, agyPath, "-p", "ping", "--disable-slash-commands")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return &PrimeExecError{
			Err:    err,
			Output: strings.TrimSpace(string(out)),
		}
	}
	return nil
}

var queryQuota = QueryAccountQuota

// QueryAccountQuota queries Google Code Assist API live for the account's quota summary.
func QueryAccountQuota(ctx context.Context, store *storage.StorageEngine, accountName string) (*models.QuotaSummary, error) {
	qs, _, err := QueryAccountQuotaWithDetails(ctx, store, nil, accountName)
	return qs, err
}

// QueryAccountQuotaWithDetails queries Google Code Assist API live for the account's quota summary
// and returns the resolved project ID alongside it.
func QueryAccountQuotaWithDetails(ctx context.Context, store *storage.StorageEngine, state *models.State, accountName string) (*models.QuotaSummary, string, error) {
	if store == nil {
		return nil, "", errors.New("storage engine cannot be nil")
	}
	if err := storage.ValidateProfileName(accountName); err != nil {
		return nil, "", err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}

	if state == nil {
		var err error
		state, err = store.LoadState()
		if err != nil {
			return nil, "", err
		}
	}

	acct, ok := state.Accounts[accountName]
	if !ok || acct == nil {
		return nil, "", fmt.Errorf("%w: %s", storage.ErrAccountNotFound, accountName)
	}

	projectID := ""
	if acct.ProjectID != nil {
		projectID = *acct.ProjectID
	}

	if state.Active != nil && *state.Active == accountName {
		if err := auth.SyncLiveToVaultWithContext(ctx, store, accountName); err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return nil, projectID, err
			}
			fmt.Fprintf(os.Stderr, "warning: failed to sync live token to vault for %s: %v\n", accountName, err)
		}
	}

	vaultToken := store.TokenPath(accountName)
	tokenData, err := auth.ReadTokenData(vaultToken)
	if err != nil {
		return nil, projectID, fmt.Errorf("failed to read token for %s: %w", accountName, err)
	}

	accToken := auth.ExtractAccessToken(tokenData)
	if accToken == "" || auth.IsTokenExpired(tokenData, config.DefaultTokenExpiryBufferSeconds) {
		if _, err := auth.RefreshAccountTokenWithContext(ctx, store, accountName, true); err != nil {
			return nil, projectID, fmt.Errorf("failed to refresh token: %w", err)
		}
		tokenData, err = auth.ReadTokenData(vaultToken)
		if err != nil {
			return nil, projectID, fmt.Errorf("failed to read refreshed token for %s: %w", accountName, err)
		}
		accToken = auth.ExtractAccessToken(tokenData)
	}

	client := NewClient(accToken, "", config.GetHTTPTimeout())
	if projectID == "" {
		meta, err := client.LoadMetadataWithContext(ctx)
		if err == nil && meta.ProjectID != "" {
			projectID = meta.ProjectID
		}
	}

	qs, err := client.GetQuotaWithContext(ctx, projectID)
	if err != nil {
		return nil, projectID, fmt.Errorf("failed to fetch quota: %w", err)
	}
	return qs, projectID, nil
}

// GetOrQueryQuota returns cached quota if !force and present, otherwise queries live and caches.
func GetOrQueryQuota(ctx context.Context, store *storage.StorageEngine, cache *QuotaCache, state *models.State, accountName string, force bool) (*models.QuotaSummary, string, bool, error) {
	if state == nil && store != nil {
		var err error
		state, err = store.LoadState()
		if err != nil {
			return nil, "", false, err
		}
	}

	var projectID string
	if state != nil {
		if acct, ok := state.Accounts[accountName]; ok && acct != nil && acct.ProjectID != nil {
			projectID = *acct.ProjectID
		}
	}

	if !force && cache != nil {
		if cached, ok := cache.Get(accountName); ok {
			return cached, projectID, true, nil
		}
	}

	qs, resolvedProjectID, err := QueryAccountQuotaWithDetails(ctx, store, state, accountName)
	if err != nil {
		if resolvedProjectID != "" {
			projectID = resolvedProjectID
		}
		return nil, projectID, false, err
	}
	if resolvedProjectID != "" {
		projectID = resolvedProjectID
	}
	if cache != nil && qs != nil {
		if setErr := cache.Set(accountName, qs); setErr != nil {
			fmt.Fprintf(os.Stderr, "warning: failed to update quota cache for %s: %v\n", accountName, setErr)
		}
	}
	return qs, projectID, false, nil
}

// IsEligibleForPrime checks whether an account is eligible for weekly quota priming.
func IsEligibleForPrime(qs *models.QuotaSummary, now time.Time, force bool) (bool, string) {
	if force {
		return true, "forced"
	}
	if qs == nil {
		return false, "no quota data"
	}

	checkReset := func(resetStr *string) (hasActive bool, isExpired bool, duration string) {
		if resetStr != nil && *resetStr != "" {
			if resetTime, ok := ParseResetTimestamp(*resetStr); ok {
				if resetTime.After(now) {
					return true, false, FormatResetDuration(resetTime, now)
				}
				return false, true, ""
			}
		}
		return false, false, ""
	}

	gemActive, gemExpired, gemDur := checkReset(qs.GeminiWeeklyReset)

	if gemExpired {
		return true, "weekly reset reached"
	}

	if gemActive {
		return false, fmt.Sprintf("active countdown (%s left)", gemDur)
	}

	if qs.GeminiWeeklyRemaining >= 1.0 {
		return true, "weekly reset floating at 100%"
	}

	return false, "no weekly reset information"
}

// PrimeAccount safely executes a minimal headless prompt turn to fix the 7-day weekly reset countdown.
func PrimeAccount(ctx context.Context, store *storage.StorageEngine, cache *QuotaCache, accountName string, force bool) (*PrimeResult, error) {
	if store == nil {
		return nil, errors.New("storage engine cannot be nil")
	}
	if err := storage.ValidateProfileName(accountName); err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	state, err := store.LoadState()
	if err != nil {
		return nil, fmt.Errorf("failed to load state: %w", err)
	}

	if acct, ok := state.Accounts[accountName]; !ok || acct == nil {
		return nil, fmt.Errorf("%w: %s", storage.ErrAccountNotFound, accountName)
	}

	vaultToken := store.TokenPath(accountName)
	if _, err := os.Stat(vaultToken); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w at %s", storage.ErrSrcTokenNotFound, vaultToken)
		}
		return nil, fmt.Errorf("failed to stat token at %s: %w", vaultToken, err)
	}

	var qs *models.QuotaSummary
	if cache != nil {
		qs, _ = cache.Get(accountName)
	}
	if qs == nil && !force {
		var err error
		qs, err = queryQuota(ctx, store, accountName)
		if err != nil {
			return &PrimeResult{
				Account: accountName,
				Primed:  false,
				Error:   err.Error(),
			}, err
		}
		if cache != nil && qs != nil {
			if setErr := cache.Set(accountName, qs); setErr != nil {
				fmt.Fprintf(os.Stderr, "warning: failed to update quota cache for %s: %v\n", accountName, setErr)
			}
		}
	}

	eligible, reason := IsEligibleForPrime(qs, time.Now().UTC(), force)
	if !eligible {
		return &PrimeResult{
			Account: accountName,
			Primed:  false,
			Reason:  reason,
		}, nil
	}

	result := &PrimeResult{
		Account: accountName,
		Primed:  false,
		Reason:  reason,
	}

	// Proactively check and refresh token before acquiring store.LockFile.
	// Pass force=false so RefreshAccountToken syncs any already-fresh live/hub token
	// into the vault before deciding whether an OAuth refresh is required.
	tokenData, err := auth.ReadTokenData(vaultToken)
	if err != nil {
		return nil, fmt.Errorf("failed to read vault token: %w", err)
	}
	if auth.ExtractAccessToken(tokenData) == "" || auth.IsTokenExpired(tokenData, config.DefaultTokenExpiryBufferSeconds) {
		if _, err := auth.RefreshAccountTokenWithContext(ctx, store, accountName, false); err != nil {
			return nil, fmt.Errorf("failed to refresh token for %s: %w", accountName, err)
		}
	}

	primeErr := lock.WithLock(ctx, store.LockFile, 30*time.Second, func() error {
		curState, err := store.LoadState()
		if err != nil {
			return err
		}

		isActive := curState.Active != nil && *curState.Active == accountName
		isHubActive := curState.HubActive != nil && *curState.HubActive == accountName

		if isActive {
			if err := auth.SyncLiveToVaultLocked(store, curState, accountName); err != nil {
				return fmt.Errorf("failed to sync live token to vault: %w", err)
			}
		}
		if isHubActive {
			if err := auth.SyncHubToVaultIfSameAccount(config.HubLiveTokenFile(""), vaultToken); err != nil {
				return fmt.Errorf("failed to sync hub token to vault: %w", err)
			}
		}

		backupPath := store.LiveToken + fmt.Sprintf(".prime_bak_%d_%d", os.Getpid(), time.Now().UnixNano())
		liveExisted := false

		if !isActive {
			if err := fsutil.EnsurePrivateDir(filepath.Dir(store.LiveToken)); err != nil {
				return fmt.Errorf("failed to create live token directory: %w", err)
			}
			if _, err := os.Stat(store.LiveToken); err == nil {
				liveExisted = true
				if err := auth.AtomicCopyToken(store.LiveToken, backupPath); err != nil {
					return fmt.Errorf("failed to backup live token: %w", err)
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("failed to stat live token %s: %w", store.LiveToken, err)
			}

			defer func() {
				if liveExisted {
					if err := os.Rename(backupPath, store.LiveToken); err != nil {
						fmt.Fprintf(os.Stderr, "warning: failed to restore live token backup %s: %v\n", backupPath, err)
					}
				} else {
					if err := os.Remove(store.LiveToken); err != nil && !errors.Is(err, os.ErrNotExist) {
						fmt.Fprintf(os.Stderr, "warning: failed to remove staged live token %s: %v\n", store.LiveToken, err)
					}
					if err := os.Remove(backupPath); err != nil && !errors.Is(err, os.ErrNotExist) {
						fmt.Fprintf(os.Stderr, "warning: failed to remove backup token %s: %v\n", backupPath, err)
					}
				}
			}()

			// Copy vault token into live token path
			if err := auth.AtomicCopyToken(vaultToken, store.LiveToken); err != nil {
				return fmt.Errorf("failed to stage vault token to live path: %w", err)
			}
		}

		// Double-check live token expiry inside lock via native refresh (no store.LockFile re-entry)
		liveTokenData, err := auth.ReadTokenData(store.LiveToken)
		if err == nil && auth.IsTokenExpired(liveTokenData, config.DefaultTokenExpiryBufferSeconds) {
			if _, _, err := auth.RefreshTokenNativeWithContext(ctx, store.LiveToken, liveTokenData); err != nil {
				return fmt.Errorf("failed to refresh live token: %w", err)
			}
		}

		// Execute child command with 20-second timeout context
		agyCtx, agyCancel := context.WithTimeout(ctx, 20*time.Second)
		defer agyCancel()

		if err := runAgyPrime(agyCtx); err != nil {
			return err
		}

		// Copy updated live token back to account vault
		if err := auth.AtomicCopyToken(store.LiveToken, vaultToken); err != nil {
			return fmt.Errorf("failed to sync renewed token to vault: %w", err)
		}

		if isHubActive {
			if _, err := auth.SyncVaultToHubToken(vaultToken, config.HubLiveTokenFile("")); err != nil {
				return fmt.Errorf("failed to sync primed token to hub: %w", err)
			}
		}

		return nil
	})

	if primeErr != nil {
		result.Error = primeErr.Error()
		return result, primeErr
	}

	result.Primed = true

	// Live Quota Verification & cache update
	newQs, err := queryQuota(ctx, store, accountName)
	if err != nil {
		result.Error = fmt.Sprintf("primed successfully, but failed to refresh quota: %v", err)
		if cache != nil {
			if invErr := cache.Invalidate(accountName); invErr != nil {
				fmt.Fprintf(os.Stderr, "warning: failed to invalidate stale quota cache for %s: %v\n", accountName, invErr)
			}
		}
	} else if newQs != nil {
		result.NewReset = newQs.GeminiWeeklyReset
		if cache != nil {
			if setErr := cache.Set(accountName, newQs); setErr != nil {
				fmt.Fprintf(os.Stderr, "warning: failed to update quota cache for %s: %v\n", accountName, setErr)
			}
		}
	} else if cache != nil {
		if invErr := cache.Invalidate(accountName); invErr != nil {
			fmt.Fprintf(os.Stderr, "warning: failed to invalidate stale quota cache for %s: %v\n", accountName, invErr)
		}
	}

	return result, nil
}

// PrimeAllEligibleWithFilter iterates over all accounts in the vault and primes those eligible,
// skipping any account where shouldSkip returns true.
func PrimeAllEligibleWithFilter(ctx context.Context, store *storage.StorageEngine, cache *QuotaCache, force bool, shouldSkip func(account string) bool) ([]PrimeResult, error) {
	if store == nil {
		return nil, errors.New("storage engine cannot be nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	state, err := store.LoadState()
	if err != nil {
		return nil, fmt.Errorf("failed to load state: %w", err)
	}

	if len(state.Accounts) == 0 {
		return []PrimeResult{}, nil
	}

	names := make([]string, 0, len(state.Accounts))
	for name, acct := range state.Accounts {
		if acct != nil {
			names = append(names, name)
		}
	}
	sort.Strings(names)

	results := make([]PrimeResult, 0, len(names))
	for _, name := range names {
		if shouldSkip != nil && shouldSkip(name) {
			continue
		}
		res, err := PrimeAccount(ctx, store, cache, name, force)
		if res != nil {
			results = append(results, *res)
		} else if err != nil {
			results = append(results, PrimeResult{
				Account: name,
				Primed:  false,
				Error:   err.Error(),
			})
		}
	}

	return results, nil
}

// PrimeAllEligible iterates over all accounts in the vault and primes those eligible.
func PrimeAllEligible(ctx context.Context, store *storage.StorageEngine, cache *QuotaCache, force bool) ([]PrimeResult, error) {
	return PrimeAllEligibleWithFilter(ctx, store, cache, force, nil)
}

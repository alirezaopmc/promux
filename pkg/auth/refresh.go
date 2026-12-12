package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/alirezaopmc/promux/internal/fsutil"
	"github.com/alirezaopmc/promux/internal/procutil"
	"github.com/alirezaopmc/promux/pkg/config"
	"github.com/alirezaopmc/promux/pkg/lock"
	"github.com/alirezaopmc/promux/pkg/models"
	"github.com/alirezaopmc/promux/pkg/storage"
)

const maxOAuthResponseBytes = 4 << 20 // 4 MiB

type TokenRefreshResponse struct {
	AccessToken  string  `json:"access_token"`
	ExpiresIn    int     `json:"expires_in"`
	RefreshToken *string `json:"refresh_token"`
	TokenType    string  `json:"token_type"`
}

var (
	ErrTokenRevoked      = errors.New("refresh token has been revoked (invalid_grant)")
	fallbackRefreshMutex sync.Mutex
)

func RefreshTokenNative(tokenPath string, tokenData RawTokenData) (string, bool, error) {
	return RefreshTokenNativeWithContext(context.Background(), tokenPath, tokenData)
}

func RefreshTokenNativeWithContext(ctx context.Context, tokenPath string, tokenData RawTokenData) (string, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", false, err
	}

	refToken := ExtractRefreshToken(tokenData)
	if refToken == "" {
		return "", false, errors.New("no refresh_token found in token data")
	}

	clientID, clientSecret, err := config.OAuthClientCredentials()
	if err != nil {
		return "", false, err
	}

	data := url.Values{}
	data.Set("client_id", clientID)
	data.Set("client_secret", clientSecret)
	data.Set("refresh_token", refToken)
	data.Set("grant_type", "refresh_token")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, config.OAuthTokenURL(), strings.NewReader(data.Encode()))
	if err != nil {
		return "", false, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", false, err
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxOAuthResponseBytes))
	if err != nil {
		return "", false, err
	}

	if resp.StatusCode != http.StatusOK {
		bodyStr := string(bodyBytes)
		if strings.Contains(bodyStr, "invalid_grant") {
			return "", true, ErrTokenRevoked
		}
		return "", false, fmt.Errorf("oauth refresh failed with HTTP %d: %s", resp.StatusCode, bodyStr)
	}

	var res TokenRefreshResponse
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return "", false, err
	}

	if res.AccessToken == "" {
		return "", false, errors.New("empty access_token returned from oauth refresh")
	}

	// Update tokenData map
	now := time.Now().UTC()
	expiresIn := res.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 3600
	}
	newExpiry := now.Add(time.Duration(expiresIn) * time.Second).Format(time.RFC3339)

	if tok, ok := tokenData["token"].(map[string]any); ok {
		tok["access_token"] = res.AccessToken
		tok["expiry"] = newExpiry
		if res.RefreshToken != nil && *res.RefreshToken != "" {
			tok["refresh_token"] = *res.RefreshToken
		}
	} else {
		tokenData["access_token"] = res.AccessToken
		tokenData["expiry"] = newExpiry
		if res.RefreshToken != nil && *res.RefreshToken != "" {
			tokenData["refresh_token"] = *res.RefreshToken
		}
	}

	if err := fsutil.WriteJSONAtomic(tokenPath, tokenData); err != nil {
		return "", false, err
	}

	return res.AccessToken, false, nil
}

// SyncLiveToVaultLocked syncs the live CLI token into accountName's vault token when
// state indicates accountName is active. Callers must hold store.LockFile.
func SyncLiveToVaultLocked(store *storage.StorageEngine, state *models.State, accountName string) error {
	if state == nil || state.Active == nil || *state.Active != accountName {
		return nil
	}
	return SyncActiveTokens(store.LiveToken, store.TokenPath(accountName))
}

// SyncVaultToLiveLocked syncs accountName's vault token into the live CLI token when
// state indicates accountName is active. Callers must hold store.LockFile.
func SyncVaultToLiveLocked(store *storage.StorageEngine, state *models.State, accountName string) error {
	if state == nil || state.Active == nil || *state.Active != accountName {
		return nil
	}
	return syncActiveTokens(store.TokenPath(accountName), store.LiveToken, true)
}

// SyncLiveToVault acquires store.LockFile and syncs the live CLI token into accountName's vault token if active.
func SyncLiveToVault(store *storage.StorageEngine, accountName string) error {
	return SyncLiveToVaultWithContext(context.Background(), store, accountName)
}

// SyncLiveToVaultWithContext acquires store.LockFile honoring ctx and syncs the live CLI token
// into accountName's vault token if active.
func SyncLiveToVaultWithContext(ctx context.Context, store *storage.StorageEngine, accountName string) error {
	if store == nil {
		return errors.New("storage engine is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return lock.WithLock(ctx, store.LockFile, config.DefaultLockTimeout, func() error {
		state, err := store.LoadState()
		if err != nil {
			return err
		}
		return SyncLiveToVaultLocked(store, state, accountName)
	})
}

// RefreshAccountToken renews the OAuth token for accountName under store.LockFile when expired or forced.
// Callers must NOT hold store.LockFile when calling RefreshAccountToken.
func RefreshAccountToken(store *storage.StorageEngine, accountName string, force bool) (bool, error) {
	return RefreshAccountTokenWithContext(context.Background(), store, accountName, force)
}

// RefreshAccountTokenWithContext renews the OAuth token for accountName under store.LockFile when
// expired or forced, honoring ctx for lock acquisition and HTTP/CLI execution.
// Callers must NOT hold store.LockFile when calling RefreshAccountTokenWithContext.
func RefreshAccountTokenWithContext(ctx context.Context, store *storage.StorageEngine, accountName string, force bool) (bool, error) {
	if store == nil {
		return false, errors.New("storage engine is required")
	}
	if err := storage.ValidateProfileName(accountName); err != nil {
		return false, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}

	fallbackRefreshMutex.Lock()
	defer fallbackRefreshMutex.Unlock()

	if err := ctx.Err(); err != nil {
		return false, err
	}

	var refreshed bool
	lockCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	err := lock.WithLock(lockCtx, store.LockFile, 45*time.Second, func() error {
		state, err := store.LoadState()
		if err != nil {
			return err
		}

		isActive := state.Active != nil && *state.Active == accountName
		isHubActive := state.HubActive != nil && *state.HubActive == accountName
		vaultToken := store.TokenPath(accountName)

		if isActive {
			if err := SyncLiveToVaultLocked(store, state, accountName); err != nil {
				return fmt.Errorf("failed to sync live token to vault for %s: %w", accountName, err)
			}
		}
		if isHubActive {
			if err := SyncHubToVaultIfSameAccount(config.HubLiveTokenFile(""), vaultToken); err != nil {
				return fmt.Errorf("failed to sync hub token to vault for %s: %w", accountName, err)
			}
		}

		data, err := ReadTokenData(vaultToken)
		if err != nil {
			return fmt.Errorf("failed to read token for %s: %w", accountName, err)
		}

		if !force && ExtractAccessToken(data) != "" && !IsTokenExpired(data, config.DefaultTokenExpiryBufferSeconds) {
			refreshed = false
			return nil
		}

		_, revoked, nativeErr := RefreshTokenNativeWithContext(lockCtx, vaultToken, data)
		if revoked {
			return ErrTokenRevoked
		}
		if nativeErr != nil {
			if fallbackErr := refreshTokenFallbackAgyLocked(lockCtx, store, state, vaultToken); fallbackErr != nil {
				return fmt.Errorf("native refresh failed (%v); fallback refresh failed: %w", nativeErr, fallbackErr)
			}
		}

		if isActive {
			if err := SyncVaultToLiveLocked(store, state, accountName); err != nil {
				return fmt.Errorf("failed to sync refreshed token to live path: %w", err)
			}
		}
		if isHubActive {
			if _, err := SyncVaultToHubToken(vaultToken, config.HubLiveTokenFile("")); err != nil {
				return fmt.Errorf("failed to sync refreshed token to hub: %w", err)
			}
		}

		refreshed = true
		return nil
	})

	return refreshed, err
}

func refreshTokenFallbackAgyLocked(ctx context.Context, store *storage.StorageEngine, state *models.State, tokenPath string) error {
	agyPath, err := exec.LookPath("agy")
	if err != nil {
		return fmt.Errorf("agy CLI not found in PATH: %w", err)
	}

	if _, err := os.Stat(tokenPath); err != nil {
		return fmt.Errorf("token file does not exist: %w", err)
	}

	oldData, err := ReadTokenData(tokenPath)
	if err != nil {
		return fmt.Errorf("failed to read token file: %w", err)
	}
	oldAcc := ExtractAccessToken(oldData)
	oldExp := ExtractExpiry(oldData)

	absTokenPath, _ := filepath.Abs(tokenPath)
	absLiveToken, _ := filepath.Abs(store.LiveToken)

	isActiveProfile := false
	if state != nil && state.Active != nil {
		activeVault := store.TokenPath(*state.Active)
		absActiveVault, _ := filepath.Abs(activeVault)
		if absTokenPath == absActiveVault || absTokenPath == absLiveToken {
			isActiveProfile = true
		}
	}

	if isActiveProfile {
		return refreshActiveProfileWithAgy(ctx, agyPath, store.LiveToken, tokenPath, absTokenPath, absLiveToken, oldAcc, oldExp)
	}
	return refreshStandbyProfileWithAgy(ctx, agyPath, store.LiveToken, tokenPath, oldAcc, oldExp)
}

func refreshActiveProfileWithAgy(ctx context.Context, agyPath, liveToken, tokenPath, absTokenPath, absLiveToken, oldAcc, oldExp string) error {
	if absTokenPath != absLiveToken {
		if err := fsutil.CopyFileAtomic(tokenPath, liveToken); err != nil {
			return fmt.Errorf("failed to stage live token: %w", err)
		}
	}

	cmd := procutil.HeadlessCommandContext(ctx, agyPath, "models")
	runOut, runErr := cmd.CombinedOutput()

	newData, err := ReadTokenData(liveToken)
	if err != nil {
		if runErr != nil {
			return fmt.Errorf("headless agy failed (%v: %s): %w", runErr, strings.TrimSpace(string(runOut)), err)
		}
		return fmt.Errorf("failed to read renewed live token: %w", err)
	}
	newAcc := ExtractAccessToken(newData)
	newExp := ExtractExpiry(newData)
	if newAcc != "" && (oldAcc == "" || newAcc != oldAcc || newExp != oldExp) {
		if absTokenPath != absLiveToken {
			if err := fsutil.CopyFileAtomic(liveToken, tokenPath); err != nil {
				return fmt.Errorf("failed to sync renewed token to vault: %w", err)
			}
		}
		return nil
	}
	if runErr != nil {
		return fmt.Errorf("headless agy execution failed (%v): %s", runErr, strings.TrimSpace(string(runOut)))
	}
	return errors.New("headless agy execution did not renew live token")
}

func refreshStandbyProfileWithAgy(ctx context.Context, agyPath, liveToken, tokenPath, oldAcc, oldExp string) error {
	if err := fsutil.EnsurePrivateDir(filepath.Dir(liveToken)); err != nil {
		return fmt.Errorf("failed to create live token directory: %w", err)
	}

	backupPath := liveToken + fmt.Sprintf(".fallback_bak_%d_%d", os.Getpid(), time.Now().UnixNano())
	liveExisted := false
	if _, err := os.Stat(liveToken); err == nil {
		liveExisted = true
		if err := fsutil.CopyFileAtomic(liveToken, backupPath); err != nil {
			return fmt.Errorf("failed to backup live token: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("failed to stat live token %s: %w", liveToken, err)
	}

	defer func() {
		if liveExisted {
			if err := os.Rename(backupPath, liveToken); err != nil {
				fmt.Fprintf(os.Stderr, "warning: failed to restore live token backup %s: %v\n", backupPath, err)
			}
		} else {
			if err := os.Remove(liveToken); err != nil && !errors.Is(err, os.ErrNotExist) {
				fmt.Fprintf(os.Stderr, "warning: failed to remove staged live token %s: %v\n", liveToken, err)
			}
			if err := os.Remove(backupPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				fmt.Fprintf(os.Stderr, "warning: failed to remove backup token %s: %v\n", backupPath, err)
			}
		}
	}()

	if err := fsutil.CopyFileAtomic(tokenPath, liveToken); err != nil {
		return fmt.Errorf("failed to stage live token: %w", err)
	}

	cmd := procutil.HeadlessCommandContext(ctx, agyPath, "models")
	runOut, runErr := cmd.CombinedOutput()

	newData, err := ReadTokenData(liveToken)
	if err != nil {
		if runErr != nil {
			return fmt.Errorf("headless agy failed (%v: %s): %w", runErr, strings.TrimSpace(string(runOut)), err)
		}
		return fmt.Errorf("failed to read renewed live token: %w", err)
	}
	newAcc := ExtractAccessToken(newData)
	newExp := ExtractExpiry(newData)
	if newAcc == "" || (newAcc == oldAcc && newExp == oldExp) {
		if runErr != nil {
			return fmt.Errorf("headless agy execution failed (%v): %s", runErr, strings.TrimSpace(string(runOut)))
		}
		return errors.New("headless agy execution did not renew token")
	}

	if err := fsutil.CopyFileAtomic(liveToken, tokenPath); err != nil {
		return fmt.Errorf("failed to save renewed token: %w", err)
	}
	return nil
}

// RefreshAccountTokenRecorded renews accountName like RefreshAccountTokenWithContext and persists
// whether its refresh token was revoked (ErrTokenRevoked), so `promux hub status` can flag profiles
// that need a fresh login. A real refresh clears a previously recorded revocation. Callers must NOT
// hold store.LockFile.
func RefreshAccountTokenRecorded(ctx context.Context, store *storage.StorageEngine, accountName string, force bool) (bool, error) {
	refreshed, err := RefreshAccountTokenWithContext(ctx, store, accountName, force)
	switch {
	case errors.Is(err, ErrTokenRevoked):
		if recErr := setRefreshRevokedAt(ctx, store, accountName, true); recErr != nil {
			return false, errors.Join(err, recErr)
		}
	case err == nil && refreshed:
		if recErr := setRefreshRevokedAt(ctx, store, accountName, false); recErr != nil {
			return refreshed, recErr
		}
	}
	return refreshed, err
}

func setRefreshRevokedAt(ctx context.Context, store *storage.StorageEngine, accountName string, revoked bool) error {
	return store.Transaction(ctx, func(state *models.State) error {
		acct, ok := state.Accounts[accountName]
		if !ok || acct == nil {
			return nil
		}
		if !revoked {
			acct.RefreshRevokedAt = nil
			return nil
		}
		if acct.RefreshRevokedAt == nil {
			now := time.Now().UTC()
			acct.RefreshRevokedAt = &now
		}
		return nil
	})
}

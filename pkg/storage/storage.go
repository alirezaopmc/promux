package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/alirezaopmc/promux/internal/fsutil"
	"github.com/alirezaopmc/promux/pkg/config"
	"github.com/alirezaopmc/promux/pkg/lock"
	"github.com/alirezaopmc/promux/pkg/models"
)

var (
	ErrAccountNotFound    = errors.New("account not found")
	ErrLiveTokenNotFound  = errors.New("live token not found")
	ErrSrcTokenNotFound   = errors.New("source token not found")
	ErrInvalidProfileName = errors.New("invalid profile name")
)

type txContextKey struct{}

// ValidateProfileName ensures a profile name is safe for use as a directory component and CLI argument.
func ValidateProfileName(name string) error {
	if name == "" || name == "." || name == ".." {
		return fmt.Errorf("%w %q: must not be empty, '.', or '..'", ErrInvalidProfileName, name)
	}
	if len(name) > 128 {
		return fmt.Errorf("%w %q: exceeds 128 characters", ErrInvalidProfileName, name)
	}
	if strings.HasPrefix(name, "-") || strings.HasPrefix(name, ".") {
		return fmt.Errorf("%w %q: must not start with '-' or '.'", ErrInvalidProfileName, name)
	}
	if strings.ContainsAny(name, "/\\") || strings.Contains(name, "..") {
		return fmt.Errorf("%w %q: must not contain path separators or '..'", ErrInvalidProfileName, name)
	}
	for _, r := range name {
		if r == 0 || unicode.IsControl(r) || unicode.IsSpace(r) {
			return fmt.Errorf("%w %q: must not contain whitespace or control characters", ErrInvalidProfileName, name)
		}
	}
	return nil
}

type StorageEngine struct {
	Home        string
	GeminiHome  string
	AccountsDir string
	StateFile   string
	LockFile    string
	LiveToken   string
}

func New(promuxHome, geminiHome string) *StorageEngine {
	if promuxHome == "" {
		promuxHome = config.ToolHome("agy")
	}
	if geminiHome == "" {
		geminiHome = config.GeminiHome()
	}

	return &StorageEngine{
		Home:        promuxHome,
		GeminiHome:  geminiHome,
		AccountsDir: filepath.Join(promuxHome, "accounts"),
		StateFile:   filepath.Join(promuxHome, "state.json"),
		LockFile:    filepath.Join(promuxHome, "manager.lock"),
		LiveToken:   config.LiveTokenFile(geminiHome),
	}
}

// TokenPath returns the vaulted OAuth token path for the given profile name.
func (s *StorageEngine) TokenPath(name string) string {
	return filepath.Join(s.AccountsDir, name, "antigravity-oauth-token")
}

func (s *StorageEngine) LoadState() (*models.State, error) {
	data, err := os.ReadFile(s.StateFile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return models.NewState(), nil
		}
		return nil, fmt.Errorf("failed to read state file %s: %w", s.StateFile, err)
	}

	state := models.NewState()
	if err := json.Unmarshal(data, state); err != nil {
		return nil, fmt.Errorf("failed to parse state file %s: %w", s.StateFile, err)
	}
	if state.Accounts == nil {
		state.Accounts = make(map[string]*models.AccountMeta)
	}
	return state, nil
}

func (s *StorageEngine) Transaction(ctx context.Context, fn func(state *models.State) error) error {
	return s.TransactionWithContext(ctx, func(_ context.Context, state *models.State) error {
		return fn(state)
	})
}

func (s *StorageEngine) TransactionWithContext(ctx context.Context, fn func(txCtx context.Context, state *models.State) error) error {
	if txState, ok := ctx.Value(txContextKey{}).(*models.State); ok {
		return fn(ctx, txState)
	}

	return lock.WithLock(ctx, s.LockFile, config.DefaultLockTimeout, func() error {
		state, err := s.LoadState()
		if err != nil {
			return err
		}

		txCtx := context.WithValue(ctx, txContextKey{}, state)
		if err := fn(txCtx, state); err != nil {
			return err
		}

		return fsutil.WriteJSONAtomic(s.StateFile, state)
	})
}

func (s *StorageEngine) SaveProfile(name string, email, projectID *string, planType string) (*models.AccountMeta, error) {
	if err := ValidateProfileName(name); err != nil {
		return nil, err
	}
	if _, err := os.Stat(s.LiveToken); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w at %s", ErrLiveTokenNotFound, s.LiveToken)
		}
		return nil, fmt.Errorf("failed to stat live token at %s: %w", s.LiveToken, err)
	}

	if planType == "" {
		planType = "STANDARD"
	}

	var savedAcct *models.AccountMeta

	err := s.Transaction(context.Background(), func(state *models.State) error {
		destToken := s.TokenPath(name)

		if err := fsutil.CopyFileAtomic(s.LiveToken, destToken); err != nil {
			return fmt.Errorf("failed to copy live token to vault: %w", err)
		}

		now := time.Now().UTC()
		acct := &models.AccountMeta{
			Name:       name,
			Enabled:    true,
			SavedAt:    &now,
			LastUsedAt: &now,
			Email:      email,
			ProjectID:  projectID,
			PlanType:   planType,
		}

		state.Accounts[name] = acct
		if state.Active == nil || *state.Active == "" {
			state.Active = &name
		}
		savedAcct = acct
		return nil
	})

	return savedAcct, err
}

func (s *StorageEngine) SwitchProfile(name string) error {
	return s.SwitchProfileWithContext(context.Background(), name)
}

func (s *StorageEngine) SwitchProfileWithContext(ctx context.Context, name string) error {
	if err := ValidateProfileName(name); err != nil {
		return err
	}
	return s.Transaction(ctx, func(state *models.State) error {
		acct, ok := state.Accounts[name]
		if !ok || acct == nil {
			return fmt.Errorf("%w: %s", ErrAccountNotFound, name)
		}

		srcToken := s.TokenPath(name)
		if _, err := os.Stat(srcToken); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("%w at %s", ErrSrcTokenNotFound, srcToken)
			}
			return fmt.Errorf("failed to stat source token at %s: %w", srcToken, err)
		}

		if err := fsutil.CopyFileAtomic(srcToken, s.LiveToken); err != nil {
			return fmt.Errorf("failed to swap token: %w", err)
		}

		now := time.Now().UTC()
		acct.LastUsedAt = &now
		state.Active = &name
		return nil
	})
}

func (s *StorageEngine) RemoveProfile(name string) error {
	if err := ValidateProfileName(name); err != nil {
		return err
	}
	return s.Transaction(context.Background(), func(state *models.State) error {
		if _, ok := state.Accounts[name]; !ok {
			return fmt.Errorf("%w: %s", ErrAccountNotFound, name)
		}

		delete(state.Accounts, name)
		if state.Active != nil && *state.Active == name {
			state.Active = nil
		}
		if state.HubActive != nil && *state.HubActive == name {
			state.HubActive = nil
		}

		acctDir := filepath.Join(s.AccountsDir, name)
		if err := os.RemoveAll(acctDir); err != nil {
			return fmt.Errorf("failed to remove account directory %s: %w", acctDir, err)
		}
		return nil
	})
}

func (s *StorageEngine) SaveProfileFromTokenBytes(name string, tokenJSON []byte, email, projectID *string, planType string, setCLIActive, setHubActive bool) (*models.AccountMeta, error) {
	if err := ValidateProfileName(name); err != nil {
		return nil, err
	}
	if planType == "" {
		planType = "STANDARD"
	}
	var savedAcct *models.AccountMeta
	err := s.Transaction(context.Background(), func(state *models.State) error {
		destToken := s.TokenPath(name)
		if err := fsutil.WriteBytesAtomic(destToken, tokenJSON, fsutil.PrivateFilePerm); err != nil {
			return fmt.Errorf("failed to write token to vault: %w", err)
		}

		now := time.Now().UTC()
		acct := &models.AccountMeta{
			Name:       name,
			Enabled:    true,
			SavedAt:    &now,
			LastUsedAt: &now,
			Email:      email,
			ProjectID:  projectID,
			PlanType:   planType,
		}
		if existing, ok := state.Accounts[name]; ok && existing != nil && existing.SavedAt != nil {
			acct.SavedAt = existing.SavedAt
			if acct.Email == nil {
				acct.Email = existing.Email
			}
			if acct.ProjectID == nil {
				acct.ProjectID = existing.ProjectID
			}
		}

		state.Accounts[name] = acct
		if setCLIActive && (state.Active == nil || *state.Active == "") {
			state.Active = &name
		}
		if setHubActive {
			state.HubActive = &name
		}
		savedAcct = acct
		return nil
	})
	return savedAcct, err
}

func (s *StorageEngine) GetHubActiveProfile() (*models.AccountMeta, error) {
	state, err := s.LoadState()
	if err != nil {
		return nil, err
	}
	if state.HubActive == nil || *state.HubActive == "" {
		return nil, nil
	}
	acct := state.Accounts[*state.HubActive]
	if acct == nil {
		return nil, nil
	}
	return acct, nil
}

func (s *StorageEngine) GetActiveProfile() (*models.AccountMeta, error) {
	state, err := s.LoadState()
	if err != nil {
		return nil, err
	}
	if state.Active == nil || *state.Active == "" {
		return nil, nil
	}
	acct := state.Accounts[*state.Active]
	if acct == nil {
		return nil, nil
	}
	return acct, nil
}

func (s *StorageEngine) GetProfile(name string) (*models.AccountMeta, error) {
	if err := ValidateProfileName(name); err != nil {
		return nil, err
	}
	state, err := s.LoadState()
	if err != nil {
		return nil, err
	}
	acct, ok := state.Accounts[name]
	if !ok || acct == nil {
		return nil, fmt.Errorf("%w: %s", ErrAccountNotFound, name)
	}
	return acct, nil
}

package hub

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"github.com/alirezaopmc/promux/pkg/auth"
	"github.com/alirezaopmc/promux/pkg/storage"
)

// ProfileRefreshResult reports the outcome of force-renewing one saved profile's OAuth token.
type ProfileRefreshResult struct {
	Profile   string `json:"profile"`
	Refreshed bool   `json:"refreshed"`
	Revoked   bool   `json:"revoked,omitempty"`
	Error     string `json:"error,omitempty"`
}

// RefreshProfiles force-renews the OAuth token of each named profile, or of every saved profile when
// names is empty. The vault is shared, so any saved profile can become the Hub active one; when a
// target is the Hub active profile its renewed token is also written to the Hub live token file.
// A failure on one profile does not stop the others; the returned error joins every failure.
// Callers must NOT hold store.LockFile.
func RefreshProfiles(ctx context.Context, store *storage.StorageEngine, names []string) ([]ProfileRefreshResult, error) {
	if store == nil {
		return nil, errors.New("storage engine is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if len(names) == 0 {
		state, err := store.LoadState()
		if err != nil {
			return nil, err
		}
		for name := range state.Accounts {
			names = append(names, name)
		}
		sort.Strings(names)
	}

	results := make([]ProfileRefreshResult, 0, len(names))
	var errs []error
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return results, errors.Join(append(errs, err)...)
		}
		res := ProfileRefreshResult{Profile: name}
		refreshed, err := auth.RefreshAccountTokenRecorded(ctx, store, name, true)
		res.Refreshed = refreshed
		if err != nil {
			res.Revoked = errors.Is(err, auth.ErrTokenRevoked)
			res.Error = err.Error()
			if res.Revoked {
				err = fmt.Errorf("%s: %w; log in again in the Antigravity Hub app and run 'promux hub save %s'", name, err, name)
			} else {
				err = fmt.Errorf("%s: %w", name, err)
			}
			errs = append(errs, err)
		}
		results = append(results, res)
	}
	return results, errors.Join(errs...)
}

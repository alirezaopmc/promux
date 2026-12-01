package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"
	"time"

	"github.com/fatih/color"
	"github.com/spf13/cobra"

	"github.com/alirezaopmc/promux/pkg/auth"
	"github.com/alirezaopmc/promux/pkg/models"
	"github.com/alirezaopmc/promux/pkg/quota"
	"github.com/alirezaopmc/promux/pkg/storage"
	"github.com/alirezaopmc/promux/pkg/terminal"
)

type ModelQuotaRecord struct {
	Remaining5h         float64 `json:"5h_remaining"`
	Reset5h             *string `json:"5h_reset"`
	Reset5hRelative     string  `json:"5h_reset_relative"`
	RemainingWeekly     float64 `json:"weekly_remaining"`
	ResetWeekly         *string `json:"weekly_reset"`
	ResetWeeklyRelative string  `json:"weekly_reset_relative"`
}

type AccountQuotaRecord struct {
	Account   string            `json:"account"`
	Active    bool              `json:"active"`
	ProjectID string            `json:"project_id,omitempty"`
	Cached    bool              `json:"cached"`
	Gemini    *ModelQuotaRecord `json:"gemini,omitempty"`
	Error     string            `json:"error,omitempty"`
}

type quotaResultEntry struct {
	name      string
	isActive  bool
	qs        *models.QuotaSummary
	projectID string
	cached    bool
	err       error
}

func newQuotaCmd() *cobra.Command {
	var (
		accountName string
		allAccounts bool
		force       bool
		prime       bool
	)

	cmd := &cobra.Command{
		Use:   "quota [account]",
		Short: "Inspect Cloud Code Assist quota and reset countdowns",
		Example: `  # Check active profile quota
  promux quota

  # List all vaulted account quotas together in an overview table
  promux quota --all
  promux quota all

  # Check quota for a specific profile
  promux quota personal
  promux quota --account personal

  # Bypass local cache and query Google APIs live
  promux quota --all --refresh

  # Prime eligible profiles and display updated quota overview
  promux quota --all --prime

  # Export all quotas as machine-readable JSON
  promux quota --all --json`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireToolCapability("quota"); err != nil {
				return err
			}
			store := GetStorage()
			out := cmd.OutOrStdout()
			ctx := cmdContext(cmd)

			if len(args) > 0 && accountName != "" {
				return fmt.Errorf("cannot specify both positional account %q and --account %q", args[0], accountName)
			}
			if allAccounts && accountName != "" {
				return fmt.Errorf("cannot specify both --all and --account %q", accountName)
			}
			if allAccounts && len(args) > 0 {
				return fmt.Errorf("cannot specify both --all and positional account %q", args[0])
			}

			state, err := store.LoadState()
			if err != nil {
				return err
			}

			if len(args) > 0 {
				if args[0] == "all" {
					if acct, literalAllExists := state.Accounts["all"]; literalAllExists && acct != nil {
						accountName = "all"
					} else {
						allAccounts = true
					}
				} else {
					accountName = args[0]
				}
			}

			cache := quota.NewCache(store.Home)
			errOut := cmd.ErrOrStderr()

			if allAccounts {
				if prime {
					if err := runPrimeAllForQuota(ctx, out, errOut, store, cache); err != nil {
						return err
					}
				}
				return listAllQuotas(ctx, out, store, cache, state, force)
			}

			targetName := accountName
			if targetName == "" {
				if state.Active == nil || *state.Active == "" {
					return fmt.Errorf("no active profile set; use --account <name>, 'promux quota --all', or 'promux switch <name>'")
				}
				targetName = *state.Active
			}

			if prime {
				if err := runPrimeSingleForQuota(ctx, out, errOut, store, cache, targetName); err != nil {
					return err
				}
			}

			qs, _, _, err := quota.GetOrQueryQuota(ctx, store, cache, state, targetName, force)
			if err != nil {
				if !JSONOut && !Verbose {
					return errors.New(quota.FormatQuotaError(err, false))
				}
				return err
			}

			if JSONOut {
				return writeJSON(out, qs)
			}

			printQuota(out, targetName, qs)
			return nil
		},
	}

	cmd.Flags().StringVarP(&accountName, "account", "a", "", "Target account profile (defaults to active)")
	cmd.Flags().BoolVarP(&allAccounts, "all", "A", false, "Inspect quota for all profiles in the vault")
	cmd.Flags().BoolVarP(&force, "refresh", "r", false, "Bypass cache and force live inspection")
	cmd.Flags().BoolVarP(&prime, "prime", "p", false, "Prime accounts that have reset weekly quota before displaying")

	return cmd
}

func runPrimeAllForQuota(ctx context.Context, out, errOut io.Writer, store *storage.StorageEngine, cache *quota.QuotaCache) error {
	results, err := primeAllEligibleFunc(ctx, store, cache, false)
	if err != nil {
		return err
	}
	if JSONOut {
		for _, r := range results {
			if r.Primed && r.Error != "" {
				cleanWarn := quota.FormatQuotaError(errors.New(r.Error), Verbose)
				fmt.Fprintf(errOut, "warning: primed weekly quota for profile '%s' with warning: %s\n", r.Account, cleanWarn)
			} else if !r.Primed && r.Error != "" {
				cleanErr := quota.FormatPrimeError(errors.New(r.Error), Verbose)
				fmt.Fprintf(errOut, "warning: failed to prime profile '%s': %s\n", r.Account, cleanErr)
			}
		}
		return nil
	}
	printed := false
	for _, r := range results {
		if r.Primed {
			if r.Error != "" {
				cleanWarn := quota.FormatQuotaError(errors.New(r.Error), Verbose)
				fmt.Fprintf(out, "⚡ Primed weekly quota for profile '%s' (warning: %s)\n", r.Account, cleanWarn)
			} else {
				fmt.Fprintf(out, "⚡ Primed weekly quota for profile '%s'\n", r.Account)
			}
			printed = true
		} else if r.Error != "" {
			cleanErr := quota.FormatPrimeError(errors.New(r.Error), Verbose)
			fmt.Fprintf(out, "✗ Failed to prime profile '%s': %s\n", r.Account, cleanErr)
			printed = true
		}
	}
	if printed {
		fmt.Fprintln(out)
	}
	return nil
}

func runPrimeSingleForQuota(ctx context.Context, out, errOut io.Writer, store *storage.StorageEngine, cache *quota.QuotaCache, targetName string) error {
	res, err := primeAccountFunc(ctx, store, cache, targetName, false)
	if err != nil {
		if res == nil {
			if !JSONOut && !Verbose {
				return errors.New(quota.FormatPrimeError(err, false))
			}
			return err
		}
		cleanErr := quota.FormatPrimeError(err, Verbose)
		if JSONOut {
			fmt.Fprintf(errOut, "warning: failed to prime profile '%s': %s\n", targetName, cleanErr)
		} else {
			fmt.Fprintf(out, "✗ Failed to prime profile '%s': %s\n\n", targetName, cleanErr)
		}
		return nil
	}
	if res != nil && res.Primed {
		if JSONOut {
			if res.Error != "" {
				cleanWarn := quota.FormatQuotaError(errors.New(res.Error), Verbose)
				fmt.Fprintf(errOut, "warning: primed weekly quota for profile '%s' with warning: %s\n", targetName, cleanWarn)
			}
			return nil
		}
		if res.Error != "" {
			cleanWarn := quota.FormatQuotaError(errors.New(res.Error), Verbose)
			fmt.Fprintf(out, "⚡ Primed weekly quota for profile '%s' (warning: %s)\n\n", targetName, cleanWarn)
		} else {
			fmt.Fprintf(out, "⚡ Primed weekly quota for profile '%s'\n\n", targetName)
		}
	} else if res != nil && res.Error != "" {
		cleanErr := quota.FormatPrimeError(errors.New(res.Error), Verbose)
		if JSONOut {
			fmt.Fprintf(errOut, "warning: failed to prime profile '%s': %s\n", targetName, cleanErr)
		} else {
			fmt.Fprintf(out, "✗ Failed to prime profile '%s': %s\n\n", targetName, cleanErr)
		}
	}
	return nil
}

func listAllQuotas(ctx context.Context, out io.Writer, store *storage.StorageEngine, cache *quota.QuotaCache, state *models.State, force bool) error {
	if state == nil {
		var err error
		state, err = store.LoadState()
		if err != nil {
			return err
		}
	}

	accountNames := make([]string, 0, len(state.Accounts))
	for name, acct := range state.Accounts {
		if acct != nil {
			accountNames = append(accountNames, name)
		}
	}
	if len(accountNames) == 0 {
		if JSONOut {
			return writeJSON(out, []AccountQuotaRecord{})
		}
		fmt.Fprintln(out, "No profiles registered in vault.")
		return nil
	}
	sort.Strings(accountNames)

	results := make([]quotaResultEntry, len(accountNames))
	var wg sync.WaitGroup

	for i, name := range accountNames {
		wg.Add(1)
		go func(idx int, acctName string) {
			defer wg.Done()
			isActive := state.Active != nil && *state.Active == acctName
			qs, projID, wasCached, err := quota.GetOrQueryQuota(ctx, store, cache, state, acctName, force)
			results[idx] = quotaResultEntry{
				name:      acctName,
				isActive:  isActive,
				qs:        qs,
				projectID: projID,
				cached:    wasCached,
				err:       err,
			}
		}(i, name)
	}
	wg.Wait()

	now := time.Now().UTC()
	if JSONOut {
		return writeQuotaAllJSON(out, results, now)
	}
	return renderQuotaTable(out, results, now)
}

func writeQuotaAllJSON(out io.Writer, results []quotaResultEntry, now time.Time) error {
	records := make([]AccountQuotaRecord, len(results))
	for i, res := range results {
		rec := AccountQuotaRecord{
			Account:   res.name,
			Active:    res.isActive,
			ProjectID: res.projectID,
			Cached:    res.cached,
		}
		if res.err != nil {
			rec.Error = res.err.Error()
		} else if res.qs != nil {
			rec.Gemini = &ModelQuotaRecord{
				Remaining5h:         res.qs.Gemini5hRemaining,
				Reset5h:             res.qs.Gemini5hReset,
				Reset5hRelative:     formatResetRelative(res.qs.Gemini5hReset, now),
				RemainingWeekly:     res.qs.GeminiWeeklyRemaining,
				ResetWeekly:         res.qs.GeminiWeeklyReset,
				ResetWeeklyRelative: formatResetRelative(res.qs.GeminiWeeklyReset, now),
			}
		}
		records[i] = rec
	}
	return writeJSON(out, records)
}

func renderQuotaTable(out io.Writer, results []quotaResultEntry, now time.Time) error {
	tbl := terminal.NewTable("  PROFILE", "5H", "WK")
	for _, res := range results {
		prefix := " "
		if res.isActive {
			prefix = color.GreenString("*")
		}

		prefixName := fmt.Sprintf("%s %s", prefix, res.name)

		if res.err != nil || res.qs == nil {
			errStr := color.RedString("[ERROR]")
			tbl.AddRow(prefixName, errStr, "-")
			continue
		}

		g5 := formatOverviewCell(res.qs.Gemini5hRemaining, res.qs.Gemini5hReset, now)
		gw := formatOverviewCell(res.qs.GeminiWeeklyRemaining, res.qs.GeminiWeeklyReset, now)

		tbl.AddRow(prefixName, g5, gw)
	}
	return tbl.Render(out)
}

func colorByFraction(fraction float64, text string) string {
	if fraction > 0.5 {
		return color.GreenString(text)
	}
	if fraction > 0.2 {
		return color.YellowString(text)
	}
	return color.RedString(text)
}

func formatOverviewCell(fraction float64, resetStr *string, now time.Time) string {
	pctRaw := quota.FormatWholePercentage(fraction)
	pct := colorByFraction(fraction, fmt.Sprintf("%4s", pctRaw))

	if resetStr != nil && *resetStr != "" {
		if t, ok := quota.ParseResetTimestamp(*resetStr); ok {
			countdown := quota.FormatCompactResetDuration(t, now)
			if countdown != "" && countdown != "-" && countdown != "now" {
				return fmt.Sprintf("%s (%s)", pct, countdown)
			}
		}
	}

	return pct
}

func formatResetRelative(resetStr *string, now time.Time) string {
	if resetStr != nil && *resetStr != "" {
		if t, ok := quota.ParseResetTimestamp(*resetStr); ok {
			dur := quota.FormatResetDuration(t, now)
			if dur != "" && dur != "now" {
				return dur
			}
		}
	}
	return "-"
}

func printQuota(w io.Writer, name string, qs *models.QuotaSummary) {
	fmt.Fprintf(w, "Quota Summary for Profile: %s\n\n", color.CyanString(name))

	now := time.Now().UTC()

	formatWindow := func(fraction float64, resetStr *string) string {
		pct := colorByFraction(fraction, quota.FormatPercentage(fraction))

		if resetStr != nil && *resetStr != "" {
			if t, ok := quota.ParseResetTimestamp(*resetStr); ok {
				dur := quota.FormatResetDuration(t, now)
				if dur != "" && dur != "-" && dur != "now" {
					return fmt.Sprintf("%s (resets in %s)", pct, dur)
				}
			}
		}
		return fmt.Sprintf("%s (-)", pct)
	}

	fmt.Fprintln(w, "Gemini Models:")
	fmt.Fprintf(w, "  • 5-Hour Window: %s\n", formatWindow(qs.Gemini5hRemaining, qs.Gemini5hReset))
	fmt.Fprintf(w, "  • Weekly Window: %s\n", formatWindow(qs.GeminiWeeklyRemaining, qs.GeminiWeeklyReset))
}

func newRefreshCmd() *cobra.Command {
	var force bool

	cmd := &cobra.Command{
		Use:   "refresh [account]",
		Short: "Force an OAuth token refresh for the active or named profile",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireToolCapability("refresh"); err != nil {
				return err
			}
			store := GetStorage()
			targetName := ""
			if len(args) > 0 {
				targetName = args[0]
			} else {
				active, err := store.GetActiveProfile()
				if err != nil {
					return err
				}
				if active == nil {
					return fmt.Errorf("no active profile set")
				}
				targetName = active.Name
			}

			refreshed, err := auth.RefreshAccountTokenWithContext(cmdContext(cmd), store, targetName, force)
			if err != nil {
				return err
			}

			out := cmd.OutOrStdout()
			if JSONOut {
				return writeJSON(out, map[string]any{
					"account":   targetName,
					"refreshed": refreshed,
				})
			}

			if refreshed {
				fmt.Fprintf(out, "✓ Successfully refreshed OAuth credentials for '%s'\n", targetName)
			} else {
				fmt.Fprintf(out, "• Credentials for '%s' are still valid (use --force to renew now)\n", targetName)
			}
			return nil
		},
	}

	cmd.Flags().BoolVarP(&force, "force", "f", false, "Force renewal even if not expired")

	return cmd
}

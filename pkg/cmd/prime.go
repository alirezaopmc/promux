package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"time"

	"github.com/fatih/color"
	"github.com/spf13/cobra"

	"github.com/alirezaopmc/promux/pkg/models"
	"github.com/alirezaopmc/promux/pkg/quota"
	"github.com/alirezaopmc/promux/pkg/storage"
)

var (
	primeAccountFunc     = quota.PrimeAccount
	primeAllEligibleFunc = quota.PrimeAllEligible
	queryQuotaFunc       = quota.QueryAccountQuota
)

func newPrimeCmd() *cobra.Command {
	var (
		force  bool
		dryRun bool
	)

	cmd := &cobra.Command{
		Use:   "prime [account]",
		Short: "Prime weekly quota reset countdowns via minimal headless turns",
		Long: `Prime weekly quota reset countdowns by detecting accounts whose weekly quota has reset
(or has floating 100% capacity) and executing a minimal headless prompt turn under lock to fix the 7-day reset countdown.`,
		Example: `  # Prime all eligible profiles that have reset or have floating quota
  promux prime

  # Prime with detailed verbose output
  promux prime -v

  # Prime a specific vaulted account
  promux prime personal

  # Check which profiles are eligible without sending prompt tokens
  promux prime --dry-run

  # Force priming even if an active countdown is already ticking
  promux prime --force

  # Output results in machine-readable JSON
  promux prime --json`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireToolCapability("prime"); err != nil {
				return err
			}
			store := GetStorage()
			out := cmd.OutOrStdout()
			ctx := cmdContext(cmd)
			cache := quota.NewCache(store.Home)

			state, err := store.LoadState()
			if err != nil {
				return fmt.Errorf("failed to load state: %w", err)
			}

			targetAccounts, err := resolvePrimeTargets(state, args)
			if err != nil {
				return err
			}
			if len(targetAccounts) == 0 {
				if JSONOut {
					return writeJSON(out, []quota.PrimeResult{})
				}
				fmt.Fprintln(out, "No profiles registered in vault.")
				return nil
			}

			if !JSONOut {
				if len(targetAccounts) > 1 {
					fmt.Fprintf(out, "Checking weekly quota status across %d profiles...\n", len(targetAccounts))
				} else {
					fmt.Fprintf(out, "Checking weekly quota status for profile '%s'...\n", targetAccounts[0])
				}
			}

			results := make([]quota.PrimeResult, 0, len(targetAccounts))
			var primedCount, skippedCount, errorCount int
			now := time.Now().UTC()

			errOut := cmd.ErrOrStderr()
			for _, name := range targetAccounts {
				res, pDelta, sDelta, eDelta := runPrimeForAccount(ctx, out, errOut, store, cache, name, now, force, dryRun)
				primedCount += pDelta
				skippedCount += sDelta
				errorCount += eDelta
				if res != nil {
					results = append(results, *res)
				}
			}

			if JSONOut {
				return writeJSON(out, results)
			}

			printPrimeSummary(out, dryRun, primedCount, skippedCount, errorCount)
			return nil
		},
	}

	cmd.Flags().BoolVarP(&force, "force", "f", false, "Force priming even if an active countdown is already ticking")
	cmd.Flags().BoolVarP(&dryRun, "dry-run", "n", false, "Check eligibility and list accounts without sending tokens")

	return cmd
}

func resolvePrimeTargets(state *models.State, args []string) ([]string, error) {
	if len(args) > 0 {
		arg := args[0]
		if arg == "all" {
			if acct, literalAllExists := state.Accounts["all"]; literalAllExists && acct != nil {
				return []string{"all"}, nil
			}
		} else {
			if acct, exists := state.Accounts[arg]; !exists || acct == nil {
				return nil, fmt.Errorf("profile '%s' not found in vault", arg)
			}
			return []string{arg}, nil
		}
	}

	if len(state.Accounts) == 0 {
		return nil, nil
	}

	targetAccounts := make([]string, 0, len(state.Accounts))
	for name, acct := range state.Accounts {
		if acct != nil {
			targetAccounts = append(targetAccounts, name)
		}
	}
	sort.Strings(targetAccounts)
	return targetAccounts, nil
}

func runPrimeForAccount(ctx context.Context, out, errOut io.Writer, store *storage.StorageEngine, cache *quota.QuotaCache, name string, now time.Time, force, dryRun bool) (*quota.PrimeResult, int, int, int) {
	var qs *models.QuotaSummary
	if cache != nil {
		qs, _ = cache.Get(name)
	}
	if qs == nil && !force {
		var qErr error
		qs, qErr = queryQuotaFunc(ctx, store, name)
		if qErr != nil {
			cleanErr := quota.FormatQuotaError(qErr, Verbose)
			if !JSONOut {
				fmt.Fprintf(out, "%s %s: failed to query quota: %s\n", color.RedString("✗"), name, cleanErr)
			}
			return &quota.PrimeResult{
				Account: name,
				Primed:  false,
				Error:   cleanErr,
			}, 0, 0, 1
		}
		if cache != nil && qs != nil {
			if setErr := cache.Set(name, qs); setErr != nil {
				fmt.Fprintf(errOut, "warning: failed to update quota cache for %s: %v\n", name, setErr)
			}
		}
	}

	eligible, reason := quota.IsEligibleForPrime(qs, now, force)
	if dryRun {
		if eligible {
			if !JSONOut {
				fmt.Fprintf(out, "%s %s: %s (would prime)\n", color.YellowString("⚡"), name, reason)
			}
			return &quota.PrimeResult{Account: name, Primed: false, Reason: reason}, 1, 0, 0
		}
		if !JSONOut {
			fmt.Fprintf(out, "%s %s: %s - skipped\n", color.GreenString("✓"), name, reason)
		}
		return &quota.PrimeResult{Account: name, Primed: false, Reason: reason}, 0, 1, 0
	}

	if !eligible {
		if !JSONOut {
			fmt.Fprintf(out, "%s %s: %s - skipped\n", color.GreenString("✓"), name, reason)
		}
		return &quota.PrimeResult{Account: name, Primed: false, Reason: reason}, 0, 1, 0
	}

	if !JSONOut {
		fmt.Fprintf(out, "%s %s: %s -> Priming via agy...\n", color.YellowString("⚡"), name, reason)
	}

	res, pErr := primeAccountFunc(ctx, store, cache, name, force)
	if pErr != nil {
		cleanErr := quota.FormatPrimeError(pErr, Verbose)
		if !JSONOut {
			fmt.Fprintf(out, "%s [%s] Priming failed: %s\n", color.RedString("✗"), name, cleanErr)
		}
		return &quota.PrimeResult{
			Account: name,
			Primed:  false,
			Reason:  reason,
			Error:   cleanErr,
		}, 0, 0, 1
	}

	if res != nil && res.Primed {
		if !JSONOut {
			if res.NewReset != nil && *res.NewReset != "" {
				rel := formatResetRelative(res.NewReset, time.Now().UTC())
				fmt.Fprintf(out, "   [%s] Token primed! New weekly reset: %s (%s)\n", name, *res.NewReset, rel)
			} else if res.Error != "" {
				cleanWarn := quota.FormatQuotaError(errors.New(res.Error), Verbose)
				fmt.Fprintf(out, "   [%s] Token primed! (warning: quota refresh delayed: %s)\n", name, cleanWarn)
			} else {
				fmt.Fprintf(out, "   [%s] Token primed!\n", name)
			}
		}
		return res, 1, 0, 0
	}

	if res != nil && !JSONOut {
		fmt.Fprintf(out, "%s %s: %s - skipped\n", color.GreenString("✓"), name, res.Reason)
	}
	return res, 0, 1, 0
}

func printPrimeSummary(out io.Writer, dryRun bool, primedCount, skippedCount, errorCount int) {
	if dryRun {
		if errorCount > 0 {
			fmt.Fprintf(out, "\nSummary: %s would be primed, %s, %s (dry-run).\n",
				pluralize(primedCount, "account", "accounts"),
				pluralize(skippedCount, "account skipped", "accounts skipped"),
				pluralize(errorCount, "error", "errors"))
		} else {
			fmt.Fprintf(out, "\nSummary: %s would be primed, %s (dry-run).\n",
				pluralize(primedCount, "account", "accounts"),
				pluralize(skippedCount, "account skipped", "accounts skipped"))
		}
		return
	}
	if errorCount > 0 {
		fmt.Fprintf(out, "\nSummary: %s primed, %s, %s.\n",
			pluralize(primedCount, "account", "accounts"),
			pluralize(skippedCount, "account skipped", "accounts skipped"),
			pluralize(errorCount, "error", "errors"))
	} else {
		fmt.Fprintf(out, "\nSummary: %s primed, %s.\n",
			pluralize(primedCount, "account", "accounts"),
			pluralize(skippedCount, "account skipped", "accounts skipped"))
	}
}

func pluralize(count int, singular, plural string) string {
	if count == 1 {
		return fmt.Sprintf("1 %s", singular)
	}
	return fmt.Sprintf("%d %s", count, plural)
}

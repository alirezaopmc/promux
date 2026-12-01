package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/fatih/color"
	"github.com/spf13/cobra"

	"github.com/alirezaopmc/promux/pkg/failover"
	"github.com/alirezaopmc/promux/pkg/watcher"
)

func newWatchCmd() *cobra.Command {
	var autoPrime bool

	cmd := &cobra.Command{
		Use:   "watch",
		Short: "Start the real-time background log watcher and failover daemon",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireToolCapability("watch"); err != nil {
				return err
			}
			store := GetStorage()
			fo := failover.New(store)
			w := watcher.NewLogWatcher(store, fo, store.GeminiHome)
			w.AutoPrime = autoPrime

			ctx, stop := signal.NotifyContext(cmdContext(cmd), os.Interrupt, syscall.SIGTERM)
			defer stop()

			out := cmd.OutOrStdout()
			fmt.Fprintln(out, color.GreenString("Starting Promux log watcher daemon..."))
			fmt.Fprintf(out, "Watching logs in: %s\n", store.GeminiHome)
			if autoPrime {
				fmt.Fprintln(out, color.CyanString("Auto-priming enabled for weekly quota reset."))
			}
			fmt.Fprintln(out, "Press Ctrl+C to exit.")

			err := w.RunForever(ctx, func(m watcher.LogMatch) {
				fmt.Fprintf(out, "[%s] Quota wall detected: %s (reset hint: %s)\n",
					timeNow(), color.YellowString(m.Pattern), m.ResetHint)
			})
			if err != nil && !errors.Is(err, context.Canceled) {
				return err
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&autoPrime, "auto-prime", false, "Automatically prime weekly quota resets in the background")

	return cmd
}

func timeNow() string {
	return time.Now().Format("15:04:05")
}

package cmd

import (
	"fmt"
	"os"

	"github.com/fatih/color"
	"github.com/spf13/cobra"

	"github.com/alirezaopmc/promux/pkg/config"
	"github.com/alirezaopmc/promux/pkg/storage"
)

var (
	Version  = "1.2.1"
	ToolName = "agy"
	JSONOut  = false
	Verbose  = false
	NoColor  = false
)

func applyColorFlags() {
	if NoColor || os.Getenv("NO_COLOR") != "" {
		color.NoColor = true
	}
}

func GetStorage() *storage.StorageEngine {
	toolHome := config.ToolHome(ToolName)
	return storage.New(toolHome, config.GeminiHome())
}

var RootCmd = &cobra.Command{
	Use:     "promux",
	Version: Version,
	Short:   "Promux: Antigravity CLI Profile Multiplexer & Quota Failover Daemon",
	Long: `Promux is a zero-runtime-dependency profile multiplexer, quota inspector,
and autonomous failover engine for Google Antigravity CLI (agy) and Antigravity Hub.`,
	SilenceUsage:  true,
	SilenceErrors: true,
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		applyColorFlags()
		return validateToolName(ToolName)
	},
}

func init() {
	RootCmd.Version = Version
	RootCmd.SetVersionTemplate("promux version {{.Version}}\n")

	RootCmd.PersistentFlags().StringVarP(&ToolName, "tool", "t", "agy", "Target tool (agy; planned: claude, codex, cursor)")
	RootCmd.PersistentFlags().BoolVar(&JSONOut, "json", false, "Output results in JSON format")
	RootCmd.PersistentFlags().BoolVarP(&Verbose, "verbose", "v", false, "Enable verbose output")
	RootCmd.PersistentFlags().BoolVar(&NoColor, "no-color", false, "Disable ANSI color output")

	RootCmd.AddCommand(newProfileCmd())
	RootCmd.AddCommand(newQuotaCmd())
	RootCmd.AddCommand(newPrimeCmd())
	RootCmd.AddCommand(newWatchCmd())
	RootCmd.AddCommand(newRunCmd())
	RootCmd.AddCommand(newToolsCmd())
	RootCmd.AddCommand(newVersionCmd())
	RootCmd.AddCommand(newHubCmd())

	// Top-level aliases for default agy usage
	RootCmd.AddCommand(newListCmd())
	RootCmd.AddCommand(newSaveCmd())
	RootCmd.AddCommand(newSwitchCmd())
	RootCmd.AddCommand(newNextCmd())
	RootCmd.AddCommand(newWhoamiCmd())
	RootCmd.AddCommand(newRemoveCmd())
	RootCmd.AddCommand(newRefreshCmd())
}

func Execute() {
	if err := RootCmd.Execute(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

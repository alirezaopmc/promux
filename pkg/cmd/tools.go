package cmd

import (
	"fmt"
	"slices"
	"strings"

	"github.com/fatih/color"
	"github.com/spf13/cobra"

	"github.com/alirezaopmc/promux/pkg/terminal"
)

type ToolInfo struct {
	Name        string   `json:"name"`
	DisplayName string   `json:"display_name"`
	Status      string   `json:"status"`
	Features    []string `json:"features"`
}

var SupportedTools = []ToolInfo{
	{
		Name:        "agy",
		DisplayName: "Google Antigravity CLI",
		Status:      "active",
		Features:    []string{"vault", "quota", "prime", "watch", "run", "refresh", "hub"},
	},
	{
		Name:        "claude",
		DisplayName: "Anthropic Claude Code",
		Status:      "planned",
		Features:    []string{},
	},
	{
		Name:        "codex",
		DisplayName: "OpenAI Codex CLI",
		Status:      "planned",
		Features:    []string{},
	},
	{
		Name:        "cursor",
		DisplayName: "Cursor CLI",
		Status:      "planned",
		Features:    []string{},
	},
}

func findTool(name string) (ToolInfo, bool) {
	for _, t := range SupportedTools {
		if t.Name == name {
			return t, true
		}
	}
	return ToolInfo{}, false
}

func validateToolName(name string) error {
	if _, ok := findTool(name); ok {
		return nil
	}
	names := make([]string, 0, len(SupportedTools))
	for _, t := range SupportedTools {
		names = append(names, t.Name)
	}
	return fmt.Errorf("unknown tool %q (supported: %s)", name, strings.Join(names, ", "))
}

func requireToolCapability(cap string) error {
	if err := validateToolName(ToolName); err != nil {
		return err
	}
	tool, _ := findTool(ToolName)
	if slices.Contains(tool.Features, cap) {
		return nil
	}
	return fmt.Errorf("tool %q does not support %q yet (currently only 'agy' is active)", ToolName, cap)
}

func newToolsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "tools [list]",
		Short: "List supported developer AI CLI tools and capabilities",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 && args[0] != "list" {
				return fmt.Errorf("unknown subcommand %q for \"tools\" (expected \"list\")", args[0])
			}
			out := cmd.OutOrStdout()
			if JSONOut {
				return writeJSON(out, SupportedTools)
			}

			tbl := terminal.NewTable("  TOOL", "NAME", "STATUS", "CAPABILITIES")

			for _, t := range SupportedTools {
				prefix := " "
				if t.Name == ToolName {
					prefix = color.GreenString("✓")
				}
				statusStr := t.Status
				if t.Status == "active" {
					statusStr = color.GreenString(statusStr)
				}
				caps := "none"
				if len(t.Features) > 0 {
					caps = fmt.Sprintf("%v", t.Features)
				}
				tbl.AddRow(fmt.Sprintf("%s %s", prefix, t.Name), t.DisplayName, statusStr, caps)
			}
			return tbl.Render(out)
		},
	}
}

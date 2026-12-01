package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fatih/color"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/alirezaopmc/promux/pkg/models"
)

var testCLIMu sync.Mutex

func resetCmdFlags(c *cobra.Command) {
	c.Flags().VisitAll(func(f *pflag.Flag) {
		_ = f.Value.Set(f.DefValue)
		f.Changed = false
	})
	for _, child := range c.Commands() {
		resetCmdFlags(child)
	}
}

func executeCommand(args ...string) (string, error) {
	testCLIMu.Lock()
	origNoColor := color.NoColor
	defer func() {
		color.NoColor = origNoColor
		NoColor = false
		testCLIMu.Unlock()
	}()

	resetCmdFlags(RootCmd)
	ToolName = "agy"
	JSONOut = false
	Verbose = false
	NoColor = false

	buf := new(bytes.Buffer)
	RootCmd.SetOut(buf)
	RootCmd.SetErr(buf)
	RootCmd.SetArgs(args)

	err := RootCmd.Execute()
	return buf.String(), err
}

func TestCLIVersion(t *testing.T) {
	out, err := executeCommand("version")
	if err != nil {
		t.Fatalf("version command failed: %v", err)
	}
	expected := "promux version " + Version + "\n"
	if out != expected {
		t.Fatalf("unexpected version output: %s, expected %s", out, expected)
	}

	// Verify --version flag on RootCmd works
	out, err = executeCommand("--version")
	if err != nil {
		t.Fatalf("--version flag failed: %v", err)
	}
	if out != expected {
		t.Fatalf("unexpected --version output: %q, expected %q", out, expected)
	}

	// Verify `promux version` writes strictly to stdout, not stderr
	stdout, stderr, err := executeCommandStreams("version")
	if err != nil {
		t.Fatalf("version stream check failed: %v", err)
	}
	if stdout != expected || stderr != "" {
		t.Fatalf("expected version on stdout=%q with empty stderr, got stdout=%q stderr=%q", expected, stdout, stderr)
	}
}

func TestCLINoColorAndFlagValidation(t *testing.T) {
	setupTestEnv(t)

	// Force color on initially, then verify --no-color disables it for both root and hub commands
	origNoColor := color.NoColor
	color.NoColor = false
	defer func() { color.NoColor = origNoColor }()

	if _, err := executeCommand("--no-color", "version"); err != nil {
		t.Fatalf("--no-color version failed: %v", err)
	}
	if _, err := executeCommand("save", "alpha"); err != nil {
		t.Fatalf("save alpha failed: %v", err)
	}

	color.NoColor = false
	out, err := executeCommand("list", "--no-color")
	if err != nil {
		t.Fatalf("list --no-color failed: %v", err)
	}
	if strings.Contains(out, "\x1b[") {
		t.Fatalf("expected no ANSI codes with --no-color, got %q", out)
	}

	color.NoColor = false
	hubOut, err := executeCommand("hub", "status", "--no-color")
	if err != nil {
		t.Fatalf("hub status --no-color failed: %v", err)
	}
	if strings.Contains(hubOut, "\x1b[") {
		t.Fatalf("expected no ANSI codes on hub status --no-color, got %q", hubOut)
	}

	// NO_COLOR env var also disables color
	t.Setenv("NO_COLOR", "1")
	color.NoColor = false
	outEnv, err := executeCommand("list")
	if err != nil {
		t.Fatalf("list with NO_COLOR=1 failed: %v", err)
	}
	if strings.Contains(outEnv, "\x1b[") {
		t.Fatalf("expected no ANSI codes with NO_COLOR=1, got %q", outEnv)
	}

	// promux quota --all <account> must reject ambiguous positional arg
	if _, err := executeCommand("quota", "--all", "alpha"); err == nil || !strings.Contains(err.Error(), "cannot specify both --all") {
		t.Fatalf("expected error for 'quota --all alpha', got %v", err)
	}

	// promux tools <unknown> must reject invalid subcommand
	if _, err := executeCommand("tools", "bogus"); err == nil || !strings.Contains(err.Error(), "unknown subcommand") {
		t.Fatalf("expected error for 'tools bogus', got %v", err)
	}
}

func TestCLIProfileWorkflow(t *testing.T) {
	tmpDir := t.TempDir()
	geminiDir := filepath.Join(tmpDir, "gemini")
	_ = os.MkdirAll(geminiDir, 0755)

	t.Setenv("PROMUX_HOME", tmpDir)
	t.Setenv("PROMUX_GEMINI_HOME", geminiDir)

	liveToken := filepath.Join(geminiDir, "antigravity-oauth-token")
	_ = os.WriteFile(liveToken, []byte(`{"access_token": "cli-test-token"}`), 0600)

	// Save profile
	out, err := executeCommand("save", "my-profile", "--email", "cli@example.com")
	if err != nil {
		t.Fatalf("save failed: %v (output: %s)", err, out)
	}

	// Whoami
	out, err = executeCommand("whoami")
	if err != nil {
		t.Fatalf("whoami failed: %v (output: %s)", err, out)
	}

	// List
	out, err = executeCommand("list")
	if err != nil {
		t.Fatalf("list failed: %v (output: %s)", err, out)
	}

	// Tools
	out, err = executeCommand("tools")
	if err != nil {
		t.Fatalf("tools failed: %v (output: %s)", err, out)
	}
}

func TestFormatOverviewCell(t *testing.T) {
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)

	// Missing reset timestamp omits "(-)" and uses whole percentage
	res := formatOverviewCell(1.0, nil, now)
	if !strings.Contains(res, "100%") || strings.Contains(res, "(-)") {
		t.Fatalf("expected '100%%' without '(-)', got %q", res)
	}

	// Active countdown formats with compact duration (no spaces)
	future := now.Add(2*time.Hour + 15*time.Minute).Format(time.RFC3339)
	resWithCountdown := formatOverviewCell(0.85, &future, now)
	if !strings.Contains(resWithCountdown, "85%") || !strings.Contains(resWithCountdown, "(2h15m)") {
		t.Fatalf("expected '85%% (2h15m)', got %q", resWithCountdown)
	}
}

func TestPrintQuotaGeminiWeeklyFormatWhenNil(t *testing.T) {
	buf := new(bytes.Buffer)
	qs := models.NewQuotaSummary()
	qs.Gemini5hRemaining = 0.90
	qs.GeminiWeeklyReset = nil // no active weekly countdown

	printQuota(buf, "test-account", qs)
	out := buf.String()

	if !strings.Contains(out, "Gemini Models:") {
		t.Fatalf("expected 'Gemini Models:' in output: %s", out)
	}
	if strings.Contains(out, "Third-Party Models:") {
		t.Fatalf("unexpected 'Third-Party Models:' in output: %s", out)
	}
	if !strings.Contains(out, "• Weekly Window: 100.0% (-)") {
		t.Fatalf("expected '• Weekly Window: 100.0%% (-)' in output: %s", out)
	}
}

func TestCLINilAccountMetaSafeAcrossCommands(t *testing.T) {
	setupTestEnv(t)
	store := GetStorage()
	if err := os.MkdirAll(store.Home, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.StateFile, []byte(`{"active":"ghost","accounts":{"ghost":null}}`), 0600); err != nil {
		t.Fatal(err)
	}

	out, err := executeCommand("list")
	if err != nil {
		t.Fatalf("list failed with nil AccountMeta: %v", err)
	}
	if !strings.Contains(out, "No profiles saved") {
		t.Fatalf("expected empty profile notice when only nil entry exists, got %q", out)
	}

	out, err = executeCommand("quota", "--all", "--json")
	if err != nil {
		t.Fatalf("quota --all --json failed with nil AccountMeta: %v", err)
	}
	if strings.TrimSpace(out) != "[]" {
		t.Fatalf("expected empty JSON array for quota --all with only nil entry, got %q", out)
	}

	out, err = executeCommand("prime", "--dry-run")
	if err != nil {
		t.Fatalf("prime --dry-run failed with nil AccountMeta: %v", err)
	}
	if !strings.Contains(out, "No profiles registered in vault.") {
		t.Fatalf("expected empty vault notice for prime with only nil entry, got %q", out)
	}

	if _, err := executeCommand("prime", "ghost"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected not found error for nil AccountMeta target in prime, got %v", err)
	}
}

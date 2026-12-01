package cmd

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestWatchCmdAutoPrimeFlag(t *testing.T) {
	cmd := newWatchCmd()
	flag := cmd.Flags().Lookup("auto-prime")
	if flag == nil {
		t.Fatal("expected --auto-prime flag to be registered on watch command")
	}
	if flag.DefValue != "false" {
		t.Errorf("expected --auto-prime default value to be 'false', got %s", flag.DefValue)
	}

	buf := new(bytes.Buffer)
	cmd.SetOut(buf)
	cmd.SetArgs([]string{"--help"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("unexpected error on help: %v", err)
	}
	if !bytes.Contains(buf.Bytes(), []byte("--auto-prime")) {
		t.Errorf("expected help text to mention --auto-prime, got: %s", buf.String())
	}
}

func TestWatchCmdGracefulCancelExitsCleanlyAndUsesCmdStdout(t *testing.T) {
	setupTestEnv(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel immediately so watch exits cleanly on ctx.Done()

	buf := new(bytes.Buffer)
	cmd := newWatchCmd()
	cmd.SetOut(buf)
	cmd.SetErr(buf)
	cmd.SetContext(ctx)

	if err := cmd.Execute(); err != nil {
		t.Fatalf("expected watch to return nil on context.Canceled, got: %v", err)
	}
	if !strings.Contains(buf.String(), "Starting Promux log watcher daemon...") {
		t.Fatalf("expected watch banner written to cmd.OutOrStdout(), got: %q", buf.String())
	}
}

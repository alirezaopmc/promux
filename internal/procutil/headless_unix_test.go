//go:build !windows

package procutil

import (
	"context"
	"os"
	"testing"
)

func TestHeadlessCommandContext_DetachesSession(t *testing.T) {
	if os.Getenv("PROMUX_TEST_HEADLESS_CHILD") == "1" {
		if tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0); err == nil {
			_ = tty.Close()
			t.Fatalf("expected /dev/tty open to fail in detached session, but it succeeded")
		}
		return
	}

	cmd := HeadlessCommandContext(context.Background(), os.Args[0], "-test.run=^TestHeadlessCommandContext_DetachesSession$")
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setsid {
		t.Fatalf("expected SysProcAttr.Setsid=true, got %+v", cmd.SysProcAttr)
	}
	cmd.Env = append(os.Environ(), "PROMUX_TEST_HEADLESS_CHILD=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("detached child check failed: %v\noutput: %s", err, string(out))
	}
}

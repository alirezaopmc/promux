package procutil

import (
	"context"
	"os/exec"
)

// HeadlessCommandContext creates an *exec.Cmd detached from the caller's controlling TTY
// so background child CLIs cannot open /dev/tty or emit terminal capability queries.
func HeadlessCommandContext(ctx context.Context, name string, arg ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, arg...)
	detachControllingTTY(cmd)
	return cmd
}

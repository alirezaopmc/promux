//go:build windows

package procutil

import "os/exec"

func detachControllingTTY(_ *exec.Cmd) {}

//go:build windows

package runner

import (
	"context"
	"io"
	"os"
	"os/exec"
	"sync"

	"github.com/alirezaopmc/promux/pkg/watcher"
)

func (r *Runner) Exec(ctx context.Context, name string, args []string) error {
	cmd := exec.CommandContext(ctx, name, args...)

	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return err
	}

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdinPipe.Close()
		return err
	}

	cmd.Stderr = os.Stderr

	if err := cmd.Start(); err != nil {
		return err
	}

	sw := newSafeWriter(stdinPipe)
	done := make(chan struct{})
	var wg sync.WaitGroup
	var cleanupOnce sync.Once
	cleanup := func() {
		close(done)
		sw.Close()
		wg.Wait()
	}

	defer cleanupOnce.Do(cleanup)

	go func() {
		if _, err := io.Copy(sw, os.Stdin); err == nil && r.shouldCloseStdinOnEOF() {
			_ = sw.CloseCloser()
		}
	}()

	scanner := NewOutputScannerWithDebounce(r.Debounce, func(match watcher.LogMatch) {
		r.handleQuotaMatch(done, &wg, sw, match)
	})

	multiWriter := io.MultiWriter(os.Stdout, scanner)
	_, _ = io.Copy(multiWriter, stdoutPipe)

	cleanupOnce.Do(cleanup)
	return cmd.Wait()
}

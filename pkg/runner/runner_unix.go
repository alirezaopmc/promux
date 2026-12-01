//go:build !windows

package runner

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"sync"
	"syscall"

	"github.com/creack/pty"
	"golang.org/x/term"

	"github.com/alirezaopmc/promux/pkg/watcher"
)

func (r *Runner) Exec(ctx context.Context, name string, args []string) error {
	cmd := exec.CommandContext(ctx, name, args...)

	ptmx, err := pty.Start(cmd)
	if err != nil {
		return fmt.Errorf("failed to start command in PTY: %w", err)
	}

	sw := newSafeWriter(ptmx)
	done := make(chan struct{})
	var wg sync.WaitGroup

	// Handle terminal resizing
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGWINCH)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-done:
				return
			case <-sigCh:
				_ = pty.InheritSize(os.Stdin, ptmx)
			}
		}
	}()
	select {
	case sigCh <- syscall.SIGWINCH:
	default:
	}

	defer func() {
		signal.Stop(sigCh)
		close(done)
		sw.Close()
		wg.Wait()
		_ = ptmx.Close()
	}()

	// Set host terminal into raw mode if stdin is a terminal
	if term.IsTerminal(int(os.Stdin.Fd())) {
		oldState, err := term.MakeRaw(int(os.Stdin.Fd()))
		if err == nil {
			defer func() { _ = term.Restore(int(os.Stdin.Fd()), oldState) }()
		}
	}

	// Stdin -> PTY (written through safeWriter so it never races with ptmx.Close)
	go func() {
		_, _ = io.Copy(sw, os.Stdin)
	}()

	scanner := NewOutputScannerWithDebounce(r.Debounce, func(match watcher.LogMatch) {
		r.handleQuotaMatch(done, &wg, sw, match)
	})

	// PTY -> Stdout & Scanner
	multiWriter := io.MultiWriter(os.Stdout, scanner)
	_, _ = io.Copy(multiWriter, ptmx)

	return cmd.Wait()
}

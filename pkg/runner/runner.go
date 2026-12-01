package runner

import (
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/alirezaopmc/promux/pkg/failover"
	"github.com/alirezaopmc/promux/pkg/watcher"
)

const defaultRunnerDebounce = 3 * time.Second

type Runner struct {
	Failover     *failover.FailoverEngine
	AutoContinue bool
	Delay        time.Duration
	Debounce     time.Duration
}

func New(fo *failover.FailoverEngine) *Runner {
	return &Runner{
		Failover:     fo,
		AutoContinue: true,
		Delay:        500 * time.Millisecond,
		Debounce:     defaultRunnerDebounce,
	}
}

// safeWriter serializes writes to an underlying writer and rejects writes after Close.
type safeWriter struct {
	mu     sync.Mutex
	w      io.Writer
	closed bool
}

func newSafeWriter(w io.Writer) *safeWriter {
	return &safeWriter{w: w}
}

func (sw *safeWriter) Write(p []byte) (int, error) {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	if sw.closed || sw.w == nil {
		return 0, io.ErrClosedPipe
	}
	return sw.w.Write(p)
}

func (sw *safeWriter) Close() {
	sw.mu.Lock()
	sw.closed = true
	sw.mu.Unlock()
}

// CloseCloser marks the writer closed and closes the underlying io.Closer (if any) once.
func (sw *safeWriter) CloseCloser() error {
	sw.mu.Lock()
	alreadyClosed := sw.closed
	sw.closed = true
	c, ok := sw.w.(io.Closer)
	sw.mu.Unlock()
	if !alreadyClosed && ok && c != nil {
		return c.Close()
	}
	return nil
}

func (r *Runner) shouldCloseStdinOnEOF() bool {
	return !r.AutoContinue || r.Failover == nil
}

func (r *Runner) handleQuotaMatch(done <-chan struct{}, wg *sync.WaitGroup, dst *safeWriter, match watcher.LogMatch) {
	if r.Failover == nil {
		return
	}
	mins := watcher.ParseResetMinutes(match.ResetHint)
	res, err := r.Failover.RotateNext("runner: "+match.Pattern, mins)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[promux] failover rotation failed: %v\n", err)
		return
	}
	if res == nil || !res.Success {
		if res != nil {
			fmt.Fprintf(os.Stderr, "[promux] failover skipped: %s\n", res.Reason)
		}
		return
	}
	if !r.AutoContinue {
		return
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		timer := time.NewTimer(r.Delay)
		defer timer.Stop()
		select {
		case <-done:
			return
		case <-timer.C:
			_, _ = dst.Write([]byte("continue\r\n"))
		}
	}()
}

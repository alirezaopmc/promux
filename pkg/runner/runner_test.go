package runner

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alirezaopmc/promux/pkg/failover"
	"github.com/alirezaopmc/promux/pkg/storage"
	"github.com/alirezaopmc/promux/pkg/watcher"
)

func TestOutputScannerMatching(t *testing.T) {
	var matches []watcher.LogMatch

	scanner := NewOutputScanner(func(match watcher.LogMatch) {
		matches = append(matches, match)
	})

	// Stream chunks as if coming from PTY
	chunks := []string{
		"Thinking...\n",
		"Error: Individual quota reached. Resets in ~",
		"1h 30m.\nWaiting for user input.\n",
		"Next turn...\n",
		"RESOURCE_EXHAUSTED (code 429)\n",
	}

	for _, c := range chunks {
		n, err := scanner.Write([]byte(c))
		if err != nil {
			t.Fatalf("scanner write error: %v", err)
		}
		if n != len(c) {
			t.Fatalf("scanner wrote %d bytes, expected %d", n, len(c))
		}
	}

	if len(matches) != 2 {
		t.Fatalf("expected 2 matches, got %d", len(matches))
	}

	if matches[0].Pattern != "INDIVIDUAL_QUOTA" || matches[0].ResetHint != "~1h 30m" {
		t.Fatalf("unexpected match 0: %+v", matches[0])
	}

	if matches[1].Pattern != "RESOURCE_EXHAUSTED" {
		t.Fatalf("unexpected match 1: %+v", matches[1])
	}
}

func TestOutputScannerStripsANSIAndHandlesCR(t *testing.T) {
	var matches []watcher.LogMatch
	scanner := NewOutputScanner(func(match watcher.LogMatch) {
		matches = append(matches, match)
	})

	// Colored PTY output with CSI codes and \r-only progress updates
	_, _ = scanner.Write([]byte("spinner 10%\rspinner 20%\r\x1b[31mError: Individual quota reached. Resets in \x1b[1m~45m\x1b[0m.\r"))
	if len(matches) != 1 {
		t.Fatalf("expected 1 match on ANSI+CR line, got %d", len(matches))
	}
	if matches[0].Pattern != "INDIVIDUAL_QUOTA" || matches[0].ResetHint != "~45m" {
		t.Fatalf("unexpected match: %+v", matches[0])
	}
}

func TestOutputScannerBoundsBufferWithoutNewlines(t *testing.T) {
	scanner := NewOutputScanner(nil)
	chunk := bytes.Repeat([]byte("A"), 100*1024)
	if _, err := scanner.Write(chunk); err != nil {
		t.Fatalf("Write failed: %v", err)
	}
	if scanner.buf.Len() > maxScannerLineBytes {
		t.Fatalf("expected buffer bounded <= %d bytes, got %d", maxScannerLineBytes, scanner.buf.Len())
	}
}

func TestOutputScannerDebounceAndNoDeadlockOnReentrantWrite(t *testing.T) {
	cur := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	var matches []watcher.LogMatch
	var scanner *OutputScanner
	scanner = NewOutputScannerWithDebounce(3*time.Second, func(match watcher.LogMatch) {
		matches = append(matches, match)
		// Reentrant Write inside callback must NOT deadlock (s.mu must not be held)
		_, _ = scanner.Write([]byte("after callback\n"))
	})
	scanner.now = func() time.Time { return cur }

	// Multi-line quota error within debounce window triggers only once
	_, _ = scanner.Write([]byte("RESOURCE_EXHAUSTED (code 429)\nIndividual quota reached. Resets in ~2h.\n"))
	if len(matches) != 1 {
		t.Fatalf("expected 1 debounced match, got %d", len(matches))
	}

	// Advance clock past debounce window -> next match triggers
	cur = cur.Add(4 * time.Second)
	_, _ = scanner.Write([]byte("weekly quota reached\n"))
	if len(matches) != 2 {
		t.Fatalf("expected 2nd match after debounce window, got %d", len(matches))
	}
}

func TestRunnerHandleQuotaMatchAndSafeWriter(t *testing.T) {
	tmpDir := t.TempDir()
	promuxDir := filepath.Join(tmpDir, "promux")
	geminiDir := filepath.Join(tmpDir, "gemini")
	if err := os.MkdirAll(geminiDir, 0700); err != nil {
		t.Fatal(err)
	}
	liveToken := filepath.Join(geminiDir, "antigravity-oauth-token")
	_ = os.WriteFile(liveToken, []byte(`{"access_token":"t1"}`), 0600)

	store := storage.New(promuxDir, geminiDir)
	_, _ = store.SaveProfile("alpha", nil, nil, "STANDARD")
	_ = os.WriteFile(liveToken, []byte(`{"access_token":"t2"}`), 0600)
	_, _ = store.SaveProfile("beta", nil, nil, "STANDARD")
	_ = store.SwitchProfile("alpha")

	r := New(failover.New(store))
	r.Delay = 10 * time.Millisecond

	var buf bytes.Buffer
	sw := newSafeWriter(&buf)
	done := make(chan struct{})
	var wg sync.WaitGroup

	r.handleQuotaMatch(done, &wg, sw, watcher.LogMatch{
		Pattern:   "INDIVIDUAL_QUOTA",
		ResetHint: "30m",
	})
	wg.Wait()

	if !strings.Contains(buf.String(), "continue\r\n") {
		t.Fatalf("expected 'continue\\r\\n' injected, got %q", buf.String())
	}

	state, _ := store.LoadState()
	if state.Active == nil || *state.Active != "beta" {
		t.Fatalf("expected active profile rotated to beta, got %v", state.Active)
	}

	// Writing after Close returns io.ErrClosedPipe cleanly
	sw.Close()
	if _, err := sw.Write([]byte("x")); err == nil {
		t.Fatal("expected error writing to closed safeWriter")
	}
}

func TestRunnerExecEcho(t *testing.T) {
	r := New(nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Verify Exec starts and completes cleanly on a basic command
	if err := r.Exec(ctx, "sh", []string{"-c", "echo hello-runner"}); err != nil {
		t.Fatalf("Runner.Exec failed: %v", err)
	}
}

type trackingCloserBuffer struct {
	bytes.Buffer
	mu     sync.Mutex
	closes int
}

func (b *trackingCloserBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.Write(p)
}

func (b *trackingCloserBuffer) Close() error {
	b.mu.Lock()
	b.closes++
	b.mu.Unlock()
	return nil
}

func TestRunnerSafeWriterCloseCloserAndStdinEOFRule(t *testing.T) {
	// 1. shouldCloseStdinOnEOF closes stdin pipe on EOF only when AutoContinue is disabled or Failover is nil.
	fo := failover.New(storage.New(t.TempDir(), t.TempDir()))
	if r := New(fo); r.shouldCloseStdinOnEOF() {
		t.Fatalf("expected shouldCloseStdinOnEOF=false when AutoContinue=true and Failover!=nil")
	}
	rNoAuto := New(fo)
	rNoAuto.AutoContinue = false
	if !rNoAuto.shouldCloseStdinOnEOF() {
		t.Fatalf("expected shouldCloseStdinOnEOF=true when AutoContinue=false")
	}
	if rNoFo := New(nil); !rNoFo.shouldCloseStdinOnEOF() {
		t.Fatalf("expected shouldCloseStdinOnEOF=true when Failover==nil")
	}

	// 2. CloseCloser closes underlying io.Closer once, and does not re-close after Close().
	tcb := &trackingCloserBuffer{}
	sw1 := newSafeWriter(tcb)
	if err := sw1.CloseCloser(); err != nil {
		t.Fatalf("CloseCloser failed: %v", err)
	}
	if err := sw1.CloseCloser(); err != nil {
		t.Fatalf("second CloseCloser failed: %v", err)
	}
	if tcb.closes != 1 {
		t.Fatalf("expected underlying Closer closed once, got %d", tcb.closes)
	}

	tcb2 := &trackingCloserBuffer{}
	sw2 := newSafeWriter(tcb2)
	sw2.Close()
	if err := sw2.CloseCloser(); err != nil {
		t.Fatalf("CloseCloser after Close failed: %v", err)
	}
	if tcb2.closes != 0 {
		t.Fatalf("expected CloseCloser after Close not to close underlying Closer, got %d", tcb2.closes)
	}
}

func TestRunnerHandleQuotaMatchExitsPromptlyOnDone(t *testing.T) {
	tmpDir := t.TempDir()
	promuxDir := filepath.Join(tmpDir, "promux")
	geminiDir := filepath.Join(tmpDir, "gemini")
	if err := os.MkdirAll(geminiDir, 0700); err != nil {
		t.Fatal(err)
	}
	liveToken := filepath.Join(geminiDir, "antigravity-oauth-token")
	_ = os.WriteFile(liveToken, []byte(`{"access_token":"t1"}`), 0600)

	store := storage.New(promuxDir, geminiDir)
	_, _ = store.SaveProfile("alpha", nil, nil, "STANDARD")
	_ = os.WriteFile(liveToken, []byte(`{"access_token":"t2"}`), 0600)
	_, _ = store.SaveProfile("beta", nil, nil, "STANDARD")
	_ = store.SwitchProfile("alpha")

	r := New(failover.New(store))
	r.Delay = 5 * time.Second // Long delay to prove close(done) unblocks immediately

	var buf bytes.Buffer
	sw := newSafeWriter(&buf)
	done := make(chan struct{})
	var wg sync.WaitGroup
	var cleanupOnce sync.Once
	cleanup := func() {
		close(done)
		sw.Close()
		wg.Wait()
	}

	r.handleQuotaMatch(done, &wg, sw, watcher.LogMatch{Pattern: "INDIVIDUAL_QUOTA"})

	start := time.Now()
	cleanupOnce.Do(cleanup)
	cleanupOnce.Do(cleanup) // idempotent
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("expected cleanup with close(done) to unblock immediately, took %v", elapsed)
	}
}

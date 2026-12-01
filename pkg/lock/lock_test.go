package lock

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

func TestFileLockBasic(t *testing.T) {
	tmpDir := t.TempDir()
	lockPath := filepath.Join(tmpDir, "test.lock")

	fl := New(lockPath)
	if err := fl.Lock(1 * time.Second); err != nil {
		t.Fatalf("failed to lock: %v", err)
	}

	if err := fl.Unlock(); err != nil {
		t.Fatalf("failed to unlock: %v", err)
	}
}

func TestFileLockMutualExclusion(t *testing.T) {
	tmpDir := t.TempDir()
	lockPath := filepath.Join(tmpDir, "test.lock")

	fl1 := New(lockPath)
	if err := fl1.Lock(1 * time.Second); err != nil {
		t.Fatalf("fl1 failed to lock: %v", err)
	}
	defer fl1.Unlock()

	fl2 := New(lockPath)
	ok, err := fl2.TryLock()
	if err != nil {
		t.Fatalf("fl2 TryLock error: %v", err)
	}
	if ok {
		t.Fatalf("fl2 acquired lock while fl1 was holding it")
	}

	// fl2 Lock should timeout
	err = fl2.Lock(100 * time.Millisecond)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("expected ErrTimeout, got %v", err)
	}
}

func TestWithLockHelper(t *testing.T) {
	tmpDir := t.TempDir()
	lockPath := filepath.Join(tmpDir, "test.lock")

	executed := false
	err := WithLock(context.Background(), lockPath, 1*time.Second, func() error {
		executed = true
		return nil
	})
	if err != nil {
		t.Fatalf("WithLock failed: %v", err)
	}
	if !executed {
		t.Fatalf("WithLock body did not execute")
	}
}

func TestFileLockConcurrentStress(t *testing.T) {
	tmpDir := t.TempDir()
	lockPath := filepath.Join(tmpDir, "stress.lock")

	counter := 0
	var wg sync.WaitGroup
	workers := 10
	iterations := 20

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				fl := New(lockPath)
				if err := fl.Lock(5 * time.Second); err != nil {
					t.Errorf("worker failed to lock: %v", err)
					return
				}
				// Critical section
				curr := counter
				time.Sleep(1 * time.Millisecond)
				counter = curr + 1
				_ = fl.Unlock()
			}
		}()
	}

	wg.Wait()
	expected := workers * iterations
	if counter != expected {
		t.Fatalf("expected counter %d, got %d (race condition detected!)", expected, counter)
	}
}

func TestWithLockContextCancellationAndPermissions(t *testing.T) {
	lockDir := filepath.Join(t.TempDir(), "sub")
	lockPath := filepath.Join(lockDir, "ctx.lock")

	fl1 := New(lockPath)
	if err := fl1.Lock(1 * time.Second); err != nil {
		t.Fatalf("fl1 Lock failed: %v", err)
	}
	defer fl1.Unlock()

	if runtime.GOOS != "windows" {
		dirInfo, err := os.Stat(lockDir)
		if err != nil {
			t.Fatal(err)
		}
		if perm := dirInfo.Mode().Perm(); perm != 0700 {
			t.Fatalf("expected lock dir perm 0700, got %o", perm)
		}
		fileInfo, err := os.Stat(lockPath)
		if err != nil {
			t.Fatal(err)
		}
		if perm := fileInfo.Mode().Perm(); perm != 0600 {
			t.Fatalf("expected lock file perm 0600, got %o", perm)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	start := time.Now()
	err := WithLock(ctx, lockPath, 5*time.Second, func() error {
		t.Fatal("callback should not execute while lock is held and ctx expires")
		return nil
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("WithLock did not abort promptly on ctx cancellation: %v", elapsed)
	}

	// Already-canceled context fails immediately
	canceledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if err := WithLock(canceledCtx, lockPath, 5*time.Second, func() error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

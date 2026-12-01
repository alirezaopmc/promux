package fsutil

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestWriteJSONAtomicAndPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "vault")
	target := filepath.Join(dir, "state.json")

	payload := map[string]string{"hello": "world"}
	if err := WriteJSONAtomic(target, payload); err != nil {
		t.Fatalf("WriteJSONAtomic failed: %v", err)
	}

	if runtime.GOOS != "windows" {
		dirInfo, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if perm := dirInfo.Mode().Perm(); perm != 0700 {
			t.Fatalf("expected dir perm 0700, got %o", perm)
		}

		fileInfo, err := os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		if perm := fileInfo.Mode().Perm(); perm != 0600 {
			t.Fatalf("expected file perm 0600, got %o", perm)
		}
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "state.json" {
		t.Fatalf("unexpected leftover files in dir: %+v", entries)
	}
}

func TestCopyFileAtomic(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "src.txt")
	dst := filepath.Join(tmp, "sub", "dst.txt")

	if err := os.WriteFile(src, []byte("secret-token"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := CopyFileAtomic(src, dst); err != nil {
		t.Fatalf("CopyFileAtomic failed: %v", err)
	}

	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "secret-token" {
		t.Fatalf("expected 'secret-token', got %q", string(got))
	}

	// Copy from missing file returns error and leaves dst absent
	if err := CopyFileAtomic(filepath.Join(tmp, "missing"), filepath.Join(tmp, "sub", "nope")); err == nil {
		t.Fatal("expected error copying missing file")
	}
}

func TestWriteBytesAtomicCleanupOnRenameError(t *testing.T) {
	tmp := t.TempDir()
	// Make targetPath an existing directory so os.Rename fails.
	targetDir := filepath.Join(tmp, "existing-dir")
	if err := os.MkdirAll(targetDir, 0700); err != nil {
		t.Fatal(err)
	}

	if err := WriteBytesAtomic(targetDir, []byte("data"), 0600); err == nil {
		t.Fatal("expected error renaming file over directory")
	}

	entries, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "existing-dir" {
			t.Fatalf("temp file not cleaned up after rename error: %s", e.Name())
		}
	}
}

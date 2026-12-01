package fsutil

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
)

const (
	// PrivateDirPerm restricts vault, cache, and token directories to the owner.
	PrivateDirPerm os.FileMode = 0700
	// PrivateFilePerm restricts token, state, cache, and lock files to the owner.
	PrivateFilePerm os.FileMode = 0600
)

// EnsurePrivateDir creates dir and any missing parents with 0700 permissions.
func EnsurePrivateDir(dir string) error {
	return os.MkdirAll(dir, PrivateDirPerm)
}

// WriteBytesAtomic writes data to a temporary file in targetPath's directory,
// syncs it to disk, applies perm, and atomically renames it over targetPath.
func WriteBytesAtomic(targetPath string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(targetPath)
	if err := EnsurePrivateDir(dir); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, filepath.Base(targetPath)+".tmp.*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// WriteJSONAtomic encodes v as indented JSON and writes it atomically with 0600 permissions.
func WriteJSONAtomic(targetPath string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return WriteBytesAtomic(targetPath, data, PrivateFilePerm)
}

// CopyFileAtomic copies src to dst via a synced temporary file and atomic rename with 0600 permissions.
func CopyFileAtomic(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()

	dir := filepath.Dir(dst)
	if err := EnsurePrivateDir(dir); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, filepath.Base(dst)+".tmp.*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := io.Copy(tmp, in); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(PrivateFilePerm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// Package fsx holds the durable file write shared by the light client and
// the names resolver: a power cut leaves either the old or the new content.
package fsx

import (
	"os"
	"path/filepath"
	"runtime"
)

// WriteDurable replaces path with b: create the directory if needed, write a
// temp file, fsync it, rename it over path, fsync the directory. Every
// failure, including a failed sync, is returned and the temp file removed.
func WriteDurable(path string, b []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return SyncDir(dir)
}

// SyncDir makes a rename or create inside dir durable. Windows has no
// directory fsync (NTFS journals the rename), so it is a no-op there.
func SyncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	err = d.Sync()
	if cerr := d.Close(); err == nil {
		err = cerr
	}
	return err
}

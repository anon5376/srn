//go:build !windows

package agent

import (
	"os"
	"path/filepath"
)

func publishOpening(src, dst string) error {
	if err := os.Rename(src, dst); err != nil {
		return err
	}
	return syncDir(filepath.Dir(dst))
}

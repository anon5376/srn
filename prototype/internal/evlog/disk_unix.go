//go:build !windows

package evlog

import "syscall"

func diskSpace(dir string) (uint64, uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, 0, err
	}
	if st.Bavail <= 0 {
		return 0, uint64(st.Blocks) * uint64(st.Bsize), nil
	}
	return uint64(st.Bavail) * uint64(st.Bsize), uint64(st.Blocks) * uint64(st.Bsize), nil
}

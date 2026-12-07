package evlog

import "golang.org/x/sys/windows"

func diskSpace(dir string) (uint64, uint64, error) {
	path, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, 0, err
	}
	var available, total uint64
	err = windows.GetDiskFreeSpaceEx(path, &available, &total, nil)
	return available, total, err
}

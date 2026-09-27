//go:build windows

package server

import "golang.org/x/sys/windows"

func storageVolumeForPath(path string) (*operationsStorageVolume, error) {
	directoryName, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	var available uint64
	var total uint64
	var free uint64
	if err := windows.GetDiskFreeSpaceEx(directoryName, &available, &total, &free); err != nil {
		return nil, err
	}
	return &operationsStorageVolume{
		TotalBytes:     total,
		FreeBytes:      free,
		AvailableBytes: available,
	}, nil
}

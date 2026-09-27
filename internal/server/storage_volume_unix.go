//go:build darwin || linux

package server

import (
	"errors"
	"math"

	"golang.org/x/sys/unix"
)

func storageVolumeForPath(path string) (*operationsStorageVolume, error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil {
		return nil, err
	}
	blockSize := uint64(stat.Bsize)
	if blockSize == 0 {
		return nil, errors.New("filesystem reported a zero block size")
	}
	total, err := multiplyVolumeBlocks(stat.Blocks, blockSize)
	if err != nil {
		return nil, err
	}
	free, err := multiplyVolumeBlocks(stat.Bfree, blockSize)
	if err != nil {
		return nil, err
	}
	available, err := multiplyVolumeBlocks(stat.Bavail, blockSize)
	if err != nil {
		return nil, err
	}
	return &operationsStorageVolume{
		TotalBytes:     total,
		FreeBytes:      free,
		AvailableBytes: available,
	}, nil
}

func multiplyVolumeBlocks(blocks, blockSize uint64) (uint64, error) {
	if blocks != 0 && blockSize > math.MaxUint64/blocks {
		return 0, errors.New("filesystem byte count exceeds supported range")
	}
	return blocks * blockSize, nil
}

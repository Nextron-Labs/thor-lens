//go:build !darwin && !linux && !windows

package server

import "errors"

func storageVolumeForPath(string) (*operationsStorageVolume, error) {
	return nil, errors.New("storage volume metrics are not supported on this platform")
}

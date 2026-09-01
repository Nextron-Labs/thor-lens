//go:build !aix && !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !solaris

package importer

func syncLiveImportDirectory(string) error { return nil }

//go:build !aix && !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !solaris

package storage

// Directory handles cannot be opened and fsynced portably on every target.
// The same-filesystem rename still guarantees readers never see a partial
// Parquet file; supported Unix targets add directory-entry durability.
func syncLiveDirectory(string) error { return nil }

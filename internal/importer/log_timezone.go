package importer

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// resolvedLogTimezone names the zone that a validated log timezone setting
// stands for, for the log_timezone_resolved case metadata. An IANA name, UTC
// included, names itself. Local becomes the zone of this machine, so a case
// moved elsewhere still says which zone its zone-less log times were read in.
func resolvedLogTimezone(name string) string {
	if name != DefaultLogTimezone {
		return name
	}
	return localZoneName()
}

// localZoneName describes time.Local once: Go loads it once, too.
var localZoneName = sync.OnceValue(func() string {
	return describeZone(time.Local, os.Readlink, time.Now().Year())
})

// describeZone returns the IANA name of location, which may be time.Local, or
// its UTC offsets when it has no name that matches it. Go names time.Local
// after $TZ, a zone name or file, or calls it Local after reading
// /etc/localtime, whose link target then names the zone. On Windows, and
// where /etc/localtime is a copy, no name is known.
func describeZone(location *time.Location, readlink func(string) (string, error), year int) string {
	name := location.String()
	switch {
	case name == "Local":
		name = ""
		if target, err := readlink("/etc/localtime"); err == nil {
			name = zoneinfoName(target)
		}
	case strings.HasPrefix(name, "/"):
		name = zoneinfoName(name)
	}
	if name != "" && zoneMatches(name, location, year) {
		return name
	}
	return zoneOffsets(location, year)
}

// zoneinfoName returns the zone name in the path of a zone file, such as
// Europe/Berlin in /usr/share/zoneinfo/Europe/Berlin, or "".
func zoneinfoName(path string) string {
	path = filepath.ToSlash(path)
	index := strings.LastIndex(path, "zoneinfo/")
	if index < 0 {
		return ""
	}
	return path[index+len("zoneinfo/"):]
}

// zoneMatches reports whether the zone called name has the UTC offsets of
// location on every day of year. It rejects a link changed since Go read it.
func zoneMatches(name string, location *time.Location, year int) bool {
	named, err := time.LoadLocation(name)
	if err != nil {
		return false
	}
	for day := time.Date(year, time.January, 1, 12, 0, 0, 0, time.UTC); day.Year() == year; day = day.AddDate(0, 0, 1) {
		_, want := day.In(location).Zone()
		if _, got := day.In(named).Zone(); got != want {
			return false
		}
	}
	return true
}

// zoneOffsets describes location by its UTC offsets in January and July of
// year: "UTC+05:30", or "UTC+01:00/UTC+02:00" for a zone with daylight saving.
func zoneOffsets(location *time.Location, year int) string {
	var offsets []string
	for _, month := range []time.Month{time.January, time.July} {
		offset := "UTC" + time.Date(year, month, 1, 12, 0, 0, 0, time.UTC).In(location).Format("-07:00")
		if len(offsets) == 0 || offsets[0] != offset {
			offsets = append(offsets, offset)
		}
	}
	return strings.Join(offsets, "/")
}

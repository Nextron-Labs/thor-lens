package importer

import (
	"errors"
	"testing"
	"time"
)

// describeZone must name time.Local from $TZ or the /etc/localtime link only
// when that zone really has the offsets Go uses, and fall back to the offsets.
// Fixed zones called Local or after a file stand in for time.Local, so the
// result does not depend on the machine running the test.
func TestDescribeZoneNamesTheZoneOrItsOffsets(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	lordHowe, err := time.LoadLocation("Australia/Lord_Howe")
	if err != nil {
		t.Fatal(err)
	}
	noLink := func(string) (string, error) { return "", errors.New("not a link") }
	linkTo := func(target string) func(string) (string, error) {
		return func(path string) (string, error) {
			if path != "/etc/localtime" {
				t.Errorf("readlink(%q), want /etc/localtime", path)
			}
			return target, nil
		}
	}
	tests := []struct {
		name     string
		location *time.Location
		readlink func(string) (string, error)
		want     string
	}{
		{"named zone", berlin, noLink, "Europe/Berlin"},
		{"zone with a half-hour change", lordHowe, noLink, "Australia/Lord_Howe"},
		{"Local linked to a zone with its offsets", time.FixedZone("Local", 3600), linkTo("/var/db/timezone/zoneinfo/Africa/Lagos"), "Africa/Lagos"},
		{"Local linked relatively", time.FixedZone("Local", 3600), linkTo("../usr/share/zoneinfo/Africa/Lagos"), "Africa/Lagos"},
		{"Local linked to a zone with other offsets", time.FixedZone("Local", 3600), linkTo("/usr/share/zoneinfo/Europe/Berlin"), "UTC+01:00"},
		{"Local linked to an unknown zone", time.FixedZone("Local", 3600), linkTo("/usr/share/zoneinfo/Mars/Olympus"), "UTC+01:00"},
		{"Local linked outside a zoneinfo tree", time.FixedZone("Local", 3600), linkTo("/etc/zones/custom"), "UTC+01:00"},
		{"Local without a link", time.FixedZone("Local", 19800), noLink, "UTC+05:30"},
		{"TZ naming a zone file", time.FixedZone("/opt/tz/zoneinfo/Asia/Kolkata", 19800), noLink, "Asia/Kolkata"},
		{"TZ naming another file", time.FixedZone("/opt/tz/custom", -18000), noLink, "UTC-05:00"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := describeZone(test.location, test.readlink, 2026); got != test.want {
				t.Errorf("describeZone() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestZoneOffsetsListsBothOffsetsOfADaylightSavingZone(t *testing.T) {
	for _, test := range []struct{ zone, want string }{
		{"Europe/Berlin", "UTC+01:00/UTC+02:00"},
		{"Australia/Lord_Howe", "UTC+11:00/UTC+10:30"},
		{"Asia/Kolkata", "UTC+05:30"},
		{"UTC", "UTC+00:00"},
	} {
		location, err := time.LoadLocation(test.zone)
		if err != nil {
			t.Fatal(err)
		}
		if got := zoneOffsets(location, 2026); got != test.want {
			t.Errorf("zoneOffsets(%s) = %q, want %q", test.zone, got, test.want)
		}
	}
}

package server

import "strings"

// The two profiles THOR Lens runs in. A profile is not a setting: it names
// what the options of serve amount to, so that the banner, the web interface
// and the documentation can say it in one word and one color.
const (
	// ProfileWorkstation is THOR Lens on an analyst's system: it works on
	// imported files, and the web interface and MCP are reached on this
	// system only.
	ProfileWorkstation = "workstation"
	// ProfileService is THOR Lens for other systems: it receives THOR scans
	// over the network, or the web interface and MCP listen beyond loopback,
	// or both, as in the container image.
	ProfileService = "service"
)

// Profile returns the profile that cfg amounts to. THOR Lens is a service as
// soon as other systems take part: they send it scans (the network receiver
// is on), or they reach the web interface and MCP. A workstation does
// neither; its evidence is imported from files.
func (cfg Config) Profile() string {
	if cfg.listensBeyondLoopback() || cfg.ReceivesScans() {
		return ProfileService
	}
	return ProfileWorkstation
}

// ReceivesScans reports whether the network receiver is configured.
func (cfg Config) ReceivesScans() bool {
	return strings.TrimSpace(cfg.IngestListen) != ""
}

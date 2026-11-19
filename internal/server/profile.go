package server

// The two profiles THOR Lens runs in. A profile is not a setting: it names
// what the options of serve amount to, so that the banner, the web interface
// and the documentation can say it in one word and one color.
const (
	// ProfileWorkstation is THOR Lens on an analyst's system: the web
	// interface and MCP are reached on this system only.
	ProfileWorkstation = "workstation"
	// ProfileService is THOR Lens for other systems: the web interface and
	// MCP listen beyond loopback, as in the container image.
	ProfileService = "service"
)

// Profile returns the profile that cfg amounts to. Only the address of the
// web interface and MCP decides it: a workstation may turn the network
// receiver on, and a service may run without one.
func (cfg Config) Profile() string {
	if cfg.listensBeyondLoopback() {
		return ProfileService
	}
	return ProfileWorkstation
}

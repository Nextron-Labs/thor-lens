package server

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

// HostPlaceholder stands for the name or address of this system in what the
// start output shows, when THOR Lens cannot name it: it listens on every
// interface and --public-host is not given. The web interface shows the same
// text in its sender commands.
const HostPlaceholder = "<THOR_LENS_HOST>"

// Connection says where the clients of a service reach it: a browser, an MCP
// client and a THOR sender. The start output of serve is written from it.
type Connection struct {
	// WebURL is the address of the web interface. Its host is
	// HostPlaceholder when WebHostKnown is false.
	WebURL       string
	WebHostKnown bool
	// MCPEndpoint is the Streamable HTTP endpoint for an MCP client, on the
	// same host as WebURL; empty when MCP is off.
	MCPEndpoint string
	// SenderEndpoint is the host:port a THOR sender names in --remote-log;
	// empty without a receiver. Its host is HostPlaceholder when
	// SenderHostKnown is false.
	SenderEndpoint  string
	SenderHostKnown bool
	// SenderProtocol is the last part of --remote-log: TCP or TCPTLS.
	SenderProtocol string
}

// Connection returns where clients reach a service with cfg.
func (cfg Config) Connection() Connection {
	host, known := cfg.clientHost()
	connection := Connection{
		WebURL:       "http://" + net.JoinHostPort(host, strconv.Itoa(cfg.Port)),
		WebHostKnown: known,
	}
	if port, enabled := configuredMCPPort(cfg); enabled {
		connection.MCPEndpoint = "http://" + net.JoinHostPort(host, strconv.Itoa(port)) + "/mcp"
	}
	if cfg.ReceivesScans() {
		connection.SenderEndpoint, connection.SenderHostKnown = cfg.senderEndpoint()
		connection.SenderProtocol = "TCP"
		if strings.TrimSpace(cfg.IngestTLSCert) != "" {
			connection.SenderProtocol = "TCPTLS"
		}
	}
	return connection
}

// publicHost returns --public-host without blanks and the brackets of an IPv6
// address.
func (cfg Config) publicHost() string {
	host := strings.TrimSpace(cfg.PublicHost)
	return strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
}

// clientHost returns the host under which a client reaches the web interface
// and MCP, and whether THOR Lens knows it. A service on a wildcard address
// knows it from --public-host only. One with --no-auth answers requests
// addressed to a loopback host alone, whatever it listens on.
func (cfg Config) clientHost() (string, bool) {
	if !cfg.listensBeyondLoopback() || cfg.NoAuth {
		return cfg.localServiceHost(), true
	}
	if host := cfg.publicHost(); host != "" {
		return host, true
	}
	if isWildcardHost(cfg.bindHost()) {
		return HostPlaceholder, false
	}
	return cfg.bindHost(), true
}

// senderAddress returns the host:port THOR senders are told to connect to
// when it is not the listen address: --ingest-sender-address, or
// --public-host with the port of a receiver that listens on every interface.
func (cfg Config) senderAddress() string {
	if explicit := strings.TrimSpace(cfg.IngestSenderAddress); explicit != "" {
		return explicit
	}
	public := cfg.publicHost()
	if public == "" {
		return ""
	}
	host, port, err := net.SplitHostPort(strings.TrimSpace(cfg.IngestListen))
	if err != nil || !isWildcardHost(host) {
		return ""
	}
	return net.JoinHostPort(public, port)
}

// senderEndpoint returns the host:port for --remote-log and whether its host
// is known.
func (cfg Config) senderEndpoint() (string, bool) {
	if address := cfg.senderAddress(); address != "" {
		return address, true
	}
	listen := strings.TrimSpace(cfg.IngestListen)
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return listen, true
	}
	if isWildcardHost(host) {
		return net.JoinHostPort(HostPlaceholder, port), false
	}
	return listen, true
}

// isWildcardHost reports whether host stands for every interface: 0.0.0.0,
// :: or the empty host of ":9443".
func isWildcardHost(host string) bool {
	host = strings.TrimSpace(strings.Trim(host, "[]"))
	if host == "" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsUnspecified()
}

// validatePublicHost refuses a --public-host that is not a plain name or IP
// address, or that no other system could use.
func validatePublicHost(cfg Config) error {
	if strings.TrimSpace(cfg.PublicHost) == "" {
		return nil
	}
	host := cfg.publicHost()
	invalid := func(reason string) error {
		return fmt.Errorf("invalid --public-host %q: %s", cfg.PublicHost, reason)
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsUnspecified() {
			return invalid("other systems cannot reach a wildcard address")
		}
	} else {
		for _, character := range host {
			switch {
			case character >= 'a' && character <= 'z', character >= 'A' && character <= 'Z',
				character >= '0' && character <= '9', character == '-', character == '.', character == '_':
			default:
				return invalid("give the name or IP address alone, such as lens.example.org, without a scheme, a port or a path")
			}
		}
	}
	receiverHost, _, err := net.SplitHostPort(strings.TrimSpace(cfg.IngestListen))
	receiverReachable := cfg.ReceivesScans() && err == nil && !isLoopbackListenHost(receiverHost)
	if !receiverReachable && (!cfg.listensBeyondLoopback() || cfg.NoAuth) {
		return fmt.Errorf("--public-host names this system for other systems, and none can reach it: " +
			"use it with a --bind-address or an --ingest-listen beyond loopback")
	}
	return nil
}

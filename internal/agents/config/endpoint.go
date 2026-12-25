package config

import (
	"errors"
	"net"
	"net/url"
	"strings"
	"unicode"
)

// errBaseURL says which base URLs ValidateBaseURL accepts.
var errBaseURL = errors.New("must be an absolute https URL, or http to this machine or a private network")

// ValidateBaseURL checks a base URL that the settings API is asked to store:
// an https URL, or an http URL to this machine or a private network (see
// isPrivateHost), without a user name or password. An empty value selects the
// provider's default endpoint. The error never repeats the URL, which may hold
// a password.
func ValidateBaseURL(raw string) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.Hostname() == "" {
		return errBaseURL
	}
	if u.User != nil {
		return errors.New("must not contain a user name or password")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		if isPrivateHost(u.Hostname()) {
			return nil
		}
		return errors.New("may use http only for this machine or a private network; use https for any other host")
	default:
		return errBaseURL
	}
}

// privateNameSuffixes are domains of names that only a local network or a
// container engine resolves: multicast DNS, home networks, and the host as a
// Docker or Podman container sees it (host.docker.internal). The rest of
// .internal is left out: clouds serve their credentials below it.
var privateNameSuffixes = []string{".local", ".home.arpa", ".docker.internal", ".containers.internal"}

// isPrivateHost reports whether a URL's host is this machine or on a private
// network: localhost, a loopback address, a private address (10.0.0.0/8,
// 172.16.0.0/12, 192.168.0.0/16, fc00::/7), a name below one of the
// privateNameSuffixes, or a name without a dot, such as a container's. A
// link-local address does not count, because cloud machines serve their
// credentials on one, and neither do the names for that service or a number,
// which the resolver may read as any address (134744072 is 8.8.8.8).
func isPrivateHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate()
	}
	for _, suffix := range privateNameSuffixes {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	if host == "" || host == "metadata" || host == "instance-data" {
		return false
	}
	return !strings.ContainsAny(host, ".:%") && host[0] >= 'a' && host[0] <= 'z'
}

// SameEndpoint reports whether two base URLs of the named provider reach the
// same scheme, host and port, so that a key stored for one may be sent to the
// other. An empty base URL stands for the provider's default endpoint.
func SameEndpoint(provider, a, b string) bool {
	return endpointOrigin(provider, a) == endpointOrigin(provider, b)
}

// endpointOrigin returns the scheme, host and port that baseURL reaches. A
// value that is not an absolute URL is returned as written, so that any change
// to it counts as a move.
func endpointOrigin(provider, baseURL string) string {
	raw := strings.TrimSpace(baseURL)
	if raw == "" {
		raw = defaultBaseURL(provider)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return raw
	}
	scheme := strings.ToLower(u.Scheme)
	port := u.Port()
	if port == "" {
		switch scheme {
		case "http":
			port = "80"
		case "https":
			port = "443"
		}
	}
	return scheme + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

// defaultBaseURL is the endpoint a provider's client uses when its base URL is
// empty. The defaults fill in the OpenRouter and Ollama base URLs. An
// OpenAI-compatible server has no default, and Gemini has no client.
func defaultBaseURL(provider string) string {
	switch provider {
	case "openai":
		return DefaultOpenAIBaseURL
	case "anthropic":
		return DefaultAnthropicBaseURL
	case "openrouter":
		return DefaultOpenRouterBaseURL
	case "ollama":
		return DefaultOllamaBaseURL
	default:
		return ""
	}
}

// ValidateAPIKey checks a key that the settings API is asked to store, after
// the blanks around it are removed: a key has no blank or control character
// inside. The error never repeats the key.
func ValidateAPIKey(key string) error {
	for _, r := range key {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return errors.New("must not contain spaces or control characters")
		}
	}
	return nil
}

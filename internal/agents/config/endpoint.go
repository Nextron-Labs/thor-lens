package config

import (
	"errors"
	"net"
	"net/url"
	"strings"
	"unicode"
)

// ValidateBaseURL checks a base URL that the settings API is asked to store:
// an https URL, or an http URL to the loopback interface (localhost,
// 127.0.0.0/8, ::1), without a user name or password. An empty value selects
// the provider's default endpoint. The error never repeats the URL, which may
// hold a password.
func ValidateBaseURL(raw string) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.Hostname() == "" {
		return errors.New("must be an absolute https URL, or http to localhost, 127.0.0.0/8 or ::1")
	}
	if u.User != nil {
		return errors.New("must not contain a user name or password")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		if isLoopbackHost(u.Hostname()) {
			return nil
		}
		return errors.New("may use http only for localhost, 127.0.0.0/8 or ::1; use https for any other host")
	default:
		return errors.New("must be an absolute https URL, or http to localhost, 127.0.0.0/8 or ::1")
	}
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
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
// empty. The defaults fill in the OpenRouter and Ollama base URLs; Gemini has
// no client.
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

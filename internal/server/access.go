package server

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

const (
	// AccessTokenEnv names the environment variable serve reads the access
	// token from.
	AccessTokenEnv = mcpclient.AuthTokenEnv
	// defaultBindAddress keeps the web interface and MCP on this system.
	defaultBindAddress = "127.0.0.1"
	// minAccessTokenLength refuses a token that is short enough to guess.
	// Lens does not slow down or count failed attempts.
	minAccessTokenLength = 16
	// accessTokenFileName is the file below <data-dir>/config that keeps a
	// generated token, so that clients stay configured across restarts.
	accessTokenFileName = "auth-token"
	accessRealm         = "THOR Lens"
)

// AccessSetup says how ResolveAccess settled the access token of a service.
type AccessSetup struct {
	// Resolved is set by ResolveAccess.
	Resolved bool
	// Required is false when the service answers without a token.
	Required bool
	// TokenFile is the file the token was read from or written to; empty for a
	// token from the environment.
	TokenFile string
	// Generated is true when this start wrote a new token to TokenFile.
	Generated bool
}

// bindHost returns the address the web interface and MCP listen on.
func (cfg Config) bindHost() string {
	host := strings.TrimSpace(cfg.BindAddress)
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if host == "" {
		return defaultBindAddress
	}
	return host
}

// listensBeyondLoopback reports whether other systems can reach the web
// interface and MCP at the bind address.
func (cfg Config) listensBeyondLoopback() bool {
	return !isLoopbackListenHost(cfg.bindHost())
}

// localServiceHost returns the host at which this process reaches its own web
// interface and MCP: the bind address, or loopback for a wildcard address.
func (cfg Config) localServiceHost() string {
	ip := net.ParseIP(cfg.bindHost())
	switch {
	case ip == nil:
		return defaultBindAddress
	case ip.IsUnspecified() && ip.To4() == nil:
		return "::1"
	case ip.IsUnspecified():
		return defaultBindAddress
	default:
		return ip.String()
	}
}

func validateBindAddress(cfg Config) error {
	if net.ParseIP(cfg.bindHost()) == nil {
		return fmt.Errorf("invalid --bind-address %q: it must be an IP address such as 127.0.0.1, 0.0.0.0 or ::", cfg.BindAddress)
	}
	return nil
}

// ResolveAccess settles the access token of the web interface and MCP:
//
//   - a token from the environment (Config.AuthToken) or --auth-token-file is
//     required on every request, whatever the bind address;
//   - without one, a service on a loopback address answers without a token,
//     as it always has;
//   - without one, a service on any other address reads the token in
//     <data-dir>/config/auth-token, and writes a new one there first when the
//     file does not exist, unless --no-auth turns the token off.
//
// It needs the paths of ResolveRuntimePaths and records the outcome in
// Config.Access. A second call on its own result changes nothing. MCP over
// stdio has no listener and no token.
func ResolveAccess(cfg Config) (Config, error) {
	if cfg.Access.Resolved {
		return cfg, nil
	}
	cfg, setup, err := resolveAccess(cfg)
	if err != nil {
		return cfg, err
	}
	setup.Resolved = true
	cfg.Access = setup
	return cfg, nil
}

func resolveAccess(cfg Config) (Config, AccessSetup, error) {
	if cfg.MCPStdio {
		return cfg, AccessSetup{}, nil
	}
	if err := validateBindAddress(cfg); err != nil {
		return cfg, AccessSetup{}, err
	}
	token := strings.TrimSpace(cfg.AuthToken)
	tokenFile := strings.TrimSpace(cfg.AuthTokenFile)
	if cfg.NoAuth && (token != "" || tokenFile != "") {
		return cfg, AccessSetup{}, fmt.Errorf("--no-auth cannot be used with an access token (%s or --auth-token-file)", AccessTokenEnv)
	}
	if token != "" {
		if err := validateAccessToken(token); err != nil {
			return cfg, AccessSetup{}, fmt.Errorf("invalid access token in %s: %w", AccessTokenEnv, err)
		}
		cfg.AuthToken = token
		return cfg, AccessSetup{Required: true}, nil
	}
	if tokenFile != "" {
		token, err := readAccessTokenFile(tokenFile)
		if err != nil {
			return cfg, AccessSetup{}, fmt.Errorf("--auth-token-file: %w", err)
		}
		cfg.AuthToken = token
		return cfg, AccessSetup{Required: true, TokenFile: tokenFile}, nil
	}
	if cfg.NoAuth || !cfg.listensBeyondLoopback() {
		return cfg, AccessSetup{}, nil
	}

	tokenFile = filepath.Join(cfg.DataDir, "config", accessTokenFileName)
	token, err := readAccessTokenFile(tokenFile)
	generated := false
	if errors.Is(err, os.ErrNotExist) {
		token, err = writeNewAccessToken(tokenFile)
		generated = err == nil
	}
	if err != nil {
		return cfg, AccessSetup{}, fmt.Errorf("access token for --bind-address %s: %w", cfg.bindHost(), err)
	}
	cfg.AuthToken, cfg.AuthTokenFile = token, tokenFile
	return cfg, AccessSetup{Required: true, TokenFile: tokenFile, Generated: generated}, nil
}

func validateAccessToken(token string) error {
	if len(token) < minAccessTokenLength {
		return fmt.Errorf("it must have at least %d characters", minAccessTokenLength)
	}
	for _, character := range token {
		if unicode.IsSpace(character) || unicode.IsControl(character) {
			return errors.New("it must not hold blanks or control characters")
		}
	}
	return nil
}

// readAccessTokenFile returns the token in path, without the blanks and line
// ends around it.
func readAccessTokenFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(data))
	if err := validateAccessToken(token); err != nil {
		return "", fmt.Errorf("invalid access token in %s: %w", path, err)
	}
	return token, nil
}

// writeNewAccessToken writes a random token to path, which must not exist,
// readable by the owner only, and returns it.
func writeNewAccessToken(path string) (string, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return "", fmt.Errorf("generate an access token: %w", err)
	}
	token := base64.RawURLEncoding.EncodeToString(secret)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := file.WriteString(token + "\n"); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return "", err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return token, nil
}

// accessPolicy is what guardRequests asks of a request before it reaches a
// handler. The zero value is the service without a token.
type accessPolicy struct {
	// tokenHash is the SHA-256 of the access token, nil without one.
	tokenHash []byte
}

func newAccessPolicy(token string) accessPolicy {
	if token == "" {
		return accessPolicy{}
	}
	hash := sha256.Sum256([]byte(token))
	return accessPolicy{tokenHash: hash[:]}
}

func (p accessPolicy) requiresToken() bool {
	return p.tokenHash != nil
}

// authorized reports whether r carries the access token: as a bearer token,
// which MCP clients send, or as the password of HTTP Basic authentication,
// which a browser asks its user for. The user name is not read.
func (p accessPolicy) authorized(r *http.Request) bool {
	if !p.requiresToken() {
		return true
	}
	presented := ""
	if scheme, credentials, found := strings.Cut(r.Header.Get("Authorization"), " "); found && strings.EqualFold(scheme, "Bearer") {
		presented = strings.TrimSpace(credentials)
	} else if _, password, ok := r.BasicAuth(); ok {
		presented = password
	}
	if presented == "" {
		return false
	}
	// Comparing hashes takes the same time whatever the presented length.
	hash := sha256.Sum256([]byte(presented))
	return subtle.ConstantTimeCompare(hash[:], p.tokenHash) == 1
}

// challenge answers a request without the token. A browser shows its login
// dialog for the Basic challenge; MCP clients are configured with the header.
// The API and MCP answer with a JSON error, a page with a sentence for the
// person who dismissed the dialog.
func (p accessPolicy) challenge(w http.ResponseWriter, r *http.Request) {
	scheme := "Basic"
	if isUnderPath(r.URL.Path, "/mcp") {
		scheme = "Bearer"
	}
	w.Header().Set("WWW-Authenticate", fmt.Sprintf(`%s realm=%q, charset="UTF-8"`, scheme, accessRealm))
	if isUnderPath(r.URL.Path, "/api") || isUnderPath(r.URL.Path, "/mcp") {
		writeError(w, http.StatusUnauthorized, "this THOR Lens service needs its access token: send Authorization: Bearer <token>, or enter the token as the password in the browser's login dialog")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = w.Write([]byte("THOR Lens needs its access token.\n\nReload this page and enter any user name and the access token as the password.\n" +
		"The person who runs this service finds the token in its start output or in config/auth-token of its data directory.\n"))
}

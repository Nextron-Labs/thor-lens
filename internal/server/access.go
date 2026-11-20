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
	// accessCookieName names the cookie of the sign-in page.
	accessCookieName = "thorlens_access"
	// accessRequiredHeader marks an answer that was refused for the missing
	// access token, so that the web interface can tell it from a 401 that a
	// handler passes on, and show the sign-in page.
	accessRequiredHeader = "X-THOR-Lens-Access"
	// signInPath is where the sign-in page posts the token.
	signInPath = "/sign-in"
	// signOutPath forgets the browser's cookie.
	signOutPath = "/sign-out"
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
	// Pending is true when InspectAccess found no token yet: serve writes one
	// to TokenFile at its first start. Config.AuthToken is empty then.
	Pending bool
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
	cfg, setup, err := resolveAccess(cfg, true)
	if err != nil {
		return cfg, err
	}
	setup.Resolved = true
	cfg.Access = setup
	return cfg, nil
}

// InspectAccess settles the access token as ResolveAccess does, for a command
// that describes a service and must not change it: it writes nothing. Where
// serve would write a new token, the result has Access.Pending set and no
// token. Its result is not for serving; Access.Resolved stays false.
func InspectAccess(cfg Config) (Config, error) {
	cfg, setup, err := resolveAccess(cfg, false)
	if err != nil {
		return cfg, err
	}
	cfg.Access = setup
	return cfg, nil
}

// resolveAccess settles the access token. With write false it leaves a
// missing token file missing.
func resolveAccess(cfg Config, write bool) (Config, AccessSetup, error) {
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
	if errors.Is(err, os.ErrNotExist) && !write {
		cfg.AuthTokenFile = tokenFile
		return cfg, AccessSetup{Required: true, TokenFile: tokenFile, Pending: true}, nil
	}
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
	// session is the value of the cookie a browser gets for the token on the
	// sign-in page. It is derived from the token, so it holds as long as the
	// token does, across restarts, and does not reveal it.
	session string
	// mode colors the sign-in page as the web interface is colored.
	mode string
}

func newAccessPolicy(token, mode string) accessPolicy {
	if token == "" {
		return accessPolicy{}
	}
	hash := sha256.Sum256([]byte(token))
	session := sha256.Sum256([]byte("THOR Lens browser session\n" + token))
	return accessPolicy{
		tokenHash: hash[:],
		session:   base64.RawURLEncoding.EncodeToString(session[:]),
		mode:      mode,
	}
}

func (p accessPolicy) requiresToken() bool {
	return p.tokenHash != nil
}

// isToken reports whether presented is the access token.
func (p accessPolicy) isToken(presented string) bool {
	if presented == "" || !p.requiresToken() {
		return false
	}
	// Comparing hashes takes the same time whatever the presented length.
	hash := sha256.Sum256([]byte(presented))
	return subtle.ConstantTimeCompare(hash[:], p.tokenHash) == 1
}

// authorized reports whether r carries the access token: as a bearer token,
// which MCP clients and scripts send, as the cookie of the sign-in page, which
// a browser sends, or as the password of HTTP Basic authentication, which
// tools such as curl -u send. The Basic user name is not read.
func (p accessPolicy) authorized(r *http.Request) bool {
	if !p.requiresToken() {
		return true
	}
	if scheme, credentials, found := strings.Cut(r.Header.Get("Authorization"), " "); found && strings.EqualFold(scheme, "Bearer") {
		return p.isToken(strings.TrimSpace(credentials))
	}
	if _, password, ok := r.BasicAuth(); ok {
		return p.isToken(strings.TrimSpace(password))
	}
	if cookie, err := r.Cookie(accessCookieName); err == nil {
		return subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(p.session)) == 1
	}
	return false
}

// challenge answers a request without the token. A browser that asks for a
// page gets the sign-in page; the API and MCP answer with a JSON error, any
// other request with a sentence. No answer carries a Basic challenge, which
// would make a browser show its own dialog with a user name that Lens does
// not have.
func (p accessPolicy) challenge(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("WWW-Authenticate", fmt.Sprintf("Bearer realm=%q", accessRealm))
	w.Header().Set(accessRequiredHeader, "token")
	switch {
	case isUnderPath(r.URL.Path, "/api") || isUnderPath(r.URL.Path, "/mcp"):
		writeError(w, http.StatusUnauthorized, "this THOR Lens service needs its access token: send Authorization: Bearer <token>, or sign in on the page of the service in a browser")
	case asksForPage(r):
		p.writeSignInPage(w, r, http.StatusUnauthorized, r.URL.RequestURI(), "")
	default:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("THOR Lens needs its access token.\n\nOpen this address in a browser to sign in with the token, or send the header Authorization: Bearer <token>.\n" +
			"The person who runs this service finds the token in its start output or in config/auth-token of its data directory.\n"))
	}
}

// asksForPage reports whether r is a browser navigating to a page, as opposed
// to a script, a stylesheet or a command-line client.
func asksForPage(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	if destination := r.Header.Get("Sec-Fetch-Dest"); destination != "" {
		return destination == "document"
	}
	return strings.Contains(r.Header.Get("Accept"), "text/html")
}

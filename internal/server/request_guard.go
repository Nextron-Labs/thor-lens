package server

import (
	"mime"
	"net"
	"net/http"
	"strings"
)

const (
	// contentSecurityPolicy keeps the UI to its own scripts, styles and
	// connections and out of other pages' frames. Mantine writes its theme
	// variables and responsive styles into <style> elements, so inline styles
	// are allowed; inline scripts are not.
	contentSecurityPolicy = "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; " +
		"object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
	// immutableAssetCacheControl lets a browser keep a file under /assets/:
	// Vite names each one after a hash of its content.
	immutableAssetCacheControl = "public, max-age=31536000, immutable"
)

// guardRequests is the one middleware in front of both listeners, the web
// port and a separate --mcp-port, of a service without an access token. Such
// a service listens on loopback, or is reached through a local port forward,
// so it answers only requests that a page on another site cannot make for
// the user:
//
//   - the Host must be 127.0.0.1, localhost or [::1], on any port, so that a
//     DNS-rebinding page is not same-origin, while SSH tunnels and other
//     local forwards keep working; a request without a Host is refused;
//   - an Origin, when sent, must be the request's own scheme and Host;
//   - on /api and /mcp, a browser's Sec-Fetch-Site must not be cross-site or
//     same-site (another local port is same-site);
//   - an /api request that is not GET, HEAD or OPTIONS needs
//     X-THOR-Lens-Request: 1, which a cross-site page cannot send without a
//     CORS preflight that the service never grants, and a body, when it has
//     one, must be application/json. The browser upload is multipart and
//     checks its own type.
//
// /mcp needs no request header, which stock MCP clients cannot send. Every
// answer carries the security headers and a cache rule; none allows another
// origin.
func guardRequests(next http.Handler) http.Handler {
	return guardRequestsFor(accessPolicy{}, next)
}

// guardRequestsFor is guardRequests for a service with an access token, see
// ResolveAccess. With a token:
//
//   - the Host may be any name or address at which the service is reached,
//     because a DNS-rebinding page has no token to send;
//   - every request needs the token: as a bearer token, as the cookie that a
//     browser gets for it on the sign-in page (/sign-in, see serveSignIn), or
//     as the password of HTTP Basic authentication. GET and HEAD /healthz
//     need none: it holds no case data and a container health check asks it;
//   - an Origin must name the request's Host under either scheme, so that
//     the UI also works behind a reverse proxy that terminates TLS.
//
// The other rules apply unchanged.
func guardRequestsFor(access accessPolicy, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api := isUnderPath(r.URL.Path, "/api")
		programmatic := api || isUnderPath(r.URL.Path, "/mcp")

		header := w.Header()
		header.Set("Content-Security-Policy", contentSecurityPolicy)
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("X-Frame-Options", "DENY")
		header.Set("Referrer-Policy", "no-referrer")
		if programmatic {
			header.Set("Cache-Control", "no-store")
		} else {
			// The document and the other unhashed files are revalidated;
			// staticFileRules lets the hashed assets be kept.
			header.Set("Cache-Control", "no-cache")
		}

		if access.requiresToken() {
			if strings.TrimSpace(r.Host) == "" {
				writeError(w, http.StatusForbidden, "THOR Lens answers only requests that name a Host")
				return
			}
		} else if !isLoopbackHost(r.Host) {
			writeError(w, http.StatusForbidden, "THOR Lens answers only requests for 127.0.0.1, localhost or [::1]")
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && !isSameOrigin(origin, r) &&
			!(access.requiresToken() && isSameHostOrigin(origin, r)) {
			writeError(w, http.StatusForbidden, "requests from another origin are not accepted")
			return
		}
		if programmatic {
			switch r.Header.Get("Sec-Fetch-Site") {
			case "cross-site", "same-site":
				writeError(w, http.StatusForbidden, "requests from another site are not accepted")
				return
			}
		}
		if access.requiresToken() && (r.URL.Path == signInPath || r.URL.Path == signOutPath) {
			access.serveSignIn(w, r)
			return
		}
		if !access.authorized(r) && !isHealthProbe(r) {
			access.challenge(w, r)
			return
		}
		if !programmatic {
			next.ServeHTTP(w, r)
			return
		}
		if api && !isSafeMethod(r.Method) {
			if r.Header.Get(setupRequestHeader) != "1" {
				writeError(w, http.StatusForbidden, "a request that changes something needs the header "+setupRequestHeader+": 1")
				return
			}
			if r.ContentLength != 0 && !isJSONContent(r) && !isBrowserUpload(r) {
				writeError(w, http.StatusUnsupportedMediaType, "the request body must be application/json")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// isUnderPath reports whether path is root or below it.
func isUnderPath(path, root string) bool {
	return path == root || strings.HasPrefix(path, root+"/")
}

func isSafeMethod(method string) bool {
	return method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
}

// isLoopbackHost reports whether a Host header names 127.0.0.1, localhost or
// [::1], with or without a port.
func isLoopbackHost(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
		if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
			host = host[1 : len(host)-1]
		} else if strings.Contains(host, ":") {
			// An IPv6 address must be in brackets.
			return false
		}
	}
	return host == "127.0.0.1" || host == "::1" || strings.EqualFold(host, "localhost")
}

// isSameOrigin reports whether origin is the scheme and Host of r. A browser
// leaves the scheme's default port out of Origin.
func isSameOrigin(origin string, r *http.Request) bool {
	scheme, defaultPort := "http", ":80"
	if r.TLS != nil {
		scheme, defaultPort = "https", ":443"
	}
	return strings.EqualFold(strings.TrimSuffix(origin, defaultPort), scheme+"://"+strings.TrimSuffix(r.Host, defaultPort))
}

// isSameHostOrigin reports whether origin names the Host of r under http or
// https. A reverse proxy that terminates TLS passes the browser's https
// Origin to a service that answers http.
func isSameHostOrigin(origin string, r *http.Request) bool {
	for _, candidate := range []struct{ scheme, defaultPort string }{{"http", ":80"}, {"https", ":443"}} {
		if strings.EqualFold(strings.TrimSuffix(origin, candidate.defaultPort), candidate.scheme+"://"+strings.TrimSuffix(r.Host, candidate.defaultPort)) {
			return true
		}
	}
	return false
}

// isHealthProbe reports whether r asks /healthz the way a monitoring probe
// does.
func isHealthProbe(r *http.Request) bool {
	return r.URL.Path == "/healthz" && (r.Method == http.MethodGet || r.Method == http.MethodHead)
}

func isJSONContent(r *http.Request) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && mediaType == "application/json"
}

// isBrowserUpload reports whether r is the browser import's upload, which is
// multipart form data; handleCreateImport refuses any other body.
func isBrowserUpload(r *http.Request) bool {
	return r.Method == http.MethodPost && r.URL.Path == "/api/imports"
}

// staticFileRules answers a directory, such as /assets/, with 404 instead of
// a listing of its files, and lets a browser keep the content-hashed files
// under /assets/.
func staticFileRules(files http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/assets/") {
			// http.FileServer drops it again when it answers with an error.
			w.Header().Set("Cache-Control", immutableAssetCacheControl)
		}
		files.ServeHTTP(w, r)
	})
}

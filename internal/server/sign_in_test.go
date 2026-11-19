package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func asBrowserPage(request *http.Request) {
	request.Header.Set("Accept", "text/html,application/xhtml+xml,*/*;q=0.8")
	request.Header.Set("Sec-Fetch-Dest", "document")
}

func signInForm(token, next string) (string, func(*http.Request)) {
	form := url.Values{"token": {token}, "next": {next}, "username": {"THOR Lens"}}
	return form.Encode(), func(request *http.Request) {
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
}

func sessionCookieOf(t *testing.T, response guardResponse) *http.Cookie {
	t.Helper()
	for _, cookie := range (&http.Response{Header: response.header}).Cookies() {
		if cookie.Name == accessCookieName {
			return cookie
		}
	}
	return nil
}

// A browser that opens a service with an access token gets a page with one
// field for the token, not the browser's own dialog with a user name.
func TestBrowserWithoutTheTokenGetsTheSignInPage(t *testing.T) {
	service := startAccessTestService(t, func(cfg *Config) {
		cfg.AuthToken = accessTestToken
		cfg.BindAddress = "0.0.0.0"
	})

	for _, path := range []string{"/", "/timeline?host=srv01&score=80"} {
		response := sendGuardRequest(t, http.MethodGet, service.webURL+path, "", asBrowserPage)
		if response.status != http.StatusUnauthorized || !strings.HasPrefix(response.header.Get("Content-Type"), "text/html") {
			t.Fatalf("GET %s = %d %q, want 401 with the sign-in page", path, response.status, response.header.Get("Content-Type"))
		}
		for _, want := range []string{
			"Sign in with the access token",
			`<form method="post" action="/sign-in">`,
			`name="token"`,
			"there is no user name",
			"docker logs &lt;container&gt;",
			"config/auth-token",
			"Authorization: Bearer &lt;token&gt;",
			// The page wears the color of the service profile.
			"--accent: " + signInAccentService,
			`<span class="profile">service</span>`,
		} {
			if !strings.Contains(response.body, want) {
				t.Errorf("sign-in page for %s lacks %q", path, want)
			}
		}
		if strings.Contains(response.header.Get("WWW-Authenticate"), "Basic") {
			t.Errorf("GET %s asks with %q, which opens the browser's own dialog", path, response.header.Get("WWW-Authenticate"))
		}
		// With no-referrer, the policy of the other pages, a browser posts
		// the form with "Origin: null" and the service refuses it.
		if policy := response.header.Get("Referrer-Policy"); policy != "same-origin" {
			t.Errorf("sign-in page for %s Referrer-Policy = %q, want same-origin so that its form names its origin", path, policy)
		}
		if response.header.Get("Cache-Control") != "no-store" {
			t.Errorf("sign-in page Cache-Control = %q, want no-store", response.header.Get("Cache-Control"))
		}
		if strings.Contains(response.body, accessTestToken) {
			t.Errorf("the sign-in page for %s holds the token", path)
		}
		if strings.Contains(response.body, "<script") {
			t.Errorf("the sign-in page for %s holds a script, which the content security policy refuses", path)
		}
	}

	// The page remembers where the browser wanted to go.
	deep := sendGuardRequest(t, http.MethodGet, service.webURL+"/timeline?host=srv01&score=80", "", asBrowserPage)
	if !strings.Contains(deep.body, `name="next" value="/timeline?host=srv01&amp;score=80"`) {
		t.Errorf("the sign-in page does not carry the requested path:\n%s", deep.body)
	}

	shown := sendGuardRequest(t, http.MethodGet, service.webURL+signInPath, "", asBrowserPage)
	if shown.status != http.StatusOK || !strings.Contains(shown.body, "Sign in with the access token") {
		t.Errorf("GET /sign-in = %d, want 200 with the sign-in page", shown.status)
	}
}

func TestSignInPageAcceptsTheTokenAndSetsTheSessionCookie(t *testing.T) {
	service := startAccessTestService(t, func(cfg *Config) { cfg.AuthToken = accessTestToken })

	for name, token := range map[string]string{
		"a wrong token":           "wrong-token-0000000000",
		"an empty token":          "",
		"a container identifier":  "5e0f930f5b2623a19c8550cbea9d19e9ef2c44ab4279b29e0580f1986ce61d06",
		"the token with a suffix": accessTestToken + "x",
	} {
		body, configure := signInForm(token, "/")
		response := sendGuardRequest(t, http.MethodPost, service.webURL+signInPath, body, configure)
		if response.status != http.StatusUnauthorized || !strings.Contains(response.body, "That is not the access token of this service") {
			t.Errorf("POST /sign-in with %s = %d, want 401 with the sign-in page and its error", name, response.status)
		}
		if cookie := sessionCookieOf(t, response); cookie != nil {
			t.Errorf("POST /sign-in with %s set the cookie %q", name, cookie.Value)
		}
	}

	// A token copied from a terminal may carry blanks and a line end.
	body, configure := signInForm("  "+accessTestToken+"\r\n", "/timeline?host=srv01")
	response := sendGuardRequest(t, http.MethodPost, service.webURL+signInPath, body, configure)
	if response.status != http.StatusSeeOther || response.header.Get("Location") != "/timeline?host=srv01" {
		t.Fatalf("POST /sign-in with the token = %d to %q, want 303 to the requested path; body=%s",
			response.status, response.header.Get("Location"), response.body)
	}
	// A browser names the origin of the service with the form.
	body, configure = signInForm(accessTestToken, "/")
	fromBrowser := sendGuardRequest(t, http.MethodPost, service.webURL+signInPath, body, func(request *http.Request) {
		configure(request)
		request.Header.Set("Origin", service.webURL)
		request.Header.Set("Sec-Fetch-Site", "same-origin")
	})
	if fromBrowser.status != http.StatusSeeOther || sessionCookieOf(t, fromBrowser) == nil {
		t.Errorf("POST /sign-in with the origin of the service = %d, want 303 with the cookie; body=%s", fromBrowser.status, fromBrowser.body)
	}
	cookie := sessionCookieOf(t, response)
	if cookie == nil {
		t.Fatal("POST /sign-in with the token set no cookie")
	}
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.Path != "/" || cookie.Secure || cookie.MaxAge != 0 {
		t.Errorf("session cookie = %+v, want HttpOnly, SameSite=Lax, Path=/, no Secure over http and no lifetime", cookie)
	}
	if cookie.Value == accessTestToken || strings.Contains(cookie.Value, accessTestToken) {
		t.Error("the session cookie holds the access token itself")
	}

	withCookie := func(request *http.Request) {
		request.AddCookie(&http.Cookie{Name: accessCookieName, Value: cookie.Value})
	}
	for _, path := range []string{"/", "/api/app-state"} {
		if answer := sendGuardRequest(t, http.MethodGet, service.webURL+path, "", withCookie); answer.status != http.StatusOK {
			t.Errorf("GET %s with the session cookie = %d, want 200; body=%s", path, answer.status, answer.body)
		}
	}
	if answer := sendGuardRequest(t, http.MethodGet, service.webURL+signInPath, "", withCookie); answer.status != http.StatusSeeOther || answer.header.Get("Location") != "/" {
		t.Errorf("GET /sign-in with the session cookie = %d to %q, want 303 to /", answer.status, answer.header.Get("Location"))
	}
	wrongCookie := func(request *http.Request) {
		request.AddCookie(&http.Cookie{Name: accessCookieName, Value: cookie.Value + "x"})
	}
	if answer := sendGuardRequest(t, http.MethodGet, service.webURL+"/api/app-state", "", wrongCookie); answer.status != http.StatusUnauthorized {
		t.Errorf("GET /api/app-state with a wrong cookie = %d, want 401", answer.status)
	}

	// Behind a reverse proxy that terminates TLS the cookie is for https only.
	body, configure = signInForm(accessTestToken, "/")
	proxied := sendGuardRequest(t, http.MethodPost, service.webURL+signInPath, body, func(request *http.Request) {
		configure(request)
		request.Header.Set("X-Forwarded-Proto", "https")
	})
	if secure := sessionCookieOf(t, proxied); secure == nil || !secure.Secure {
		t.Errorf("session cookie behind an https proxy = %+v, want Secure", secure)
	}

	// Signing out takes the cookie away.
	signedOut := sendGuardRequest(t, http.MethodPost, service.webURL+signOutPath, "", withCookie)
	if removed := sessionCookieOf(t, signedOut); signedOut.status != http.StatusSeeOther || removed == nil || removed.MaxAge >= 0 || removed.Value != "" {
		t.Errorf("POST /sign-out = %d with cookie %+v, want 303 and an expired, empty cookie", signedOut.status, removed)
	}
	if answer := sendGuardRequest(t, http.MethodGet, service.webURL+signOutPath, "", nil); answer.status != http.StatusMethodNotAllowed {
		t.Errorf("GET /sign-out = %d, want 405", answer.status)
	}
}

func TestSignInRefusesAnotherSiteAndAnotherTarget(t *testing.T) {
	service := startAccessTestService(t, func(cfg *Config) { cfg.AuthToken = accessTestToken })

	body, configure := signInForm(accessTestToken, "/")
	for name, header := range map[string][2]string{
		"a form on another site":       {"Sec-Fetch-Site", "cross-site"},
		"a form on another port":       {"Sec-Fetch-Site", "same-site"},
		"the origin of another site":   {"Origin", "https://attacker.example"},
		"a form that hides its origin": {"Origin", "null"},
	} {
		response := sendGuardRequest(t, http.MethodPost, service.webURL+signInPath, body, func(request *http.Request) {
			configure(request)
			request.Header.Set(header[0], header[1])
		})
		if response.status != http.StatusForbidden || sessionCookieOf(t, response) != nil {
			t.Errorf("POST /sign-in from %s = %d, want 403 without a cookie", name, response.status)
		}
	}

	for target, want := range map[string]string{
		"/cases":                     "/cases",
		"/timeline?a=1&b=2":          "/timeline?a=1&b=2",
		"":                           "/",
		"https://attacker.example/":  "/",
		"//attacker.example/":        "/",
		"/\\attacker.example":        "/",
		"/ok\r\nSet-Cookie: x=1":     "/",
		"javascript:alert(1)":        "/",
		"/sign-in":                   "/",
		"/sign-out?x=1":              "/",
		"relative/path":              "/",
		"/sign-inside-a-longer-name": "/sign-inside-a-longer-name",
	} {
		if got := localRedirectTarget(target); got != want {
			t.Errorf("localRedirectTarget(%q) = %q, want %q", target, got, want)
		}
	}
}

// A service without an access token has no sign-in page: the path belongs to
// the web interface like any other.
func TestServiceWithoutTokenHasNoSignInPage(t *testing.T) {
	service := startAccessTestService(t, func(*Config) {})

	response := sendGuardRequest(t, http.MethodGet, service.webURL+signInPath, "", asBrowserPage)
	if strings.Contains(response.body, "Sign in with the access token") {
		t.Errorf("GET /sign-in without a token = %d with the sign-in page", response.status)
	}
	if response.header.Get("X-THOR-Lens-Access") != "" {
		t.Error("a service without a token marks an answer as refused for the token")
	}
}

func TestSignInPageWearsTheColorOfTheProfile(t *testing.T) {
	// A token on loopback keeps the workstation profile.
	service := startAccessTestService(t, func(cfg *Config) { cfg.AuthToken = accessTestToken })
	response := sendGuardRequest(t, http.MethodGet, service.webURL+"/", "", asBrowserPage)
	for _, want := range []string{"--accent: " + signInAccentWorkstation, `<span class="profile">workstation</span>`} {
		if !strings.Contains(response.body, want) {
			t.Errorf("sign-in page of a workstation lacks %q", want)
		}
	}
}

// The web interface shows the access token to whoever presented it, and to
// nobody else.
func TestAccessTokenIsShownOnlyToWhoPresentedIt(t *testing.T) {
	service := startAccessTestService(t, func(cfg *Config) { cfg.AuthToken = accessTestToken })

	stranger := sendGuardRequest(t, http.MethodGet, service.webURL+"/api/access-token", "", nil)
	requireJSONError(t, "GET /api/access-token without the token", stranger, http.StatusUnauthorized)
	if strings.Contains(stranger.body, accessTestToken) {
		t.Fatal("GET /api/access-token without the token answered with the token")
	}

	body, configure := signInForm(accessTestToken, "/")
	signedIn := sendGuardRequest(t, http.MethodPost, service.webURL+signInPath, body, configure)
	cookie := sessionCookieOf(t, signedIn)
	if cookie == nil {
		t.Fatal("signing in set no cookie")
	}
	for name, present := range map[string]func(*http.Request){
		"the session cookie": func(request *http.Request) {
			request.AddCookie(&http.Cookie{Name: accessCookieName, Value: cookie.Value})
		},
		"the bearer token": func(request *http.Request) { request.Header.Set("Authorization", "Bearer "+accessTestToken) },
	} {
		response := sendGuardRequest(t, http.MethodGet, service.webURL+"/api/access-token", "", present)
		if response.status != http.StatusOK {
			t.Fatalf("GET /api/access-token with %s = %d, want 200; body=%s", name, response.status, response.body)
		}
		var answer accessTokenResponse
		if err := json.Unmarshal([]byte(response.body), &answer); err != nil {
			t.Fatalf("GET /api/access-token with %s: %v; body=%s", name, err, response.body)
		}
		if answer.Token != accessTestToken || answer.Variable != AccessTokenEnv {
			t.Errorf("GET /api/access-token with %s = %+v, want the token and %s", name, answer, AccessTokenEnv)
		}
		if response.header.Get("Cache-Control") != "no-store" {
			t.Errorf("GET /api/access-token with %s Cache-Control = %q, want no-store", name, response.header.Get("Cache-Control"))
		}
	}
}

func TestServiceWithoutTokenHasNoAccessTokenToShow(t *testing.T) {
	service := startAccessTestService(t, func(*Config) {})
	response := sendGuardRequest(t, http.MethodGet, service.webURL+"/api/access-token", "", nil)
	requireJSONError(t, "GET /api/access-token without a token configured", response, http.StatusNotFound)
}

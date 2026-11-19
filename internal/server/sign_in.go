package server

import (
	"bytes"
	"html/template"
	"net/http"
	"strings"
)

// maxSignInBody bounds the form of the sign-in page: one token and one path.
const maxSignInBody = 8 << 10

// signInPage is the page a browser gets instead of a page of the service
// while it has not presented the access token. It has no script and loads no
// file, so it needs nothing that the token protects. Its colors are those of
// the web interface (web/src/theme.ts) and its accent that of the profile
// (web/src/utils/profile.ts).
var signInPage = template.Must(template.New("sign-in").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex">
<title>Sign in · THOR Lens</title>
<style>
  :root { color-scheme: dark; --accent: {{.Accent}}; }
  * { box-sizing: border-box; }
  body { margin: 0; min-height: 100vh; display: flex; align-items: center; justify-content: center; padding: 24px 16px;
    background: #0b1115; color: #f1f5f7;
    font: 15px/1.5 -apple-system, BlinkMacSystemFont, "Segoe UI", Helvetica, Arial, sans-serif; }
  main { width: 100%; max-width: 460px; background: #111a20; border: 1px solid #22303a; border-top: 3px solid var(--accent);
    border-radius: 10px; padding: 28px 28px 24px; }
  .brand { display: flex; align-items: center; gap: 10px; margin-bottom: 20px; }
  .brand strong { font-size: 17px; letter-spacing: 0.2px; }
  .profile { font-size: 11px; font-weight: 700; letter-spacing: 1.2px; text-transform: uppercase; color: var(--accent);
    border: 1px solid var(--accent); border-radius: 999px; padding: 1px 9px; }
  h1 { font-size: 21px; line-height: 1.3; margin: 0 0 8px; }
  p { margin: 0 0 14px; color: #9fb0ba; }
  label { display: block; font-weight: 600; margin: 18px 0 6px; }
  input[type=password] { width: 100%; padding: 10px 12px; border-radius: 6px; border: 1px solid #33434e; background: #0b1115;
    color: #f1f5f7; font: 14px ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; }
  input[type=password]:focus-visible, button:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }
  button { margin-top: 16px; width: 100%; padding: 10px 12px; border: 0; border-radius: 6px; background: var(--accent);
    color: #06110a; font: inherit; font-weight: 700; cursor: pointer; }
  .error { margin: 14px 0 0; padding: 10px 12px; border-radius: 6px; border: 1px solid #ff6b6b; color: #ffd0d0;
    background: rgba(255, 107, 107, 0.08); }
  .where { margin-top: 22px; padding-top: 16px; border-top: 1px solid #22303a; font-size: 13.5px; }
  .where h2 { font-size: 13.5px; margin: 0 0 6px; color: #f1f5f7; }
  .where ul { margin: 0 0 12px; padding-left: 18px; color: #9fb0ba; }
  .where p { margin: 0; font-size: 13px; }
  code { font: 12.5px ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; color: #f1f5f7; overflow-wrap: anywhere; }
  .hidden { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); }
</style>
</head>
<body>
<main>
  <div class="brand"><strong>THOR Lens</strong><span class="profile">{{.Profile}}</span></div>
  <h1>Sign in with the access token</h1>
  <p>This THOR Lens can be reached from other systems, so it asks for its access token. The token is the only credential: there is no user name and no account.</p>
  <form method="post" action="{{.Action}}">
    <input type="hidden" name="next" value="{{.Next}}">
    <!-- A password manager stores the token under this name. -->
    <input class="hidden" type="text" name="username" value="THOR Lens" autocomplete="username" tabindex="-1" aria-hidden="true">
    <label for="token">Access token</label>
    <input id="token" type="password" name="token" autocomplete="current-password" autocapitalize="off" spellcheck="false" required autofocus{{if .Error}} aria-describedby="error" aria-invalid="true"{{end}}>
    {{if .Error}}<p class="error" id="error" role="alert">{{.Error}}</p>{{end}}
    <button type="submit">Sign in</button>
  </form>
  <div class="where">
    <h2>Where the token is</h2>
    <ul>
      <li>In the start output of the service, under <strong>Access token</strong>. For a container: <code>docker logs &lt;container&gt;</code></li>
      <li>In the file <code>config/auth-token</code> of the data directory. For a container: <code>docker exec &lt;container&gt; cat /data/config/auth-token</code></li>
      <li>Whoever started the service with <code>THORLENS_AUTH_TOKEN</code> chose it.</li>
    </ul>
    <p>MCP clients and scripts do not sign in here. They send the header <code>Authorization: Bearer &lt;token&gt;</code>.</p>
  </div>
</main>
</body>
</html>
`))

const (
	signInAccentWorkstation = "#12cdf4"
	signInAccentService     = "#42e925"
	signInWrongToken        = "That is not the access token of this service. Paste the whole token, without blanks around it. The long identifier that docker run prints is not the token: the token is in the output of docker logs."
)

type signInPageData struct {
	Profile string
	// Accent is typed as CSS because the template writes it into the style
	// sheet; it is one of the two constants above.
	Accent template.CSS
	Action string
	Next   string
	Error  string
}

// writeSignInPage answers with the sign-in page. next is the path the browser
// asked for and is sent on to after the token was accepted.
func (p accessPolicy) writeSignInPage(w http.ResponseWriter, r *http.Request, status int, next, problem string) {
	data := signInPageData{Profile: p.profile, Accent: signInAccentWorkstation, Action: signInPath, Next: localRedirectTarget(next), Error: problem}
	if p.profile == ProfileService {
		data.Accent = signInAccentService
	}
	if data.Profile == "" {
		data.Profile = ProfileWorkstation
	}
	var page bytes.Buffer
	if err := signInPage.Execute(&page, data); err != nil {
		writeInternalError(w, r, "the sign-in page could not be written", err)
		return
	}
	header := w.Header()
	header.Set("Content-Type", "text/html; charset=utf-8")
	header.Set("Cache-Control", "no-store")
	// Under the no-referrer policy of the other pages a browser sends the
	// form with "Origin: null", which guardRequestsFor refuses as another
	// origin. This policy makes it name the origin of the service.
	header.Set("Referrer-Policy", "same-origin")
	w.WriteHeader(status)
	_, _ = w.Write(page.Bytes())
}

// serveSignIn answers the two paths of the sign-in page, which a browser
// reaches without the token:
//
//   - GET /sign-in shows the page, or sends a browser that already has the
//     token on to the service;
//   - POST /sign-in reads the token from the form and, when it is the access
//     token, gives the browser the session cookie and sends it on;
//   - POST /sign-out takes the cookie away again. The web interface sends it
//     with fetch, which names its origin under any referrer policy.
//
// guardRequestsFor has checked Host and Origin before; a form on another site
// is refused here as the API refuses it.
func (p accessPolicy) serveSignIn(w http.ResponseWriter, r *http.Request) {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "cross-site", "same-site":
		writeError(w, http.StatusForbidden, "requests from another site are not accepted")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	signOut := r.URL.Path == signOutPath
	switch {
	case r.Method == http.MethodPost && signOut:
		http.SetCookie(w, p.sessionCookie(r, false))
		http.Redirect(w, r, "/", http.StatusSeeOther)
	case r.Method == http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, maxSignInBody)
		if err := r.ParseForm(); err != nil {
			p.writeSignInPage(w, r, http.StatusBadRequest, "/", "The sign-in form could not be read. Try again.")
			return
		}
		next := r.PostForm.Get("next")
		// A token copied from a terminal often carries a blank or a line end.
		if !p.isToken(strings.TrimSpace(r.PostForm.Get("token"))) {
			w.Header().Set(accessRequiredHeader, "token")
			p.writeSignInPage(w, r, http.StatusUnauthorized, next, signInWrongToken)
			return
		}
		http.SetCookie(w, p.sessionCookie(r, true))
		http.Redirect(w, r, localRedirectTarget(next), http.StatusSeeOther)
	case (r.Method == http.MethodGet || r.Method == http.MethodHead) && !signOut:
		if p.authorized(r) {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		p.writeSignInPage(w, r, http.StatusOK, "/", "")
	default:
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// sessionCookie is the cookie that stands for the access token in a browser,
// or, with signedIn false, the one that removes it. The browser keeps it
// until it is closed, does not show it to scripts, and does not send it with
// a request that another site makes.
func (p accessPolicy) sessionCookie(r *http.Request, signedIn bool) *http.Cookie {
	cookie := &http.Cookie{
		Name:     accessCookieName,
		Value:    p.session,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		// The service itself answers http; a reverse proxy that terminates
		// TLS names the scheme the browser used.
		Secure: r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
	}
	if !signedIn {
		cookie.Value, cookie.MaxAge = "", -1
	}
	return cookie
}

// localRedirectTarget returns target when it is a path of this service, and
// "/" otherwise, so that the sign-in form cannot send a browser to another
// site or back to itself.
func localRedirectTarget(target string) string {
	if !strings.HasPrefix(target, "/") || strings.HasPrefix(target, "//") || strings.ContainsAny(target, "\\\r\n\t") {
		return "/"
	}
	path, _, _ := strings.Cut(target, "?")
	if path == signInPath || path == signOutPath {
		return "/"
	}
	return target
}

// accessTokenResponse is the answer of GET /api/access-token.
type accessTokenResponse struct {
	// Token is the access token of this service.
	Token string `json:"token"`
	// Variable names the environment variable from which MCP clients, as the
	// web interface sets them up, and thorlens-agents read the token.
	Variable string `json:"variable"`
}

// handleAccessToken shows the access token to someone who presented it, so
// that the web interface can hand it to the person who sets up an AI client
// and who otherwise finds it only in the start output and the token file.
// guardRequestsFor let the request pass, so its sender has the token already,
// or the cookie that the sign-in page gave for it: the answer reveals nothing
// to a stranger, but it does turn a signed-in browser into the token. A
// service without an access token answers 404.
func (h *caseHost) handleAccessToken(w http.ResponseWriter, _ *http.Request) {
	token := strings.TrimSpace(h.cfg.AuthToken)
	if token == "" {
		writeError(w, http.StatusNotFound, "this THOR Lens service has no access token")
		return
	}
	writeJSON(w, accessTokenResponse{Token: token, Variable: AccessTokenEnv})
}

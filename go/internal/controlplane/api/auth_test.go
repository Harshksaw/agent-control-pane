package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/api"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

// send makes a request with an Origin of the server itself unless origin is
// set, and returns the response with its body read into into, if given.
func send(t *testing.T, c *http.Client, method, url, origin string, body any, into any, hdr ...string) *http.Response {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		t.Fatal(err)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if into != nil {
		if err := json.NewDecoder(resp.Body).Decode(into); err != nil {
			t.Fatalf("decode %s %s: %v", method, url, err)
		}
	}
	return resp
}

func sessionCookie(resp *http.Response) *http.Cookie {
	for _, c := range resp.Cookies() {
		if c.Name == "ro_session" {
			return c
		}
	}
	return nil
}

func TestEveryAPIRouteNeedsASession(t *testing.T) {
	e := newEnv(t, envOptions{terminals: true})
	c := http.DefaultClient
	w := ids.New(ids.Worker)
	for _, path := range []string{
		"/api/v1/system/status", "/api/v1/workers", "/api/v1/workers/" + w, "/api/v1/workers/" + w + "/sessions",
		"/api/v1/sessions/" + ids.New(ids.TerminalSession) + "/stream", "/api/v1/auth/me",
		"/api/v1/projects", "/api/v1/nope",
	} {
		var p map[string]any
		resp := send(t, c, "GET", e.srv.URL+path, "", nil, &p)
		if resp.StatusCode != 401 || p["title"] != "Unauthorized" || resp.Header.Get("Content-Type") != "application/problem+json" {
			t.Errorf("GET %s without a session = %d %v, want a 401 problem", path, resp.StatusCode, p)
		}
	}
	for _, path := range []string{"/health", "/ready", "/api/v1/auth/setup"} {
		if resp := send(t, c, "GET", e.srv.URL+path, "", nil, nil); resp.StatusCode != 200 {
			t.Errorf("GET %s = %d, want 200 without a session", path, resp.StatusCode)
		}
	}
}

func TestSetupLoginLogout(t *testing.T) {
	e := newEnv(t, envOptions{})
	c := http.DefaultClient
	u := e.srv.URL

	var setup struct{ Needed bool }
	send(t, c, "GET", u+"/api/v1/auth/setup", "", nil, &setup)
	if !setup.Needed {
		t.Fatal("setup not needed on a fresh install")
	}
	body := map[string]string{"setup_token": "wrong", "email": testEmail, "password": testPassword}
	if resp := send(t, c, "POST", u+"/api/v1/auth/setup", u, body, nil); resp.StatusCode != 403 {
		t.Errorf("setup with a wrong token = %d, want 403", resp.StatusCode)
	}
	body["setup_token"] = e.accts.SetupToken()
	body["password"] = "short"
	var p map[string]any
	if resp := send(t, c, "POST", u+"/api/v1/auth/setup", u, body, &p); resp.StatusCode != 400 || !strings.Contains(p["detail"].(string), "12") {
		t.Errorf("setup with a short password = %d %v, want 400 naming the minimum", resp.StatusCode, p)
	}
	body["password"] = testPassword
	var me struct{ ID, Email string }
	resp := send(t, c, "POST", u+"/api/v1/auth/setup", u, body, &me)
	ck := sessionCookie(resp)
	if resp.StatusCode != 200 || me.Email != testEmail || ck == nil {
		t.Fatalf("setup = %d %+v, cookie %v", resp.StatusCode, me, ck)
	}
	if !ck.HttpOnly || ck.SameSite != http.SameSiteLaxMode || ck.Path != "/" || ck.Secure || ck.Expires.IsZero() {
		t.Errorf("cookie = %+v, want HttpOnly, SameSite=Lax, Path=/, not Secure in development, with an expiry", ck)
	}
	if resp := send(t, c, "POST", u+"/api/v1/auth/setup", u, body, nil); resp.StatusCode != 409 {
		t.Errorf("second setup = %d, want 409", resp.StatusCode)
	}

	cookie := "ro_session=" + ck.Value
	var got struct{ ID, Email string }
	if resp := send(t, c, "GET", u+"/api/v1/auth/me", "", nil, &got, "Cookie", cookie); resp.StatusCode != 200 || got != me {
		t.Errorf("me = %d %+v, want %+v", resp.StatusCode, got, me)
	}

	resp = send(t, c, "POST", u+"/api/v1/auth/logout", u, nil, nil, "Cookie", cookie)
	if cleared := sessionCookie(resp); resp.StatusCode != 204 || cleared == nil || cleared.MaxAge >= 0 {
		t.Errorf("logout = %d, cookie %+v; want 204 and the cookie cleared", resp.StatusCode, cleared)
	}
	if resp := send(t, c, "GET", u+"/api/v1/auth/me", "", nil, nil, "Cookie", cookie); resp.StatusCode != 401 {
		t.Errorf("me with the old cookie = %d, want 401", resp.StatusCode)
	}

	var bad map[string]any
	resp = send(t, c, "POST", u+"/api/v1/auth/login", u, map[string]string{"email": testEmail, "password": "wrong horse battery"}, &bad)
	if resp.StatusCode != 401 || bad["detail"] != "email or password is incorrect" {
		t.Errorf("login with a wrong password = %d %v", resp.StatusCode, bad)
	}
	resp = send(t, c, "POST", u+"/api/v1/auth/login", u, map[string]string{"email": testEmail, "password": testPassword}, &got)
	if resp.StatusCode != 200 || got != me || sessionCookie(resp) == nil {
		t.Errorf("login = %d %+v", resp.StatusCode, got)
	}
}

func TestSecureCookieWhenConfigured(t *testing.T) {
	e := newEnv(t, envOptions{secureCookie: true})
	body := map[string]string{"setup_token": e.accts.SetupToken(), "email": testEmail, "password": testPassword}
	resp := send(t, http.DefaultClient, "POST", e.srv.URL+"/api/v1/auth/setup", e.srv.URL, body, nil)
	if ck := sessionCookie(resp); ck == nil || !ck.Secure {
		t.Errorf("cookie = %+v, want Secure", ck)
	}
}

func TestBearerToken(t *testing.T) {
	e := newEnv(t, envOptions{})
	token := e.signIn(t)
	var me struct{ Email string }
	if resp := send(t, http.DefaultClient, "GET", e.srv.URL+"/api/v1/auth/me", "", nil, &me, "Authorization", "Bearer "+token); resp.StatusCode != 200 || me.Email != testEmail {
		t.Errorf("me with a Bearer token = %d %+v", resp.StatusCode, me)
	}
	// A Bearer header, when present, is the only credential looked at.
	if resp := send(t, http.DefaultClient, "GET", e.srv.URL+"/api/v1/auth/me", "", nil, nil,
		"Authorization", "Bearer rols_wrong", "Cookie", "ro_session="+token); resp.StatusCode != 401 {
		t.Errorf("a bad Bearer with a good cookie = %d, want 401", resp.StatusCode)
	}
}

func TestUnsafeRequestsNeedAnAllowedOrigin(t *testing.T) {
	e := newEnv(t, envOptions{origins: []string{"dash.example.com:3000"}})
	c := http.DefaultClient
	login := e.srv.URL + "/api/v1/auth/login"
	creds := map[string]string{"email": "nobody@example.com", "password": testPassword}
	for origin, want := range map[string]int{
		"":                             403, // no Origin and no Bearer
		"https://evil.example":         403,
		"null":                         403,
		"http://dash.example.com:3000": 401, // allowed; then the login itself fails
		e.srv.URL:                      401, // same host as the control plane
		"http://dash.example.com:3001": 403,
	} {
		if resp := send(t, c, "POST", login, origin, creds, nil); resp.StatusCode != want {
			t.Errorf("POST login with Origin %q = %d, want %d", origin, resp.StatusCode, want)
		}
	}
	// The CLI sends a Bearer token and no Origin; a Bearer header cannot be
	// forged cross-site, so the origin check does not apply.
	token := e.signIn(t)
	if resp := send(t, c, "POST", e.srv.URL+"/api/v1/auth/logout", "", nil, nil, "Authorization", "Bearer "+token); resp.StatusCode != 204 {
		t.Errorf("logout with a Bearer token and no Origin = %d, want 204", resp.StatusCode)
	}
}

func TestLoginRateLimitIs429(t *testing.T) {
	e := newEnv(t, envOptions{})
	e.signIn(t)
	creds := map[string]string{"email": testEmail, "password": "wrong horse battery"}
	var resp *http.Response
	for range 11 {
		resp = send(t, http.DefaultClient, "POST", e.srv.URL+"/api/v1/auth/login", e.srv.URL, creds, nil)
	}
	if resp.StatusCode != 429 || resp.Header.Get("Retry-After") == "" {
		t.Errorf("11th failed login = %d, Retry-After %q; want 429 with Retry-After", resp.StatusCode, resp.Header.Get("Retry-After"))
	}
}

// An open terminal stream ends when its login session does: logout, expiry
// and a password reset all revoke or outdate the session, and the stream's
// periodic re-check closes the socket with "signed out" (D-015 A3).
func TestOpenStreamClosesOnLogout(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, envOptions{terminals: true, recheck: 20 * time.Millisecond})
	token := e.signIn(t)

	// An exited session on the owner's worker: the stream reports it and
	// stays open, with no worker connection needed.
	rec, err := e.terms.Ensure(ctx, e.openWorker(t, e.ownerID), "ro-main", "claude", "/work")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.terms.RecordExit(ctx, rec.ID); err != nil {
		t.Fatal(err)
	}

	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	h := http.Header{"Cookie": {api.SessionCookie + "=" + token}}
	conn, _, err := websocket.Dial(dctx, "ws"+strings.TrimPrefix(e.srv.URL, "http")+"/api/v1/sessions/"+rec.ID+"/stream",
		&websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if err := conn.Write(dctx, websocket.MessageBinary, []byte{0x02, 0, 80, 0, 24}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := conn.Read(dctx); err != nil { // the exited status
		t.Fatal(err)
	}
	// Still open across several re-checks while signed in.
	time.Sleep(100 * time.Millisecond)

	if err := e.accts.Logout(ctx, token); err != nil {
		t.Fatal(err)
	}
	_, _, err = conn.Read(dctx)
	if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("read after logout: err = %v, want close %d (signed out)", err, websocket.StatusPolicyViolation)
	}
}

func TestSignupWhenClosed(t *testing.T) {
	e := newEnv(t, envOptions{})
	u := e.srv.URL
	var state struct{ Needed, Signup bool }
	send(t, http.DefaultClient, "GET", u+"/api/v1/auth/setup", "", nil, &state)
	if !state.Needed || state.Signup {
		t.Errorf("setup state = %+v, want needed and no sign-up", state)
	}
	body := map[string]string{"email": testEmail, "password": testPassword}
	if resp := send(t, http.DefaultClient, "POST", u+"/api/v1/auth/signup", u, body, nil); resp.StatusCode != 403 {
		t.Errorf("sign-up while closed = %d, want 403", resp.StatusCode)
	}
}

func TestSignup(t *testing.T) {
	e := newEnv(t, envOptions{openSignup: true})
	c := http.DefaultClient
	u := e.srv.URL

	var state struct{ Needed, Signup bool }
	send(t, c, "GET", u+"/api/v1/auth/setup", "", nil, &state)
	if state.Needed || !state.Signup {
		t.Errorf("setup state = %+v, want sign-up and no setup", state)
	}
	body := map[string]string{"email": testEmail, "password": testPassword}
	if resp := send(t, c, "POST", u+"/api/v1/auth/signup", "https://evil.example", body, nil); resp.StatusCode != 403 {
		t.Errorf("sign-up from another origin = %d, want 403", resp.StatusCode)
	}
	if resp := send(t, c, "POST", u+"/api/v1/auth/signup", u, map[string]string{"email": "nope", "password": testPassword}, nil); resp.StatusCode != 400 {
		t.Errorf("sign-up with a bad email = %d, want 400", resp.StatusCode)
	}
	var me struct{ ID, Email string }
	resp := send(t, c, "POST", u+"/api/v1/auth/signup", u, body, &me)
	ck := sessionCookie(resp)
	if resp.StatusCode != 200 || me.Email != testEmail || ck == nil || !ck.HttpOnly {
		t.Fatalf("sign-up = %d %+v, cookie %v", resp.StatusCode, me, ck)
	}
	var got struct{ ID, Email string }
	if resp := send(t, c, "GET", u+"/api/v1/auth/me", "", nil, &got, "Cookie", "ro_session="+ck.Value); resp.StatusCode != 200 || got != me {
		t.Errorf("me after sign-up = %d %+v, want %+v", resp.StatusCode, got, me)
	}
	if resp := send(t, c, "POST", u+"/api/v1/auth/signup", u, body, nil); resp.StatusCode != 409 {
		t.Errorf("sign-up with a taken email = %d, want 409", resp.StatusCode)
	}
	if resp := send(t, c, "POST", u+"/api/v1/auth/setup", u, map[string]string{"setup_token": "x", "email": "b@example.com", "password": testPassword}, nil); resp.StatusCode != 409 {
		t.Errorf("setup while sign-up is open = %d, want 409", resp.StatusCode)
	}
}
